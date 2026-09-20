package marketfeed

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// -----------------------------------------------------------------------------
// NSE F&O BHAVCOPY -- the free, end-of-day source for single-stock futures.
// -----------------------------------------------------------------------------
// NSE publishes one zip per trading day containing every derivatives contract's
// OHLC / settlement / open-interest for that session. It is a plain HTTPS
// download (no key -- this keeps the "no market-data API key" convention), but
// the archive host rejects requests without a browser-like User-Agent.
//
// Two layouts exist:
//   - UDiFF "F&O Common Bhavcopy Final" (current, ~2024+):
//     https://nsearchives.nseindia.com/content/fo/BhavCopy_NSE_FO_0_0_0_<YYYYMMDD>_F_0000.csv.zip
//     stock-future rows are FinInstrmTp == "STF".
//   - Legacy DERIVATIVES archive (pre-UDiFF):
//     https://nsearchives.nseindia.com/content/historical/DERIVATIVES/<YYYY>/<MON>/fo<DDMONYYYY>bhav.csv.zip
//     stock-future rows are INSTRUMENT == "FUTSTK". No board-lot column.
//
// FetchFOBhavcopy tries UDiFF first and falls back to legacy, so a 10-year
// backfill spans the format change transparently.
// -----------------------------------------------------------------------------

// futuresPolitenessPause is the delay between per-day bhavcopy fetches -- the
// archive host is undocumented and unauthenticated; this is politeness, not a
// published limit.
const futuresPolitenessPause = 700 * time.Millisecond

// foBhavUserAgent is required -- the archive host sits behind Akamai bot
// management, which resets the connection (not even a clean 403) for
// anything that doesn't look like an actual browser. A self-identifying UA
// like "FlowTrade/1.0" -- even with a "Mozilla/5.0 (compatible; ...)" prefix
// -- gets blocked every time; confirmed 2026-09-20 after a full 10-year
// backfill silently fetched 0/2609 days with no HTTP error surfaced (the
// per-day error is logged at Debug and was swallowed). Only a byte-for-byte
// real Chrome UA gets a 200 from this host -- verified directly with curl
// from the production VM before changing this.
const foBhavUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/128.0.0.0 Safari/537.36"

// FORow is one normalised F&O bhavcopy line for a single-stock FUTURES
// contract. Option and index rows are dropped during parse.
type FORow struct {
	Underlying   string    // NSE symbol (TckrSymb / SYMBOL)
	Expiry       time.Time // contract expiry, IST calendar day at 00:00 UTC
	TradeDate    time.Time // session date, IST calendar day at 00:00 UTC
	Open         float64
	High         float64
	Low          float64
	Close        float64
	Settle       float64
	OpenInterest int64
	Volume       int64
	LotSize      int // 0 for legacy rows (no board-lot column)
}

// nseArchiveBase is the host every bhavcopy layout lives under. A var so tests
// can point it at an httptest.Server.
var nseArchiveBase = "https://nsearchives.nseindia.com"

var foBhavMonths = [...]string{"JAN", "FEB", "MAR", "APR", "MAY", "JUN", "JUL", "AUG", "SEP", "OCT", "NOV", "DEC"}

// udiffURL / legacyURL build the two known download URLs for an IST date.
func udiffURL(date time.Time) string {
	d := date.In(IST)
	return fmt.Sprintf("%s/content/fo/BhavCopy_NSE_FO_0_0_0_%s_F_0000.csv.zip", nseArchiveBase, d.Format("20060102"))
}

func legacyURL(date time.Time) string {
	d := date.In(IST)
	mon := foBhavMonths[int(d.Month())-1]
	return fmt.Sprintf("%s/content/historical/DERIVATIVES/%04d/%s/fo%02d%s%04dbhav.csv.zip",
		nseArchiveBase, d.Year(), mon, d.Day(), mon, d.Year())
}

// FetchFOBhavcopy downloads and parses the NSE F&O bhavcopy for one IST trading
// date, returning only single-stock FUTURES rows. Returns (nil, nil) with no
// error is never used -- a missing file (holiday, not-yet-published) is a real
// error the caller decides how to treat.
func FetchFOBhavcopy(ctx context.Context, httpc *http.Client, date time.Time) ([]FORow, error) {
	if httpc == nil {
		httpc = &http.Client{Timeout: 30 * time.Second}
	}

	// UDiFF first.
	if raw, err := downloadZipCSV(ctx, httpc, udiffURL(date)); err == nil {
		rows, perr := parseUDiFF(raw, date)
		if perr != nil {
			return nil, fmt.Errorf("marketfeed: parsing UDiFF bhavcopy for %s: %w", date.In(IST).Format("2006-01-02"), perr)
		}
		return rows, nil
	}

	// Legacy fallback.
	raw, err := downloadZipCSV(ctx, httpc, legacyURL(date))
	if err != nil {
		return nil, fmt.Errorf("marketfeed: F&O bhavcopy for %s not available (tried UDiFF and legacy): %w",
			date.In(IST).Format("2006-01-02"), err)
	}
	rows, perr := parseLegacy(raw, date)
	if perr != nil {
		return nil, fmt.Errorf("marketfeed: parsing legacy bhavcopy for %s: %w", date.In(IST).Format("2006-01-02"), perr)
	}
	return rows, nil
}

