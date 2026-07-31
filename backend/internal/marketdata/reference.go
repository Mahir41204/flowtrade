package marketdata

// -----------------------------------------------------------------------------
// REFERENCE SERIES -- real market data collected for SIGNAL ONLY, never traded.
// -----------------------------------------------------------------------------
// Every other price series in this package exists because something can be
// bought with it: NSESymbols are the tradeable stock universe, AssetClasses
// are the ETF sleeves the allocation strategies hold. A reference series is
// the third kind -- a real, collected, chartable price series that no code
// path may ever turn into an order.
//
// It exists for one strategy (engine.GlobalCueGap, the "SGX/GIFT Nifty"
// strategy). That strategy needs to know what the world did between India's
// close and India's next open, and the answer to that question is a US index
// -- an instrument this app cannot and should not trade.
//
// Why not GIFT Nifty itself, which is what the strategy is actually named
// after? Because it is not obtainable here:
//
//   - SGX Nifty stopped existing as a live benchmark in July 2023, when
//     trading migrated to GIFT Nifty on NSE International Exchange under the
//     NSE-SGX Connect arrangement.
//   - GIFT Nifty is not on the free Yahoo chart endpoint this app's collector
//     uses (verified: GIFTNIFTY, GIFTNIFTY.NS and NIFTY_F1.NS all return 404,
//     while ^NSEI, ^GSPC, ^IXIC, ES=F and NQ=F all return 200).
//   - The one real broker adapter (internal/broker/motilaloswal) is hardcoded
//     to exchangename "NSE" throughout; NSE IX is a separate IFSC-registered
//     venue it has no access to.
//
// So the series is unavailable, but the INFORMATION it carries is not. GIFT
// Nifty's role in the Indian session is to transmit the overnight global move
// into the Indian open; overnight, the dominant input to that move is the US
// cash session. That input is free, real, and -- crucially -- cleanly datable
// against IST, which is why the cash indices are used here rather than the
// CME futures (ES=F/NQ=F) that track GIFT Nifty more closely in wall-clock
// terms. See SessionNote below, and engine.GlobalCueGap's own doc comment for
// the timezone arithmetic that depends on it.
//
// A better version of this would read GIFT Nifty directly, or at minimum the
// index futures, and would then also capture the 21:00-03:45 UTC stretch the
// cash close misses. Both need a data vendor with an actual contract, which
// is a procurement decision rather than a code change -- swapping the series
// underneath this file is a one-line change to the list below plus its
// livemarket.yahooSymbol case.

// ReferenceSeries is one such series.
type ReferenceSeries struct {
	// Key is what this series is stored under in models.MarketBar, what the
	// collector polls it by, and what strategies look it up by in
	// engine.StrategyContext.Candles.
	//
	// It is deliberately NOT a tradeable ticker and deliberately not a real
	// exchange symbol: it appears in neither NSESymbols nor AssetClasses, so
	// SymbolMap and IsAssetKey both miss it, which is what keeps it out of
	// every path that could turn a symbol into an order --
	// handlers.ManualTradeHandler.Place rejects it as an unknown symbol,
	// engine.ResolveUniverse drops it from a watchlist, and no strategy may
	// emit a TargetPosition for it (see IsReferenceSeries, which the engine
	// enforces with).
	Key string

	Name string

	// Upstream is the vendor symbol Key resolves to. The mapping itself lives
	// in livemarket.yahooSymbol, alongside the ^NSEI/^NSEBANK cases it
	// belongs with; this field records the same fact next to the series
	// definition so the two can be pinned against each other by test rather
	// than drifting apart silently.
	Upstream string

	// SessionNote records WHEN this series' bar for a given date is complete
	// relative to IST. This is load-bearing, not documentation trivia: any
	// strategy reading it is doing cross-timezone date alignment, and the
	// whole approach is only valid because the window below sits entirely
	// between one Indian close and the next Indian open.
	SessionNote string
}

const (
	// RefUSLargeCap is the S&P 500 cash index -- the default overnight cue.
	RefUSLargeCap = "US500"
	// RefUSTech is the Nasdaq Composite, collected alongside so a strategy
	// can be configured onto a tech-weighted cue instead (Indian IT names
	// track it more closely than they do the broad market).
	RefUSTech = "USTECH"
)

// usSessionNote is shared by both entries below because both are US cash
// indices trading the identical 09:30-16:00 ET session.
//
// The arithmetic that matters, in UTC:
//
//	India's session for date D:   03:45 -> 10:00 UTC on D
//	US cash session for date D:   13:30 -> 21:00 UTC on D
//	India's session for date D+1: 03:45 -> 10:00 UTC on D+1
//
// The US session for D therefore opens 3.5 hours AFTER India closes on D and
// closes 6.75 hours BEFORE India opens on D+1 -- it falls entirely inside the
// overnight window, with no overlap on either side. That is what makes "the
// most recent US bar strictly before today's IST date" an exact answer to
// "what did the world do while India was shut", with no partial bars to
// filter out and no double-counting of a move India already traded through.
//
// It is also why the cash index beats the future here. ES=F/NQ=F keep
// trading through the Indian session, so their bar for the current date is
// live and half-formed at the moment a strategy reads it, and Yahoo stamps
// their daily bars at 00:00 ET besides -- both of which turn a clean date
// comparison into a guess.
const usSessionNote = "09:30-16:00 ET = 19:00-02:30 IST -- opens after India's close and settles before India's next open, so a completed bar for US date D is exactly the overnight cue for India's date D+1 open."

var ReferenceSeriesList = []ReferenceSeries{
	{
		Key:         RefUSLargeCap,
		Name:        "S&P 500 (overnight global cue)",
		Upstream:    "^GSPC",
		SessionNote: usSessionNote,
	},
	{
		Key:         RefUSTech,
		Name:        "Nasdaq Composite (overnight global cue, tech-weighted)",
		Upstream:    "^IXIC",
		SessionNote: usSessionNote,
	},
}

var ReferenceSeriesMap map[string]ReferenceSeries

func init() {
	ReferenceSeriesMap = make(map[string]ReferenceSeries, len(ReferenceSeriesList))
	for _, r := range ReferenceSeriesList {
		ReferenceSeriesMap[r.Key] = r
	}
}

// IsReferenceSeries reports whether symbol is a signal-only series. Anything
// this returns true for must never become an order -- see the Key field's doc
// comment for the paths that rely on it.
func IsReferenceSeries(symbol string) bool {
	_, ok := ReferenceSeriesMap[symbol]
	return ok
}

// ReferenceSeriesKeys returns every reference key, for the collector's fetch
// universe (see CollectorSymbols) and the engine's per-tick candle load.
func ReferenceSeriesKeys() []string {
	out := make([]string, 0, len(ReferenceSeriesList))
	for _, r := range ReferenceSeriesList {
		out = append(out, r.Key)
	}
	return out
}
