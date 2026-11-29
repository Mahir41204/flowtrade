package motilaloswal

import (
	"context"
	"encoding/json"
	"flowtrade/internal/broker"
	"fmt"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"
)

// resolveScrip maps a bare NSE symbol ("RELIANCE") to the exchange +
// symboltoken the order/quote endpoints need, refreshing the cached scrip
// master if it's stale or empty. Cached at the Client level (shared across
// every user) since the symbol list itself isn't user-specific -- only the
// session used to fetch it is.
func (c *Client) resolveScrip(ctx context.Context, session broker.Session, symbol string) (scripEntry, error) {
	c.scripMu.Lock()
	stale := time.Since(c.scripAt) > scripMasterTTL || len(c.scripBy) == 0
	c.scripMu.Unlock()

	if stale {
		if err := c.refreshScripMaster(ctx, session); err != nil {
			return scripEntry{}, err
		}
	}

	c.scripMu.Lock()
	defer c.scripMu.Unlock()
	entry, ok := c.scripBy[strings.ToUpper(bareSymbol(symbol))]
	if !ok {
		return scripEntry{}, fmt.Errorf("motilaloswal: symbol %q not found in scrip master", symbol)
	}
	return entry, nil
}

// refreshScripMaster fetches the NSE scrip list. The exact request field
// name ("exchangename", guessed from the CSV endpoint's query param of the
// same name) and response field names aren't fully specified in
// docs/motilal-oswal-openapi-reference.md -- parsed defensively with
// extractField/extractString; check the zap.Debug log of the first row if
// this returns zero symbols against a real account.
func (c *Client) refreshScripMaster(ctx context.Context, session broker.Session) error {
	body := map[string]any{"exchangename": "NSE"}
	data, err := c.do(ctx, "/rest/report/v3/getscripsbyexchangename", body, &session)
	if err != nil {
		return fmt.Errorf("motilaloswal: fetching scrip master: %w", err)
	}

	var rows []map[string]any
	if err := json.Unmarshal(data, &rows); err != nil {
		zap.L().Debug("motilaloswal: unexpected scrip master shape", zap.ByteString("data", truncate(data, 500)))
		return fmt.Errorf("motilaloswal: decoding scrip master: %w", err)
	}
	if len(rows) > 0 {
		zap.L().Debug("motilaloswal: scrip master first row", zap.Any("row", rows[0]))
	}

	parsed := make(map[string]scripEntry, len(rows))
	seriesOf := make(map[string]string, len(rows))
	for _, row := range rows {
		symbol := scripSymbol(row)
		token := extractString(row, "scripcode", "symboltoken", "token", "instrumenttoken")
		if symbol == "" || token == "" || token == "0" {
			continue
		}
		// Read exchangename ("NSE") ahead of exchange -- the latter is a
		// numeric code (0 for NSE) in MO's actual response, not a name.
		exchange := extractString(row, "exchangename", "exchange")
		if exchange == "" || exchange == "0" {
			exchange = "NSE"
		}

		key := strings.ToUpper(bareSymbol(symbol))
		series := strings.ToUpper(strings.TrimSpace(extractString(row, "optiontype", "series")))
		// One symbol can list under several series (EQ, BE, SM...). Plain
		// "buy RELIANCE" means the cash-equity listing, so let an EQ row win
		// and never let a non-EQ row overwrite one.
		if _, exists := parsed[key]; exists && (seriesOf[key] == equitySeries || series != equitySeries) {
			continue
		}
		parsed[key] = scripEntry{
			Exchange: exchange, SymbolToken: token,
			TickSize: extractFloat(row, "ticksize", "tick_size"),
		}
		seriesOf[key] = series
	}
	if len(parsed) == 0 {
		return fmt.Errorf("motilaloswal: scrip master parsed to zero symbols")
	}

	c.scripMu.Lock()
	c.scripBy = parsed
	c.scripAt = time.Now()
	c.scripMu.Unlock()

	zap.L().Info("motilaloswal: scrip master refreshed", zap.Int("symbols", len(parsed)))
	return nil
}

// equitySeries is MO's series code for a cash-equity listing (carried in
// each scrip row's `optiontype` field, despite the name).
const equitySeries = "EQ"

// tokenNumber returns the scrip token as an integer for use in a request
// body. MO rejects a quoted token: getltpdata answers MO1050 "Invalid Input
// Parameter" when scripcode arrives as a JSON string but succeeds with the
// same value as a number (both verified live), so request bodies must carry
// it numerically.
func (s scripEntry) tokenNumber() (int64, error) {
	n, err := strconv.ParseInt(strings.TrimSpace(s.SymbolToken), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("motilaloswal: scrip token %q isn't numeric: %w", s.SymbolToken, err)
	}
	return n, nil
}

// scripSymbol pulls the bare trading symbol out of a scrip master row.
// MO returns it as `scripshortname` ("RELIANCE"); `scripname` is that same
// symbol with the series appended ("RELIANCE EQ"), so keying on scripname
// never matches a plain symbol lookup -- verified against the live
// response, where every NIFTY 50 constituent has a unique scripshortname
// within the EQ series.
func scripSymbol(row map[string]any) string {
	if s := extractString(row, "scripshortname", "symbol", "tradingsymbol"); s != "" {
		return s
	}
	if fields := strings.Fields(extractString(row, "scripname")); len(fields) > 0 {
		return fields[0]
	}
	return ""
}

// bareSymbol strips a "-EQ" series suffix if present, matching how the rest
// of this app keys NSE symbols (see internal/marketdata.NSESymbols).
// bareSymbol strips MO's equity-segment suffix so Position/Holding symbols
// line up with the bare tickers this app tracks orders under (see
// reconcile.go's trackedSymbols). Handles both separators: "-EQ" was the
// original guess, but a real live Positions response came back
// space-separated ("BAJFINANCE EQ") -- with only the hyphen form stripped,
// that position kept its " EQ" suffix and never matched the bare-ticker
// local order it actually corresponded to, so every real equity position
// falsely reconciled as "untracked".
func bareSymbol(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	s = strings.TrimSuffix(s, "-EQ")
	s = strings.TrimSuffix(s, " EQ")
	return strings.TrimSpace(s)
}
