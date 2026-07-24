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

// niftyFiftySymbol matches the frontend's NIFTY50_INDEX_SYMBOL
// (frontend/src/lib/nifty50.ts) -- keep these in sync.
const niftyFiftySymbol = "NIFTY 50"

// isIndexSymbol reports whether sym refers to an index rather than a
// tradeable equity scrip. Only NIFTY 50 is wired up today.
func isIndexSymbol(sym string) bool {
	s := strings.ToUpper(strings.TrimSpace(sym))
	return s == "NIFTY 50" || s == "NIFTY50" || s == "NIFTY"
}

// indexQuote fetches NIFTY 50's live level. Structurally different from an
// equity quote (see Quotes in marketdata.go): an index isn't in the scrip
// master, and docs/motilal-oswal-openapi-reference.md only documents this
// endpoint's CSV sibling (?name={BSE|NSE}, returning every index for that
// exchange) -- so this fetches all NSE indices and picks out the NIFTY 50
// row by name, parsed defensively like every other undocumented-shape
// endpoint in this package (see extractField/extractString in client.go).
//
// Unlike equity LTP (documented as paisa), index levels are assumed to be
// returned directly (an index around 24,000 divided by 100 would be
// obviously wrong) -- no /100 conversion applied here. Verify once this
// runs against a real account.
func (c *Client) indexQuote(ctx context.Context, session broker.Session) (broker.Quote, error) {
	body := map[string]any{"exchangename": "NSE"}
	data, err := c.do(ctx, "/rest/report/v3/getindexltpdata", body, &session)
	if err != nil {
		return broker.Quote{}, fmt.Errorf("motilaloswal: fetching index quote: %w", err)
	}

	var rows []map[string]any
	if err := json.Unmarshal(data, &rows); err != nil {
		zap.L().Debug("motilaloswal: unexpected index quote shape", zap.ByteString("data", truncate(data, 500)))
		return broker.Quote{}, fmt.Errorf("motilaloswal: decoding index quote: %w", err)
	}

	for _, row := range rows {
		name := extractString(row, "indexname", "name", "symbol")
		if !strings.EqualFold(strings.TrimSpace(name), niftyFiftySymbol) {
			continue
		}
		return broker.Quote{
			Symbol:        niftyFiftySymbol,
			Price:         extractFloat(row, "ltp", "lasttradedprice", "last"),
			Open:          extractFloat(row, "open"),
			High:          extractFloat(row, "high"),
			Low:           extractFloat(row, "low"),
			PreviousClose: extractFloat(row, "close", "previousclose"),
			Timestamp:     time.Now(),
		}, nil
	}
	return broker.Quote{}, fmt.Errorf("motilaloswal: %s not found in NSE index list", niftyFiftySymbol)
}