// downloadZipCSV GETs url, expects a zip, and returns the bytes of the single
// CSV inside it.
func downloadZipCSV(ctx context.Context, httpc *http.Client, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", foBhavUserAgent)
	req.Header.Set("Accept", "application/zip,application/octet-stream,*/*")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	// Part of the exact header combination confirmed (via curl, direct
	// against this host) to get a 200 where a bare UA got reset -- see
	// foBhavUserAgent's doc comment.
	req.Header.Set("Referer", "https://www.nseindia.com/")

	resp, err := httpc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: status %d", url, resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20)) // 64 MiB cap -- a day's F&O bhavcopy is ~5 MiB
	if err != nil {
		return nil, err
	}

	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		return nil, fmt.Errorf("not a zip (%s): %w", url, err)
	}
	for _, f := range zr.File {
		if !strings.HasSuffix(strings.ToLower(f.Name), ".csv") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		csvBytes, err := io.ReadAll(io.LimitReader(rc, 128<<20))
		rc.Close()
		if err != nil {
			return nil, err
		}
		return csvBytes, nil
	}
	return nil, fmt.Errorf("no .csv inside zip (%s)", url)
}

// headerIndex maps trimmed, upper-cased header names to their column index so
// parsing survives column reordering between NSE format revisions.
func headerIndex(header []string) map[string]int {
	m := make(map[string]int, len(header))
	for i, h := range header {
		m[strings.ToUpper(strings.TrimSpace(h))] = i
	}
	return m
}

func pick(row []string, idx map[string]int, names ...string) string {
	for _, n := range names {
		if i, ok := idx[n]; ok && i < len(row) {
			return strings.TrimSpace(row[i])
		}
	}
	return ""
}

func atof(s string) float64 {
	f, _ := strconv.ParseFloat(strings.ReplaceAll(s, ",", ""), 64)
	return f
}

func atoi64(s string) int64 {
	// Some columns carry decimals (e.g. "1234.0") -- parse as float then floor.
	f, _ := strconv.ParseFloat(strings.ReplaceAll(s, ",", ""), 64)
	return int64(f)
}

// istDay normalises y/m/d to that IST calendar day at 00:00, expressed in UTC,
// matching how models.FutureContractBar.TS/Expiry are stored.
func istDay(t time.Time) time.Time {
	l := t.In(IST)
	return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, IST).UTC()
}

// parseUDiFF handles the current "F&O Common Bhavcopy Final" layout.
func parseUDiFF(csvBytes []byte, date time.Time) ([]FORow, error) {
	r := csv.NewReader(bytes.NewReader(csvBytes))
	r.FieldsPerRecord = -1
	records, err := r.ReadAll()
	if err != nil {
		return nil, err
	}
	if len(records) < 2 {
		return nil, fmt.Errorf("empty bhavcopy")
	}
	idx := headerIndex(records[0])
	tradeDay := istDay(date)

	out := make([]FORow, 0, 256)
	for _, rec := range records[1:] {
		if len(rec) == 0 {
			continue
		}
		instr := strings.ToUpper(pick(rec, idx, "FININSTRMTP", "FinInstrmTp"))
		if instr != "STF" { // single-stock future only (IDF/STO/IDO/IDX dropped)
			continue
		}
		sym := pick(rec, idx, "TCKRSYMB", "TckrSymb")
		if sym == "" {
			continue
		}
		expRaw := pick(rec, idx, "XPRYDT", "XpryDt", "FININSTRMACTLXPRYDT", "FinInstrmActlXpryDt")
		exp, ok := parseAnyDate(expRaw)
		if !ok {
			continue
		}
		row := FORow{
			Underlying:   strings.ToUpper(sym),
			Expiry:       istDay(exp),
			TradeDate:    tradeDay,
			Open:         atof(pick(rec, idx, "OPNPRIC", "OpnPric")),
			High:         atof(pick(rec, idx, "HGHPRIC", "HghPric")),
			Low:          atof(pick(rec, idx, "LWPRIC", "LwPric")),
			Close:        atof(pick(rec, idx, "CLSPRIC", "ClsPric")),
			Settle:       atof(pick(rec, idx, "STTLMPRIC", "SttlmPric")),
			OpenInterest: atoi64(pick(rec, idx, "OPNINTRST", "OpnIntrst")),
			Volume:       atoi64(pick(rec, idx, "TTLTRADGVOL", "TtlTradgVol")),
			LotSize:      int(atoi64(pick(rec, idx, "NEWBRDLOTQTY", "NewBrdLotQty"))),
		}
		out = append(out, row)
	}
	return out, nil
}

