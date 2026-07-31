package models

// BacktestUnsupported records which strategies the daily-bar backtest harness
// (internal/backtest) structurally cannot price, and why, in the words a user
// who clicked "Run backtest" will read.
//
// It lives in models rather than in either package that consumes it because
// both need it and neither can import the other: internal/backtest refuses
// the run, internal/database stamps the fact onto the seeded marketplace row
// so the strategy detail page can say so BEFORE the user clicks, and
// internal/engine (the obvious home, since this is a fact about strategies)
// already imports internal/database, which rules out the reverse edge.
//
// Why any of this is needed. The harness steps one DAY at a time, passing the
// bar's own timestamp as the strategy's clock, and fills both legs of a trade
// at that day's CLOSE. The three session strategies
// (internal/engine/session_strategies.go) are invisible to both properties:
// one enters and exits inside a single session, one's entire return IS the
// close-to-open gap that a close-to-close fill measures none of, and all three
// gate on a time of day that a daily replay never advances through. A run
// would not be imprecise, it would be systematically meaningless -- a flat or
// zero-trade result published next to twenty-two real backtests, which reads
// as a verdict on the strategy rather than a limitation of the tool.
//
// Measuring these needs an intraday replay harness: minute or 5-minute bars,
// session-clock aware, filling at the bar in hand. The collector already
// stores 5-minute bars through the session, so the data side is partly there;
// the harness is not, and building it is a separate project.
var BacktestUnsupported = map[string]string{
	"preopen_gap_fade": "Pre-Open Gap Fade opens and closes a position inside a single session, off the morning auction price. This backtest steps one day at a time and fills at the day's close, so it can see neither leg of that trade.",
	"overnight_drift":  "Overnight Drift's entire return is the close-to-open gap. This backtest fills both the entry and the exit at a day's close, which measures none of that move -- it would report a flat result however the strategy actually performs.",
	"global_cue_gap":   "Global Cue Follow-Through trades the intraday transmission of an overnight move, entering in the morning window and exiting the same session. A daily-bar replay has no intraday clock and fills at the close, so it cannot reproduce either side.",
}

// BacktestStatusNotApplicable is the Strategy.Stats "backtest_status" value
// for the strategies above. Distinct from "pending", which promises a
// backtest that just hasn't been run yet -- the frontend renders the two
// differently, because offering a "Run backtest now" button that can only
// ever return an error is worse than saying plainly that it can't be done.
const BacktestStatusNotApplicable = "not_applicable"

// BacktestUnsupportedReason returns why this engine key can't be backtested
// here, and whether it is one of them.
func BacktestUnsupportedReason(engineKey string) (string, bool) {
	why, ok := BacktestUnsupported[engineKey]
	return why, ok
}
