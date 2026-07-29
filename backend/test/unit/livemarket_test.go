package unit

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"flowtrade/internal/livemarket"
)

// fakeProvider is a controllable, in-memory stand-in for the real Twelve
// Data client -- lets tests exercise Service's caching/rate-limit/fallback
// logic deterministically, with no real network calls.
type fakeProvider struct {
	mu          sync.Mutex
	quoteCalls  int32
	candleCalls int32
	quotesFn    func(ctx context.Context, symbols []string) (map[string]livemarket.Quote, error)
	candlesFn   func(ctx context.Context, symbol, interval string, outputSize int) ([]livemarket.Candle, error)
}

func (f *fakeProvider) Quotes(ctx context.Context, symbols []string) (map[string]livemarket.Quote, error) {
	atomic.AddInt32(&f.quoteCalls, 1)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.quotesFn != nil {
		return f.quotesFn(ctx, symbols)
	}
	out := make(map[string]livemarket.Quote, len(symbols))
	for _, s := range symbols {
		out[s] = livemarket.Quote{Symbol: s, Price: 123.45, Source: "live"}
	}
	return out, nil
}

func (f *fakeProvider) Candles(ctx context.Context, symbol, interval string, outputSize int) ([]livemarket.Candle, error) {
	atomic.AddInt32(&f.candleCalls, 1)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.candlesFn != nil {
		return f.candlesFn(ctx, symbol, interval, outputSize)
	}
	return []livemarket.Candle{{Close: 99.9}}, nil
}

func (f *fakeProvider) callCount() (quotes int32, candles int32) {
	return atomic.LoadInt32(&f.quoteCalls), atomic.LoadInt32(&f.candleCalls)
}

// clock is a controllable time source for tests -- avoids real sleeps.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *clock { return &clock{t: time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)} }
func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}
func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func TestServiceQuotesReturnsLiveDataOnSuccess(t *testing.T) {
	fp := &fakeProvider{}
	svc := livemarket.NewService(fp, livemarket.WithRateLimit(100, 600))

	quotes, err := svc.Quotes(context.Background(), []string{"RELIANCE"})
	if err != nil {
		t.Fatalf("Quotes returned an error: %v", err)
	}
	q, ok := quotes["RELIANCE"]
	if !ok {
		t.Fatal("expected a quote for RELIANCE")
	}
	if q.Source != "live" {
		t.Errorf("Source = %q, want \"live\"", q.Source)
	}
	if q.Price != 123.45 {
		t.Errorf("Price = %v, want 123.45", q.Price)
	}
}

func TestServiceQuotesCachesWithinTTL(t *testing.T) {
	fp := &fakeProvider{}
	ck := newClock()
	svc := livemarket.NewService(fp,
		livemarket.WithNow(ck.now),
		livemarket.WithTTLs(10*time.Second, time.Minute),
		livemarket.WithRateLimit(100, 600),
	)

	if _, err := svc.Quotes(context.Background(), []string{"RELIANCE"}); err != nil {
		t.Fatalf("first call: %v", err)
	}
	ck.advance(5 * time.Second) // still within the 10s TTL
	if _, err := svc.Quotes(context.Background(), []string{"RELIANCE"}); err != nil {
		t.Fatalf("second call: %v", err)
	}

	calls, _ := fp.callCount()
	if calls != 1 {
		t.Errorf("provider was called %d times, want 1 (second call should have hit cache)", calls)
	}
}

func TestServiceQuotesRefetchesAfterTTLExpires(t *testing.T) {
	fp := &fakeProvider{}
	ck := newClock()
	svc := livemarket.NewService(fp,
		livemarket.WithNow(ck.now),
		livemarket.WithTTLs(10*time.Second, time.Minute),
		livemarket.WithRateLimit(100, 600),
	)

	svc.Quotes(context.Background(), []string{"RELIANCE"})
	ck.advance(11 * time.Second) // past the 10s TTL
	svc.Quotes(context.Background(), []string{"RELIANCE"})

	calls, _ := fp.callCount()
	if calls != 2 {
		t.Errorf("provider was called %d times, want 2 (cache should have expired)", calls)
	}
}

func TestServiceQuotesFallsBackToSyntheticWhenRateLimited(t *testing.T) {
	fp := &fakeProvider{}
	ck := newClock()
	// Capacity 1, so the second distinct symbol in the same call already
	// can't be served live.
	svc := livemarket.NewService(fp,
		livemarket.WithNow(ck.now),
		livemarket.WithRateLimit(1, 60),
	)

	quotes, err := svc.Quotes(context.Background(), []string{"RELIANCE", "TCS"})
	if err != nil {
		t.Fatalf("Quotes returned an error (it never should): %v", err)
	}
	if len(quotes) != 2 {
		t.Fatalf("expected quotes for both symbols even when rate-limited, got %d", len(quotes))
	}

	liveCount, syntheticCount := 0, 0
	for _, q := range quotes {
		if q.Source == "live" {
			liveCount++
		} else if q.Source == "synthetic" {
			syntheticCount++
		}
	}
	if liveCount != 1 {
		t.Errorf("expected exactly 1 live quote (capacity was 1), got %d", liveCount)
	}
	if syntheticCount != 1 {
		t.Errorf("expected exactly 1 synthetic fallback quote, got %d", syntheticCount)
	}
}

