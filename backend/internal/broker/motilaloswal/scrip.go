package motilaloswal

import (
	"context"
	"encoding/json"
	"fmt"
	"ruleforge/internal/broker"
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
	for _, row := range rows {
		symbol := extractString(row, "symbol", "tradingsymbol", "name", "scripname")
		token := extractString(row, "symboltoken", "scripcode", "token", "instrumenttoken")
		exchange := extractString(row, "exchange", "exchangename")
		if symbol == "" || token == "" {
			continue
		}
		if exchange == "" {
			exchange = "NSE"
		}
		parsed[strings.ToUpper(bareSymbol(symbol))] = scripEntry{Exchange: exchange, SymbolToken: token}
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

// bareSymbol strips a "-EQ" series suffix if present, matching how the rest
// of this app keys NSE symbols (see internal/marketdata.NSESymbols).
func bareSymbol(s string) string {
	return strings.TrimSuffix(strings.ToUpper(strings.TrimSpace(s)), "-EQ")
}
