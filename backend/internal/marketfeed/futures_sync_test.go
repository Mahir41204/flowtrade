package marketfeed

import (
	"testing"
	"time"

	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"flowtrade/internal/testdb"

	"github.com/google/uuid"
)

// requireSyncTestDB connects to TEST_DATABASE_URL and points database.DB (and
// so marketDB(), which falls back to it) at an isolated schema -- same
// contract as engine's tick_test.go.
func requireSyncTestDB(t *testing.T) {
	t.Helper()
	db := testdb.RequireDB(t, "marketfeed")
	database.DB = db
}

func seedFutureBar(t *testing.T, underlying string, expiry, ts time.Time, settle float64) {
	t.Helper()
	bar := models.FutureContractBar{
		ID: uuid.New(), Underlying: underlying, Expiry: expiry, TS: ts,
		Open: settle, High: settle, Low: settle, Close: settle, Settle: settle,
		LotSize: 100, Source: "test",
	}
	if err := marketDB().Create(&bar).Error; err != nil {
		t.Fatalf("failed to seed future contract bar: %v", err)
	}
}

// TestBuildContinuousFromStoreDoesNotShiftTheDate is the regression for the
// 2026-09-22 bug: a session grouping key of
// r.TS.UTC().Truncate(24*time.Hour), combined with BuildContinuous's own
// istDay(v.date) on the way out, silently relabeled every stored candle two
// calendar days earlier than its real session. The fix removes the redundant
// truncation (every row of one session already shares byte-identical TS), so
// the round-trip through istDay() is now a no-op and the emitted candle's
// date must equal the session's true date, not date-2.
func TestBuildContinuousFromStoreDoesNotShiftTheDate(t *testing.T) {
	requireSyncTestDB(t)
	session := istDay(mustParse(t, "2026-06-15"))
	expiry := istDay(mustParse(t, "2026-06-25"))
	seedFutureBar(t, "TESTCO", expiry, session, 100)

	candles, err := buildContinuousFromStore("TESTCO", 0, RollRule{OffsetDays: 1})
	if err != nil {
		t.Fatalf("buildContinuousFromStore returned an error: %v", err)
	}
	if len(candles) != 1 {
		t.Fatalf("expected exactly 1 candle, got %d", len(candles))
	}
	if !candles[0].Time.Equal(session) {
		t.Errorf("candle Time = %v, want %v (the true session date, not shifted)", candles[0].Time, session)
	}
}

// TestBuildContinuousFromStoreDropsHistoryAcrossAMultiYearGap is the
// regression for the volatility-corruption bug: a stock that cycled off
// NSE's F&O-eligible list and back on leaves a multi-year hole with no
// trading days in between and no valid overlap day to back-adjust across.
// Splicing pre-gap and post-gap history together produces a single
// "session-to-session" return spanning years, which then dominates any
// volatility calculation drawn from it. Only the most recent contiguous run
// (after the gap) must survive.
func TestBuildContinuousFromStoreDropsHistoryAcrossAMultiYearGap(t *testing.T) {
	requireSyncTestDB(t)
	oldSession := istDay(mustParse(t, "2020-01-15"))
	oldExpiry := istDay(mustParse(t, "2020-01-30"))
	seedFutureBar(t, "GAPCO", oldExpiry, oldSession, 40) // pre-gap: a real but stale price level

	newSession := istDay(mustParse(t, "2026-03-31"))
	newExpiry := istDay(mustParse(t, "2026-04-27"))
	seedFutureBar(t, "GAPCO", newExpiry, newSession, 160) // post-gap: resumed trading years later

	candles, err := buildContinuousFromStore("GAPCO", 0, RollRule{OffsetDays: 1})
	if err != nil {
		t.Fatalf("buildContinuousFromStore returned an error: %v", err)
	}
	if len(candles) != 1 {
		t.Fatalf("expected the pre-gap session to be dropped, leaving exactly 1 candle, got %d", len(candles))
	}
	if !candles[0].Time.Equal(newSession) {
		t.Errorf("surviving candle Time = %v, want the post-gap session %v", candles[0].Time, newSession)
	}
	if candles[0].Close != 160 {
		t.Errorf("surviving candle Close = %v, want 160 (the post-gap price, unblended with the pre-gap era)", candles[0].Close)
	}
}

// TestBuildContinuousFromStoreKeepsHistoryAcrossAnOrdinaryHolidayGap confirms
// maxSessionGapDays doesn't over-trigger on a real but ordinary NSE closure
// (a long weekend plus a holiday, well under 15 calendar days) -- only a
// genuine multi-year eligibility gap should cut history.
func TestBuildContinuousFromStoreKeepsHistoryAcrossAnOrdinaryHolidayGap(t *testing.T) {
	requireSyncTestDB(t)
	before := istDay(mustParse(t, "2026-01-01"))
	after := istDay(mustParse(t, "2026-01-06")) // 5 calendar days later -- a normal long weekend
	expiry := istDay(mustParse(t, "2026-01-29"))
	seedFutureBar(t, "HOLIDAYCO", expiry, before, 100)
	seedFutureBar(t, "HOLIDAYCO", expiry, after, 102)

	candles, err := buildContinuousFromStore("HOLIDAYCO", 0, RollRule{OffsetDays: 1})
	if err != nil {
		t.Fatalf("buildContinuousFromStore returned an error: %v", err)
	}
	if len(candles) != 2 {
		t.Fatalf("expected both sessions to survive an ordinary 5-day gap, got %d candle(s)", len(candles))
	}
}

func mustParse(t *testing.T, s string) time.Time {
	t.Helper()
	tm, err := time.Parse("2006-01-02", s)
	if err != nil {
		t.Fatalf("bad test date %q: %v", s, err)
	}
	return tm
}
