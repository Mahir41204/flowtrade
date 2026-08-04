package livemarket

import (
	"context"
	"flowtrade/internal/marketdata"
	"flowtrade/internal/ratelimit"
	"strconv"
	"sync"
	"time"

	"gorm.io/gorm"
)

// rateLimiter is a simple token bucket. Twelve Data's free tier grants 8
// API credits/minute, and a batched quote request costs one credit per
// symbol -- so tokens are consumed per-symbol, not per-HTTP-call.
type rateLimiter struct {
	mu         sync.Mutex
	tokens     float64
	capacity   float64
	refillRate float64 // tokens per second
	last       time.Time
	now        func() time.Time
}

func newRateLimiter(capacity float64, refillPerMinute float64, now func() time.Time) *rateLimiter {
	if now == nil {
		now = time.Now
	}
	return &rateLimiter{
		tokens:     capacity,
		capacity:   capacity,
		refillRate: refillPerMinute / 60.0,
		last:       now(),
		now:        now,
	}
}

// tokenLimiter is the interface Service actually depends on -- satisfied by
// both the in-memory *rateLimiter above (the default, and what every test in
// this package uses via WithRateLimit/WithNow for deterministic, DB-free
// timing) and pgTokenLimiter (production, via WithSharedRateLimit), which
// guards the real Twelve Data quota across every replica of this process
// instead of just this one.
type tokenLimiter interface {
	allow(n float64) bool
}

// allow reports whether `n` tokens are available and, if so, consumes them.
func (r *rateLimiter) allow(n float64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.now()
	elapsed := now.Sub(r.last).Seconds()
	r.last = now
	r.tokens = min(r.capacity, r.tokens+elapsed*r.refillRate)

	if r.tokens < n {
		return false
	}
	r.tokens -= n
	return true
}

type cachedQuote struct {
	quote     Quote
	expiresAt time.Time
}

type cachedCandles struct {
	candles   []Candle
	expiresAt time.Time
}

// Svc is the process-wide live market data service, initialized once in
// cmd/api/main.go. Handlers call livemarket.Svc.Quotes(...)/Candles(...)
// directly, matching this codebase's existing convention (database.DB,
// etc.) rather than dependency-injecting it into every handler struct.
var Svc *Service

type Service struct {
	provider  Provider
	quoteTTL  time.Duration
	candleTTL time.Duration
	limiter   tokenLimiter
	now       func() time.Time

	// quoteCache/candleCache stay in-process (per replica) rather than moving
	// to Postgres alongside limiter -- deliberately. Correctness here comes
	// entirely from the rate limiter being shared (see WithSharedRateLimit):
	// once that's true, every replica's independent 20s/45s-TTL cache just
	// means slightly lower cache-hit efficiency across replicas, not a
	// correctness bug -- worst case, two replicas both miss at the same
	// moment and both draw on the one shared token bucket, exactly as if
	// there were no cache at all. Backing this by Postgres too would add a
	// DB round-trip to the hottest read path in the app (quotes are polled
	// every ~10s per open manual-trade page, see routes.go's market group
	// comment) for a benefit this app doesn't need at its current scale.
	mu          sync.Mutex
	quoteCache  map[string]cachedQuote
	candleCache map[string]cachedCandles
}

type ServiceOption func(*Service)

// WithNow overrides the clock -- used only by tests, to control cache/TTL
// behavior without real sleeps.
func WithNow(now func() time.Time) ServiceOption {
	return func(s *Service) { s.now = now }
}

// WithTTLs overrides the default cache lifetimes -- used by tests to avoid
// waiting out realistic (10s+) TTLs.
func WithTTLs(quoteTTL, candleTTL time.Duration) ServiceOption {
	return func(s *Service) {
		s.quoteTTL = quoteTTL
		s.candleTTL = candleTTL
	}
}

// WithRateLimit overrides the token bucket's capacity/refill rate, using
// the in-memory implementation -- correct only within a single process. Used
// by every test in this package (paired with WithNow for a fake, controllable
// clock) and by test/testutil's integration-test wiring, where single-process
// correctness is all that's needed. Production wiring uses WithSharedRateLimit
// instead -- see its doc comment for why.
func WithRateLimit(capacity, refillPerMinute float64) ServiceOption {
	return func(s *Service) {
		s.limiter = newRateLimiter(capacity, refillPerMinute, s.now)
	}
}

// WithSharedRateLimit swaps in a Postgres-backed token bucket
// (ratelimit.TokenBucketAllow) instead of the in-memory default -- what
// production actually needs, since the resource being rationed (the
// upstream provider's request budget -- Yahoo today, an undocumented,
// self-imposed politeness cap rather than a billed quota, see
// cmd/api/main.go) is a single account-wide allowance no matter how many
// replicas of this process are calling it. Every replica sharing this one
// call draws down that one shared allowance, instead of each replica
// getting its own independent bucket and the whole deployment collectively
// hammering the upstream far harder than intended the moment there's more
// than one replica.
func WithSharedRateLimit(db *gorm.DB, key string, capacity, refillPerMinute float64) ServiceOption {
	return func(s *Service) {
		s.limiter = &pgTokenLimiter{db: db, key: key, capacity: capacity, refillPerMinute: refillPerMinute}
	}
}

// pgTokenLimiter adapts ratelimit.TokenBucketAllow to the tokenLimiter
// interface Service depends on.
type pgTokenLimiter struct {
	db              *gorm.DB
	key             string
	capacity        float64
	refillPerMinute float64
}

func (p *pgTokenLimiter) allow(n float64) bool {
	return ratelimit.TokenBucketAllow(p.db, p.key, n, p.capacity, p.refillPerMinute)
}