// parseLegacy handles the pre-UDiFF DERIVATIVES archive layout.
func parseLegacy(csvBytes []byte, date time.Time) ([]FORow, error) {
	r := csv.NewReader(bytes.NewReader(csvBytes))
	r.FieldsPerRecord = -1
	records, err := r.ReadAll()
	if err != nil {
		return nil, err
	}
	if len(records) < 2 {
		return nil, fmt.Errorf("empty bhavcopy")
	}
	idx := headerIndex(records[0])
	tradeDay := istDay(date)

	out := make([]FORow, 0, 256)
	for _, rec := range records[1:] {
		if len(rec) == 0 {
			continue
		}
		if strings.ToUpper(pick(rec, idx, "INSTRUMENT")) != "FUTSTK" {
			continue
		}
		sym := pick(rec, idx, "SYMBOL")
		if sym == "" {
			continue
		}
		exp, ok := parseAnyDate(pick(rec, idx, "EXPIRY_DT"))
		if !ok {
			continue
		}
		out = append(out, FORow{
			Underlying:   strings.ToUpper(sym),
			Expiry:       istDay(exp),
			TradeDate:    tradeDay,
			Open:         atof(pick(rec, idx, "OPEN")),
			High:         atof(pick(rec, idx, "HIGH")),
			Low:          atof(pick(rec, idx, "LOW")),
			Close:        atof(pick(rec, idx, "CLOSE")),
			Settle:       atof(pick(rec, idx, "SETTLE_PR")),
			OpenInterest: atoi64(pick(rec, idx, "OPEN_INT")),
			Volume:       atoi64(pick(rec, idx, "CONTRACTS")),
			LotSize:      0, // legacy layout carries no board-lot column
		})
	}
	return out, nil
}

// parseAnyDate accepts the handful of date spellings NSE bhavcopies use:
// "2006-01-02", "02-Jan-2006", "02-JAN-2006", "02/01/2006".
func parseAnyDate(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{"2006-01-02", "02-Jan-2006", "02-JAN-2006", "02/01/2006", "2006-01-02T15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	// Legacy files sometimes use all-caps month; time.Parse is case-sensitive
	// on the "Jan" token, so try a title-cased retry.
	if len(s) >= 11 {
		tc := s[:3] + strings.ToLower(s[3:])
		if t, err := time.Parse("02-Jan-2006", tc); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// nearMonthByUnderlying picks, per underlying, the row whose expiry is the
// EARLIEST one still on or after `date` -- the front (near-month) contract.
func nearMonthByUnderlying(rows []FORow, date time.Time) map[string]FORow {
	day := istDay(date)
	out := make(map[string]FORow)
	for _, r := range rows {
		if r.Expiry.Before(day) {
			continue
		}
		cur, ok := out[r.Underlying]
		if !ok || r.Expiry.Before(cur.Expiry) {
			out[r.Underlying] = r
		}
	}
	return out
}

// nextMonthByUnderlying picks, per underlying, the row whose expiry is the
// SECOND-earliest on or after `date` -- the contract the near month rolls into.
func nextMonthByUnderlying(rows []FORow, date time.Time) map[string]FORow {
	day := istDay(date)
	// Collect valid expiries per underlying, sorted.
	byUnd := make(map[string][]FORow)
	for _, r := range rows {
		if r.Expiry.Before(day) {
			continue
		}
		byUnd[r.Underlying] = append(byUnd[r.Underlying], r)
	}
	out := make(map[string]FORow)
	for und, list := range byUnd {
		sortRowsByExpiry(list)
		if len(list) >= 2 {
			out[und] = list[1]
		}
	}
	return out
}

func sortRowsByExpiry(rows []FORow) {
	for i := 1; i < len(rows); i++ {
		for j := i; j > 0 && rows[j].Expiry.Before(rows[j-1].Expiry); j-- {
			rows[j], rows[j-1] = rows[j-1], rows[j]
		}
	}
}
