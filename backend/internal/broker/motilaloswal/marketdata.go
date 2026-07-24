package motilaloswal

import (
	"context"
	"encoding/json"
	"fmt"
	"ruleforge/internal/broker"
	"time"

	"go.uber.org/zap"
)

// Quotes fetches LTP/touchline data per bare NSE symbol via getltpdata.
// Called once per symbol -- the doc doesn't describe a batched form, so
// this is the safe assumption; if MO's endpoint does accept a symbol list,
// this is the one place to change to batch it.
//
// LTP-family values (open/high/low/close/ltp) are documented as returned in
// paisa, not rupees -- divided by 100 below.
func (c *Client) Quotes(ctx context.Context, session broker.Session, symbols []string) (map[string]broker.Quote, error) {
	if !c.Configured() {
		return nil, broker.ErrNotConfigured
	}

	out := make(map[string]broker.Quote, len(symbols))
	now := time.Now()

	for _, sym := range symbols {
		if isIndexSymbol(sym) {
			q, err := c.indexQuote(ctx, session)
			if err != nil {
				zap.L().Warn("motilaloswal: index quote fetch failed", zap.String("symbol", sym), zap.Error(err))
				continue
			}
			out[sym] = q
			continue
		}

		scrip, err := c.resolveScrip(ctx, session, sym)
		if err != nil {
			zap.L().Warn("motilaloswal: skipping unresolvable symbol", zap.String("symbol", sym), zap.Error(err))
			continue
		}

		token, err := scrip.tokenNumber()
		if err != nil {
			zap.L().Warn("motilaloswal: skipping symbol with a non-numeric token",
				zap.String("symbol", sym), zap.Error(err))
			continue
		}

		body := map[string]any{
			"userid":    session.ExternalUserID,
			"exchange":  scrip.Exchange,
			"scripcode": token,
		}
		data, err := c.do(ctx, "/rest/report/v3/getltpdata", body, &session)
		if err != nil {
			zap.L().Warn("motilaloswal: quote fetch failed", zap.String("symbol", sym), zap.Error(err))
			continue
		}

		var row map[string]any
		if err := json.Unmarshal(data, &row); err != nil {
			zap.L().Debug("motilaloswal: unexpected quote shape", zap.String("symbol", sym), zap.ByteString("data", truncate(data, 300)))
			continue
		}

		out[sym] = broker.Quote{
			Symbol:        sym,
			Price:         extractFloat(row, "ltp", "lasttradedprice") / 100,
			Open:          extractFloat(row, "open") / 100,
			High:          extractFloat(row, "high") / 100,
			Low:           extractFloat(row, "low") / 100,
			PreviousClose: extractFloat(row, "close") / 100,
			Volume:        int64(extractFloat(row, "volume", "totaltradedqty")),
			Timestamp:     now,
		}
	}
	return out, nil
}

// Candles fetches EOD (daily) OHLCV bars via geteoddatabyexchangename.
//
// Be aware what this endpoint actually is, verified live: it ignores the
// scripcode in the request and answers with EVERY scrip on the exchange
// (5,028 rows) for a SINGLE date -- it's a whole-market end-of-day
// snapshot, not per-symbol history. So the response has to be filtered to
// the requested scrip here (not doing so was why every symbol rendered an
// identical chart), and MO exposes no historical/intraday candle endpoint
// at all, meaning this can only ever return today's single bar. A real
// multi-day chart has to come from somewhere else (see internal/livemarket).
//
// interval/outputSize are accepted for interface-compatibility with other
// brokers and don't affect the request.
func (c *Client) Candles(ctx context.Context, session broker.Session, symbol string, interval string, outputSize int) ([]broker.Candle, error) {
	if !c.Configured() {
		return nil, broker.ErrNotConfigured
	}
	if isIndexSymbol(symbol) {
		// No documented historical-candle endpoint for an index (only
		// current-level LTP, see index.go) -- fail clearly rather than
		// silently trying (and failing) the equity scrip-master path.
		return nil, fmt.Errorf("motilaloswal: historical chart data isn't available for %s", niftyFiftySymbol)
	}
	scrip, err := c.resolveScrip(ctx, session, symbol)
	if err != nil {
		return nil, err
	}

	body := map[string]any{
		"userid":       session.ExternalUserID,
		"exchangename": scrip.Exchange,
		"scripcode":    scrip.SymbolToken,
	}
	data, err := c.do(ctx, "/rest/report/v3/geteoddatabyexchangename", body, &session)
	if err != nil {
		return nil, fmt.Errorf("motilaloswal: fetching candles: %w", err)
	}

	var rows []map[string]any
	if err := json.Unmarshal(data, &rows); err != nil {
		zap.L().Debug("motilaloswal: unexpected EOD data shape", zap.ByteString("data", truncate(data, 500)))
		return nil, fmt.Errorf("motilaloswal: decoding EOD data: %w", err)
	}

	out := make([]broker.Candle, 0, 1)
	for _, row := range rows {
		// The response covers the whole exchange -- keep only our scrip.
		if extractString(row, "scripcode") != scrip.SymbolToken {
			continue
		}

		dateStr := extractString(row, "date", "tradedate")
		t, _ := time.Parse("02-01-2006", dateStr)
		if t.IsZero() {
			t, _ = time.Parse("2006-01-02", dateStr)
		}
		// No /100 here, unlike Quotes: this endpoint reports rupees, while
		// getltpdata reports paisa (both verified live against RELIANCE --
		// EOD close 1272.2 vs LTP close 127220 for the same session).
		out = append(out, broker.Candle{
			Time:   t,
			Open:   extractFloat(row, "open"),
			High:   extractFloat(row, "high"),
			Low:    extractFloat(row, "low"),
			Close:  extractFloat(row, "close"),
			Volume: int64(extractFloat(row, "volume", "totaltradedqty")),
		})
	}

	if outputSize > 0 && len(out) > outputSize {
		out = out[len(out)-outputSize:]
	}
	return out, nil
}