// NewService wires a Provider (real Twelve Data, or a fake in tests) with
// sane production defaults: 20s quote cache, 45s candle cache, 8
// credits/minute (Twelve Data's free tier).
func NewService(provider Provider, opts ...ServiceOption) *Service {
	s := &Service{
		provider:    provider,
		quoteTTL:    20 * time.Second,
		candleTTL:   45 * time.Second,
		now:         time.Now,
		quoteCache:  make(map[string]cachedQuote),
		candleCache: make(map[string]cachedCandles),
	}
	for _, opt := range opts {
		opt(s)
	}
	if s.limiter == nil {
		s.limiter = newRateLimiter(8, 8, s.now)
	}
	return s
}

// Provider exposes the underlying upstream so the background bar collector
// (internal/marketfeed) can fetch history directly. It deliberately bypasses
// Service's cache and synthetic fallback: the collector persists what it
// gets, and storing a synthesized bar as if it were real would poison the
// very table charts are meant to trust.
func (s *Service) Provider() Provider { return s.provider }

func synthesizeQuote(symbol string, ts time.Time) Quote {
	price := marketdata.PriceAtAny(symbol, ts.UnixMilli())
	prevPrice := marketdata.PriceAtAny(symbol, ts.Add(-24*time.Hour).UnixMilli())
	change := price - prevPrice
	changePct := 0.0
	if prevPrice > 0 {
		changePct = (change / prevPrice) * 100
	}

	// Open/High/Low: derived from the last 24 hourly synthetic bars rather
	// than left at zero -- a manual-trade decision needs today's range, and
	// this is the one quote shape (unlike Candles) that previously had no
	// way to show it at all when running without a live provider.
	open, high, low := price, price, price
	if bars := marketdata.GetCandlesAny(symbol, 24, 60*60*1000); len(bars) > 0 {
		open = bars[0].Open
		high, low = bars[0].High, bars[0].Low
		for _, b := range bars[1:] {
			if b.High > high {
				high = b.High
			}
			if b.Low < low {
				low = b.Low
			}
		}
	}

	return Quote{
		Symbol:        symbol,
		Price:         price,
		Change:        change,
		ChangePercent: changePct,
		Open:          open,
		High:          high,
		Low:           low,
		PreviousClose: prevPrice,
		Timestamp:     ts,
		Source:        "synthetic",
	}
}

// Quotes returns a quote per requested symbol, always -- every symbol gets
// either a live or synthetic quote, never an error just because the
// upstream API is unavailable/unconfigured/rate-limited. The only error
// path is a canceled context.
func (s *Service) Quotes(ctx context.Context, symbols []string) (map[string]Quote, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	now := s.now()
	result := make(map[string]Quote, len(symbols))
	var needFetch []string

	s.mu.Lock()
	for _, sym := range symbols {
		if cached, ok := s.quoteCache[sym]; ok && now.Before(cached.expiresAt) {
			result[sym] = cached.quote
		} else {
			needFetch = append(needFetch, sym)
		}
	}
	s.mu.Unlock()

	if len(needFetch) == 0 {
		return result, nil
	}

	// Tokens are consumed per-symbol (see rateLimiter doc comment), so a
	// batch that partially exceeds capacity should still admit as many
	// symbols as there are tokens for, not fail the whole batch.
	var admitted []string
	for _, sym := range needFetch {
		if s.limiter.allow(1) {
			admitted = append(admitted, sym)
		} else {
			result[sym] = synthesizeQuote(sym, now)
		}
	}

	if len(admitted) == 0 {
		return result, nil
	}

	live, err := s.provider.Quotes(ctx, admitted)
	if err != nil {
		// Any provider error (rate limited, not configured, network
		// blip, unexpected upstream shape) degrades to synthetic per
		// symbol below -- this is a "nice to have" data source, not the
		// trading engine, so it must never turn into a request failure.
		live = nil
	}

	s.mu.Lock()
	for _, sym := range admitted {
		if q, ok := live[sym]; ok {
			s.quoteCache[sym] = cachedQuote{quote: q, expiresAt: now.Add(s.quoteTTL)}
			result[sym] = q
		} else {
			result[sym] = synthesizeQuote(sym, now)
		}
	}
	s.mu.Unlock()

	return result, nil
}

// Candles returns recent OHLCV bars for a single symbol, with the same
// live-then-synthetic-fallback behavior as Quotes.
func (s *Service) Candles(ctx context.Context, symbol string, interval string, outputSize int) ([]Candle, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	now := s.now()
	cacheKey := symbol + "|" + interval + "|" + strconv.Itoa(outputSize)

	s.mu.Lock()
	if cached, ok := s.candleCache[cacheKey]; ok && now.Before(cached.expiresAt) {
		s.mu.Unlock()
		return cached.candles, nil
	}
	s.mu.Unlock()

	if !s.limiter.allow(1) {
		return synthesizeCandles(symbol, outputSize), nil
	}

	live, err := s.provider.Candles(ctx, symbol, interval, outputSize)
	if err != nil || len(live) == 0 {
		return synthesizeCandles(symbol, outputSize), nil
	}

	s.mu.Lock()
	s.candleCache[cacheKey] = cachedCandles{candles: live, expiresAt: now.Add(s.candleTTL)}
	s.mu.Unlock()

	return live, nil
}

func synthesizeCandles(symbol string, count int) []Candle {
	raw := marketdata.GetCandlesAny(symbol, count, 60_000)
	out := make([]Candle, len(raw))
	for i, c := range raw {
		out[i] = Candle{
			Time:   time.UnixMilli(c.Ts),
			Open:   c.Open,
			High:   c.High,
			Low:    c.Low,
			Close:  c.Close,
			Volume: c.Volume,
		}
	}
	return out
}
