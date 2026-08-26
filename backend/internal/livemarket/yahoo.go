package livemarket

import (
	"context"
	"encoding/json"
	"flowtrade/internal/marketdata"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// YahooClient is a Provider backed by Yahoo Finance's chart endpoint.
//
// Why this exists alongside TwelveDataClient: Twelve Data's free ("basic")
// plan does not cover Indian exchanges at all -- an NSE symbol comes back as
// `{"code":404,"message":"This symbol is available starting with the Grow or
// Venture plan"}` while a US symbol succeeds on the same key (both verified
// live). Since every symbol in this app is an NSE stock (see
// internal/marketdata's NSESymbols), Twelve Data's free tier can only ever
// serve synthetic data here. Yahoo covers NSE for free with no API key, and
// cross-checks against Motilal Oswal exactly (RELIANCE: Yahoo 1278.0 vs MO's
// LTP 127800 paisa, volume 9,816,224 vs 9,817,000 in the same session).
//
// Caveat worth remembering: this endpoint is undocumented and carries no
// SLA or terms for programmatic use. It's the right call for a free testing
// phase, but production should move to a provider with an actual contract --
// which is why this sits behind Provider, so that swap touches one file.
type YahooClient struct {
	baseURL    string
	httpClient *http.Client
}

const yahooBaseURL = "https://query1.finance.yahoo.com"

func NewYahooClient() *YahooClient {
	return &YahooClient{
		baseURL:    yahooBaseURL,
		httpClient: &http.Client{Timeout: 10 * time.Second},
	}
}

// yahooSymbol qualifies a bare ticker for Yahoo's NSE listing
// ("RELIANCE" -> "RELIANCE.NS"). Index symbols use their own caret form.
//
// The default `.NS` suffix is why non-NSE series need an explicit case here
// rather than just being added to a symbol list somewhere: without one, the
// reference series below would be requested as "US500.NS" and 404.
func yahooSymbol(ticker string) string {
	t := strings.ToUpper(strings.TrimSpace(ticker))
	switch t {
	case "NIFTY 50", "NIFTY50", "NIFTY":
		return "^NSEI"
	case "BANKNIFTY", "NIFTY BANK":
		return "^NSEBANK"
	// Signal-only reference series -- real US index data this app collects
	// for engine.GlobalCueGap and never trades. Defined in
	// marketdata.ReferenceSeriesList, whose Upstream field pins these exact
	// mappings by test (see reference_test.go).
	case marketdata.RefUSLargeCap:
		return "^GSPC"
	case marketdata.RefUSTech:
		return "^IXIC"
	}
	// Yahoo's continuous-futures-contract convention (GC=F gold, SI=F
	// silver, CL=F crude, ES=F S&P e-mini, ...) -- passed through as-is
	// rather than getting the default .NS suffix, same reasoning as the
	// reference series above. No real NSE ticker ends in "=F", so this
	// can't collide with one.
	if strings.HasSuffix(t, "=F") {
		return t
	}
	return t + ".NS"
}

// yahooChartResponse covers only the fields used here; the payload carries
// considerably more.
type yahooChartResponse struct {
	Chart struct {
		Result []struct {
			Meta struct {
				Symbol               string  `json:"symbol"`
				Currency             string  `json:"currency"`
				RegularMarketPrice   float64 `json:"regularMarketPrice"`
				ChartPreviousClose   float64 `json:"chartPreviousClose"`
				PreviousClose        float64 `json:"previousClose"`
				RegularMarketDayHigh float64 `json:"regularMarketDayHigh"`
				RegularMarketDayLow  float64 `json:"regularMarketDayLow"`
				RegularMarketVolume  float64 `json:"regularMarketVolume"`
				RegularMarketTime    int64   `json:"regularMarketTime"`
			} `json:"meta"`
			Timestamp  []int64 `json:"timestamp"`
			Indicators struct {
				Quote []struct {
					Open   []*float64 `json:"open"`
					High   []*float64 `json:"high"`
					Low    []*float64 `json:"low"`
					Close  []*float64 `json:"close"`
					Volume []*float64 `json:"volume"`
				} `json:"quote"`
				// Adjclose is split/dividend-adjusted close -- see toCandles'
				// doc comment for why every bar gets scaled onto this basis
				// rather than the raw `quote.close` above.
				AdjClose []struct {
					AdjClose []*float64 `json:"adjclose"`
				} `json:"adjclose"`
			} `json:"indicators"`
		} `json:"result"`
		Error *struct {
			Code        string `json:"code"`
			Description string `json:"description"`
		} `json:"error"`
	} `json:"chart"`
}

// yahooInterval maps this app's interval vocabulary onto Yahoo's, along with
// a range wide enough to cover outputSize bars. Yahoo rejects combinations
// where the range exceeds what it retains for that granularity (intraday
// history is limited to roughly 60 days), hence the per-interval ranges.
func yahooInterval(interval string, outputSize int) (string, string) {
	switch strings.ToLower(strings.TrimSpace(interval)) {
	case "1min", "1m":
		// Yahoo retains 1m bars for roughly the trailing week -- this is a
		// hard vendor limit, not a choice made here. "7d" gets everything
		// Yahoo has rather than the 1-day window this used to request.
		return "1m", "7d"
	case "5min", "5m":
		// 60 days is Yahoo's real retention ceiling for sub-hour bars below
		// 30m; requesting more just gets clamped server-side.
		return "5m", "60d"
	case "15min", "15m":
		return "15m", "60d"
	case "30min", "30m":
		return "30m", "60d"
	case "1h", "60min", "1hour":
		// Yahoo keeps 60m bars for roughly 2 years -- far beyond the 3mo
		// this used to ask for.
		return "60m", "730d"
	default:
		// Daily: ask for enough calendar range to yield outputSize sessions,
		// allowing for weekends and holidays (~250 sessions/year).
		switch {
		case outputSize <= 20:
			return "1d", "1mo"
		case outputSize <= 60:
			return "1d", "3mo"
		case outputSize <= 120:
			return "1d", "6mo"
		case outputSize <= 250:
			return "1d", "1y"
		default:
			return "1d", "2y"
		}
	}
}

func (c *YahooClient) fetchChart(ctx context.Context, symbol, interval, rng string) (*yahooChartResponse, error) {
	url := fmt.Sprintf("%s/v8/finance/chart/%s?interval=%s&range=%s",
		c.baseURL, yahooSymbol(symbol), interval, rng)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("yahoo: building request: %w", err)
	}
	// Yahoo serves an error page to requests without a browser-like agent.
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; FlowTrade/1.0)")
	req.Header.Set("Accept", "application/json")

	res, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("yahoo: request failed: %w", err)
	}
	defer res.Body.Close()

	body, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, fmt.Errorf("yahoo: reading response: %w", err)
	}
	if res.StatusCode == http.StatusTooManyRequests {
		return nil, ErrRateLimited
	}
	if res.StatusCode >= 300 {
		return nil, fmt.Errorf("yahoo: %s returned status %d", symbol, res.StatusCode)
	}

	var parsed yahooChartResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("yahoo: decoding response: %w", err)
	}
	if parsed.Chart.Error != nil {
		return nil, fmt.Errorf("yahoo: %s: %s", parsed.Chart.Error.Code, parsed.Chart.Error.Description)
	}
	if len(parsed.Chart.Result) == 0 {
		return nil, fmt.Errorf("yahoo: no result for %s", symbol)
	}
	return &parsed, nil
}

