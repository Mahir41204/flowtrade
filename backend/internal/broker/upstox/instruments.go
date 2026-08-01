package upstox

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"go.uber.org/zap"
)

// instrumentMasterURL is Upstox's published NSE instrument master -- a
// gzipped JSON array covering every NSE-listed instrument (equity,
// derivatives, indices), refreshed by Upstox periodically. There is no
// per-symbol lookup endpoint; every real Upstox integration is expected to
// download this and resolve symbol -> instrument_key locally, the same role
// motilaloswal's scrip.go plays for MO's own scrip master.
const instrumentMasterURL = "https://assets.upstox.com/market-quote/instruments/exchange/NSE.json.gz"

const instrumentMasterTTL = 12 * time.Hour

// instrumentRecord is the subset of fields this adapter needs from each
// instrument master row -- see this package's doc comment for the full
// documented shape (also carries name/isin/lot_size/tick_size/etc, unused
// here).
type instrumentRecord struct {
	Segment        string `json:"segment"`
	InstrumentType string `json:"instrument_type"`
	InstrumentKey  string `json:"instrument_key"`
	TradingSymbol  string `json:"trading_symbol"`
}

// resolveInstrumentKey maps a bare NSE trading symbol (e.g. "RELIANCE") to
// Upstox's own instrument_key (e.g. "NSE_EQ|INE002A01018"), which every
// quote/candle/order endpoint requires instead of the plain symbol. Cached
// with the same refresh-on-stale, serve-stale-on-refresh-failure pattern as
// motilaloswal.Client.resolveScrip.
func (c *Client) resolveInstrumentKey(ctx context.Context, symbol string) (string, error) {
	c.instrumentsMu.Lock()
	defer c.instrumentsMu.Unlock()

	if time.Since(c.instrumentsAt) > instrumentMasterTTL || len(c.instrumentsBy) == 0 {
		if err := c.refreshInstrumentMasterLocked(ctx); err != nil {
			if len(c.instrumentsBy) == 0 {
				return "", fmt.Errorf("upstox: resolving instrument key for %s: %w", symbol, err)
			}
			zap.L().Warn("upstox: failed to refresh instrument master, serving stale cache",
				zap.Error(err), zap.Time("cached_at", c.instrumentsAt))
		}
	}

	key, ok := c.instrumentsBy[strings.ToUpper(symbol)]
	if !ok {
		return "", fmt.Errorf("upstox: no instrument_key found for symbol %q", symbol)
	}
	return key, nil
}

func (c *Client) refreshInstrumentMasterLocked(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, instrumentMasterURL, nil)
	if err != nil {
		return fmt.Errorf("building instrument master request: %w", err)
	}

	res, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("fetching instrument master: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		return fmt.Errorf("instrument master fetch returned status %d", res.StatusCode)
	}

	gz, err := gzip.NewReader(res.Body)
	if err != nil {
		return fmt.Errorf("decompressing instrument master: %w", err)
	}
	defer gz.Close()

	var records []instrumentRecord
	if err := json.NewDecoder(gz).Decode(&records); err != nil {
		return fmt.Errorf("decoding instrument master: %w", err)
	}

	// NSE_EQ is the cash-equity segment -- the only one this app trades (see
	// CLAUDE.md's "whole shares" rule). The same master file also carries
	// NSE's derivatives/index segments, which are deliberately excluded here
	// rather than just unused: a stray symbol collision between an equity
	// and, say, an index-derivative sharing a short code would otherwise
	// silently resolve to the wrong instrument.
	by := make(map[string]string, len(records))
	for _, r := range records {
		if r.Segment != "NSE_EQ" {
			continue
		}
		by[strings.ToUpper(r.TradingSymbol)] = r.InstrumentKey
	}
	if len(by) == 0 {
		return fmt.Errorf("instrument master had no NSE_EQ entries")
	}

	c.instrumentsBy = by
	c.instrumentsAt = time.Now()
	zap.L().Info("upstox: refreshed instrument master", zap.Int("nse_eq_symbols", len(by)))
	return nil
}
