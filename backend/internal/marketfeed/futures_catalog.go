package marketfeed

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"flowtrade/internal/marketdata"
)

// BuildCatalogFromBhavcopy emits a ready-to-paste marketdata.FUTUnderlyings
// block from one day's F&O bhavcopy rows: every distinct single-stock-futures
// underlying, with Name/Sector filled from marketdata.SymbolMap where the
// equity is tracked, and LotSize taken straight from the bhavcopy's board-lot
// column. This is the `cmd/futsync -regen-catalog` output -- a human reviews it
// and replaces the seed list in marketdata/futures.go.
func BuildCatalogFromBhavcopy(rows []FORow, asOf time.Time) string {
	lot := make(map[string]int)
	for _, r := range rows {
		if r.Underlying == "" {
			continue
		}
		if r.LotSize > 0 {
			lot[r.Underlying] = r.LotSize
		} else if _, seen := lot[r.Underlying]; !seen {
			lot[r.Underlying] = 0
		}
	}
	unds := make([]string, 0, len(lot))
	for u := range lot {
		unds = append(unds, u)
	}
	sort.Strings(unds)

	var b strings.Builder
	fmt.Fprintf(&b, "// Regenerated from the NSE F&O bhavcopy dated %s -- %d underlyings.\n",
		asOf.In(IST).Format("2006-01-02"), len(unds))
	b.WriteString("var FUTUnderlyings = []FUTContract{\n")
	for _, u := range unds {
		name, sector := u, ""
		if s, ok := marketdata.SymbolMap[u]; ok {
			name, sector = s.Name, s.Sector
		}
		fmt.Fprintf(&b, "\t{Underlying: %q, Name: %q, Sector: %q, LotSize: %d},\n", u, name, sector, lot[u])
	}
	b.WriteString("}\n")
	return b.String()
}