// Quotes implements Provider. Yahoo's chart endpoint is one symbol per call
// (no batch form), so this loops -- Service already consumes one rate-limit
// token per symbol, which matches that cost model.
func (c *YahooClient) Quotes(ctx context.Context, symbols []string) (map[string]Quote, error) {
	out := make(map[string]Quote, len(symbols))

	for _, sym := range symbols {
		parsed, err := c.fetchChart(ctx, sym, "1d", "5d")
		if err != nil {
			// One bad symbol must not fail the batch: Service falls back to
			// synthetic per-symbol for anything missing from this map.
			continue
		}
		meta := parsed.Chart.Result[0].Meta

		prevClose := meta.ChartPreviousClose
		if prevClose == 0 {
			prevClose = meta.PreviousClose
		}
		change := meta.RegularMarketPrice - prevClose
		changePct := 0.0
		if prevClose > 0 {
			changePct = (change / prevClose) * 100
		}

		// Yahoo's meta has no explicit open, so take it from the latest bar.
		open := prevClose
		if bars := toCandles(parsed); len(bars) > 0 {
			open = bars[len(bars)-1].Open
		}

		ts := time.Now()
		if meta.RegularMarketTime > 0 {
			ts = time.Unix(meta.RegularMarketTime, 0)
		}

		out[sym] = Quote{
			Symbol:        sym,
			Price:         meta.RegularMarketPrice,
			Change:        change,
			ChangePercent: changePct,
			Open:          open,
			High:          meta.RegularMarketDayHigh,
			Low:           meta.RegularMarketDayLow,
			PreviousClose: prevClose,
			Volume:        int64(meta.RegularMarketVolume),
			Timestamp:     ts,
			Source:        "live",
		}
	}

	return out, nil
}

// Candles implements Provider, returning bars oldest-first.
func (c *YahooClient) Candles(ctx context.Context, symbol string, interval string, outputSize int) ([]Candle, error) {
	yInterval, yRange := yahooInterval(interval, outputSize)

	parsed, err := c.fetchChart(ctx, symbol, yInterval, yRange)
	if err != nil {
		return nil, err
	}

	bars := toCandles(parsed)
	if outputSize > 0 && len(bars) > outputSize {
		bars = bars[len(bars)-outputSize:]
	}
	return bars, nil
}