func TestServiceQuotesFallsBackToSyntheticWhenNotConfigured(t *testing.T) {
	fp := &fakeProvider{
		quotesFn: func(ctx context.Context, symbols []string) (map[string]livemarket.Quote, error) {
			return nil, livemarket.ErrNotConfigured
		},
	}
	svc := livemarket.NewService(fp, livemarket.WithRateLimit(100, 600))

	quotes, err := svc.Quotes(context.Background(), []string{"RELIANCE"})
	if err != nil {
		t.Fatalf("Quotes must never return an error just because the provider isn't configured: %v", err)
	}
	if quotes["RELIANCE"].Source != "synthetic" {
		t.Errorf("Source = %q, want \"synthetic\"", quotes["RELIANCE"].Source)
	}
	// A synthetic quote should still be a sane, non-zero price -- not a
	// zero-value placeholder that would render as ₹0.00 in the UI.
	if quotes["RELIANCE"].Price <= 0 {
		t.Errorf("synthetic fallback price = %v, want > 0", quotes["RELIANCE"].Price)
	}
}

func TestServiceQuotesFallsBackToSyntheticOnUnexpectedError(t *testing.T) {
	fp := &fakeProvider{
		quotesFn: func(ctx context.Context, symbols []string) (map[string]livemarket.Quote, error) {
			return nil, errors.New("connection reset by peer")
		},
	}
	svc := livemarket.NewService(fp, livemarket.WithRateLimit(100, 600))

	quotes, err := svc.Quotes(context.Background(), []string{"TCS"})
	if err != nil {
		t.Fatalf("an upstream network error must degrade to synthetic, not fail the request: %v", err)
	}
	if quotes["TCS"].Source != "synthetic" {
		t.Errorf("Source = %q, want \"synthetic\"", quotes["TCS"].Source)
	}
}

func TestServiceQuotesRespectsCanceledContext(t *testing.T) {
	svc := livemarket.NewService(&fakeProvider{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := svc.Quotes(ctx, []string{"RELIANCE"}); err == nil {
		t.Error("expected an error for an already-canceled context")
	}
}

func TestServiceCandlesFallsBackToSyntheticOnEmptyResult(t *testing.T) {
	fp := &fakeProvider{
		candlesFn: func(ctx context.Context, symbol, interval string, outputSize int) ([]livemarket.Candle, error) {
			return nil, nil // upstream succeeded but returned nothing
		},
	}
	svc := livemarket.NewService(fp, livemarket.WithRateLimit(100, 600))

	candles, err := svc.Candles(context.Background(), "RELIANCE", "1min", 10)
	if err != nil {
		t.Fatalf("Candles returned an error: %v", err)
	}
	if len(candles) == 0 {
		t.Error("expected synthetic candles as a fallback, got none")
	}
}

func TestServiceCandlesCachesPerSymbolIntervalAndSize(t *testing.T) {
	fp := &fakeProvider{}
	ck := newClock()
	svc := livemarket.NewService(fp,
		livemarket.WithNow(ck.now),
		livemarket.WithTTLs(time.Minute, 10*time.Second),
		livemarket.WithRateLimit(100, 600),
	)

	svc.Candles(context.Background(), "RELIANCE", "1min", 10)
	svc.Candles(context.Background(), "RELIANCE", "1min", 10) // same key -> cached
	svc.Candles(context.Background(), "RELIANCE", "5min", 10) // different interval -> new fetch

	_, calls := fp.callCount()
	if calls != 2 {
		t.Errorf("provider was called %d times, want 2 (one per distinct cache key)", calls)
	}
}

func TestServiceQuotesSharesCacheAcrossCallers(t *testing.T) {
	// This is the whole point of a process-wide cache: two different
	// "requests" (simulating two different users' polling) for the same
	// symbol within the TTL window must only cost one upstream call.
	fp := &fakeProvider{}
	svc := livemarket.NewService(fp, livemarket.WithRateLimit(100, 600))

	svc.Quotes(context.Background(), []string{"INFY"})
	svc.Quotes(context.Background(), []string{"INFY"})
	svc.Quotes(context.Background(), []string{"INFY"})

	calls, _ := fp.callCount()
	if calls != 1 {
		t.Errorf("provider was called %d times, want 1 (shared cache across callers)", calls)
	}
}