// deepBackfillRange bounds how far back FetchDailyHistory asks Yahoo for --
// 3 years. The prior unbounded "30y" request, across ~2500 tracked symbols,
// pushed market_bars to 1.26GB and got the production Supabase project's
// org-level quota restricted (2026-08-25), taking the whole app down. Fixed
// by BOTH bounding this fetch AND splitting market_bars onto its own,
// separate Supabase project (see database.MarketDB) -- but that second
// project is on the SAME free tier (500MB), by the platform owner's own
// explicit choice to avoid a paid plan for now, so this constant still has
// to fit the real universe (~2500 symbols) comfortably under that limit,
// not just "small enough to be safe". 3 years was chosen over an initial
// 5-year target specifically to leave headroom under 500MB -- see git
// history around 2026-08-25/26 for the sizing math. No code path replays
// further back than backtest.maxReplayDays (15 years) anyway, and every
// strategy's own indicator lookback is far shorter still, so a deeper
// window would be pure storage cost for zero functional benefit regardless
// of which project it lived on. Was "30y" before the incident; see git
// history for the original reasoning on why that beat Yahoo's own
// "range=max" (still true, just not relevant at any window this narrow --
// that degradation only showed up past ~14 months of *max*, and every
// value this constant might reasonably hold stays well under Yahoo's real
// per-symbol history depth).
const deepBackfillRange = "3y"

// FetchDailyHistory returns daily bars for symbol going back
// deepBackfillRange, or to its listing date if more recent than that.
//
// Deliberately requests an explicit range, NOT Yahoo's own "range=max"
// value. Verified by hand against RELIANCE.NS (listed well before Yahoo's
// own data starts): range=max silently drops to ~monthly-spaced bars for
// anything older than roughly its trailing 14 months, even though
// interval=1d was requested -- undocumented, and easy to miss since the
// response still "succeeds" and looks like daily data at a glance (one bar
// per month-end, not obviously wrong on a quick check). An explicit range
// like deepBackfillRange, in contrast, returns genuinely daily-spaced bars
// (1-day gaps, correct ~247 bars/year density) for its whole window. For a
// symbol listed more recently than that window (verified against
// ETERNAL.NS/Zomato, IPO July 2021), Yahoo just returns from its real first
// trading day -- the range is a ceiling on the request, not a claim about
// how much history exists.
func (c *YahooClient) FetchDailyHistory(ctx context.Context, symbol string) ([]Candle, error) {
	parsed, err := c.fetchChart(ctx, symbol, "1d", deepBackfillRange)
	if err != nil {
		return nil, err
	}
	return toCandles(parsed), nil
}

// toCandles flattens Yahoo's column-oriented arrays into bars, skipping
// entries where any leg is null -- Yahoo pads its series with nulls for
// sessions with no trade (holidays, halts), and a zero-filled bar would
// render as a spike to zero on a chart.
//
// Every bar is rescaled onto adjclose's basis when Yahoo provides it (it
// does for every daily/weekly/monthly interval; intraday granularities
// don't carry it, which is fine -- splits/dividends aren't a same-day
// concern at 1m/5m resolution). Skipping this was a real bug, not a
// simplification: raw `quote.close` is NOT split-adjusted, so any stock
// that split or paid a large one-off dividend during the backtest window
// showed up as an overnight price collapse -- e.g. a 1:2 split reads as a
// ~50% single-day "crash" nothing in the market actually caused. That
// contaminated max-drawdown figures for exactly the kind of long-running
// large-cap this app's deep-history backtests care about most (see
// internal/backtest) with a data artifact, not real strategy risk. Open/
// High/Low are scaled by the same ratio as Close so the bar's internal
// shape (today's range, gap from yesterday) stays consistent -- Yahoo
// doesn't publish adjusted O/H/L directly, only adjusted close. Volume is
// left as reported (the standard convention; nothing here needs
// split-adjusted share counts).
func toCandles(parsed *yahooChartResponse) []Candle {
	result := parsed.Chart.Result[0]
	if len(result.Indicators.Quote) == 0 {
		return nil
	}
	q := result.Indicators.Quote[0]

	var adj []*float64
	if len(result.Indicators.AdjClose) > 0 {
		adj = result.Indicators.AdjClose[0].AdjClose
	}

	out := make([]Candle, 0, len(result.Timestamp))
	for i, ts := range result.Timestamp {
		if i >= len(q.Open) || i >= len(q.High) || i >= len(q.Low) || i >= len(q.Close) {
			break
		}
		if q.Open[i] == nil || q.High[i] == nil || q.Low[i] == nil || q.Close[i] == nil {
			continue
		}
		rawClose := *q.Close[i]

		ratio := 1.0
		if i < len(adj) && adj[i] != nil && rawClose > 0 {
			ratio = *adj[i] / rawClose
		}

		var volume int64
		if i < len(q.Volume) && q.Volume[i] != nil {
			volume = int64(*q.Volume[i])
		}
		out = append(out, Candle{
			Time:   time.Unix(ts, 0),
			Open:   *q.Open[i] * ratio,
			High:   *q.High[i] * ratio,
			Low:    *q.Low[i] * ratio,
			Close:  rawClose * ratio,
			Volume: volume,
		})
	}
	return out
}
