package engine

import (
	"encoding/json"
	"flowtrade/internal/database"
	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

// UniverseSource names where an automation's candidate pool came from, so a
// journal row or a log line can say which of the rules below applied rather
// than leaving the user to guess why a strategy considered a particular set
// of stocks. Not the same set as the UniverseMode* constants just below:
// mode is the user's INPUT (what they chose at deploy time), source is the
// OUTCOME (what ResolveUniverse actually did, which for mode=custom can
// still fall through to the full index -- see ResolveUniverse's doc comment).
const (
	// UniverseAutomation means this automation's own Symbols list (mode
	// "custom") resolved to at least one real, tracked symbol.
	UniverseAutomation = "automation"
	// UniverseWatchlist means mode "watchlist" and the user has explicitly
	// added stocks, and the strategy was confined to those.
	UniverseWatchlist = "watchlist"
	// UniverseDefault means the full tracked NSE universe was used --
	// either mode "all" was chosen outright, or "watchlist"/"custom"
	// resolved to nothing (empty watchlist, or every custom symbol was
	// invalid). The value predates the NIFTY 500 expansion and stays
	// "nifty500" going forward for readability; historical rows written
	// before 2026-08 stored the literal "nifty50", which was accurate at
	// the time and is never rewritten (append-only, see CLAUDE.md) -- treat
	// both as meaning the same thing when displaying old vs. new records.
	UniverseDefault = "nifty500"
)

// UniverseMode is the deploy-time CHOICE of which rule governs an
// automation's candidate pool -- stored on models.Automation.UniverseMode.
// Three options, in the priority ResolveUniverse applies them:
const (
	// UniverseModeAll ignores the watchlist entirely and always ranks over
	// the full tracked universe -- the default for new deployments (a user
	// who wants a narrower pool has to say so explicitly; see
	// automation.go's Create for why "all" beat "watchlist" as the default
	// once the tracked universe grew to NIFTY 500 -- most users have no
	// watchlist opinion and shouldn't be silently confined to one).
	UniverseModeAll = "all"
	// UniverseModeWatchlist is the pre-2026-08 behavior, kept as the column
	// default so every row written before this field existed keeps behaving
	// exactly as it did: the user's watchlist if non-empty, else the full
	// index.
	UniverseModeWatchlist = "watchlist"
	// UniverseModeCustom uses this automation's own Symbols list,
	// independent of the user's watchlist and every other automation.
	UniverseModeCustom = "custom"
)

// automationSymbols parses Automation.Symbols (a JSON array of tickers,
// "[]" when unset) into a plain slice. Malformed/empty JSON is treated as
// "no override" rather than an error -- see that field's own doc comment.
func automationSymbols(raw string) []string {
	if raw == "" || raw == "[]" {
		return nil
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	return out
}

// ResolveUniverse returns the candidate pool one automation is allowed to
// consider, and which rule produced it.
//
// This is the "pool" half of stock selection; the strategy's own ranking is
// the "pick" half, and the two are deliberately separate. Before this
// existed every strategy ranked over the full tracked index regardless of
// what the user had actually shown interest in, so deploying anything
// immediately spread orders across the whole thing -- which reads as the
// engine trading at random even though each individual pick was ranked, and
// guarantees most candidates get rejected for want of capital once the
// account is spread that thin. That's still exactly what mode "all" does on
// purpose (it's the default now -- see UniverseModeAll's doc comment); the
// difference is it's a stated choice with a warning shown at deploy time
// (see the frontend deploy page), not a silent default nobody picked.
//
// mode picks the rule (see the UniverseMode* constants); customSymbols is
// only consulted for UniverseModeCustom.
//
// Note what this does NOT do: it never widens the pool beyond the tracked
// NSE list (a custom or watchlist entry with no market data behind it is
// dropped, not traded on faith), and it has no say in which pool members
// actually get bought -- that stays with the strategy's own criteria
// (momentum rank, F-Score, relative strength, ...) and then the Risk Engine.
func ResolveUniverse(userID uuid.UUID, mode string, customSymbols []string) (symbols []marketdata.Symbol, source string) {
	switch mode {
	case UniverseModeCustom:
		if picked := filterKnownSymbols(customSymbols); len(picked) > 0 {
			return picked, UniverseAutomation
		}
		// Custom chosen but nothing in it survived validation (shouldn't
		// happen -- automation.go's Create validates every symbol before
		// storing -- but trading nothing is a worse failure than trading
		// the full index, so fall back rather than return an empty pool).
		return marketdata.NSESymbols, UniverseDefault
	case UniverseModeAll:
		return marketdata.NSESymbols, UniverseDefault
	}

	// UniverseModeWatchlist, "", or any unrecognized legacy value -- every
	// Automation row written before UniverseMode existed reads as "" here
	// (Go zero value on an old row the DB default hadn't applied to yet)
	// and gets the exact pre-2026-08 behavior.
	var tickers []string
	if err := database.DB.Model(&models.WatchlistItem{}).
		Where("user_id = ?", userID).
		Order("created_at asc").
		Pluck("symbol", &tickers).Error; err != nil {
		zap.L().Warn("engine: failed to read watchlist for universe selection, falling back to the full index",
			zap.String("user_id", userID.String()), zap.Error(err))
		return marketdata.NSESymbols, UniverseDefault
	}
	if len(tickers) == 0 {
		return marketdata.NSESymbols, UniverseDefault
	}
	if picked := filterKnownSymbols(tickers); len(picked) > 0 {
		return picked, UniverseWatchlist
	}
	return marketdata.NSESymbols, UniverseDefault
}

// universeScopedEngineKeys lists every Strategy.EngineKey whose StrategyFunc
// actually ranges over ctx.Universe (see ResolveUniverse) -- confirmed by
// reading each registered function, not inferred. Everything else trades a
// fixed sleeve of asset-class keys (PermanentPortfolio, DualMomentumGEM,
// TrendFollowing200SMA, the gold/silver vol-target pair,
// VolatilityTargetedAllocation), reads a reference series as a signal
// without holding it (OvernightDrift, GlobalCueGap), or delegates to its own
// components (BlendedStrategy) -- a per-automation Symbols override would be
// silently ignored by any of those. This is deliberately an allowlist, not a
// denylist: a new strategy added later and left off this map defaults to
// SymbolScoped=false (picker hidden, falls back to the watchlist rule
// exactly as before) rather than defaulting to true and offering a picker
// whose selection quietly does nothing -- the wrong-true failure is
// materially worse than the wrong-false one, so unlisted stays false. Keep
// this in sync by hand: add a key here only after checking its
// StrategyFunc reads ctx.Universe.
var universeScopedEngineKeys = map[string]bool{
	"momentum_12_1":              true,
	"rsi2_mean_reversion":        true,
	"donchian_breakout":          true,
	"magic_formula":              true,
	"piotroski_fscore":           true,
	"sector_rotation":            true,
	"thematic_momentum":          true,
	"low_volatility":             true,
	"preopen_gap_fade":           true,
	"golden_cross_50_200":        true,
	"macd_crossover":             true,
	"bollinger_mean_reversion":   true,
	"fifty_two_week_high":        true,
	"triple_ma_alignment":        true,
	"short_term_reversal":        true,
	"atr_channel_breakout":       true,
	"consecutive_up_streak":      true,
	"volume_confirmed_breakout":  true,
	"bollinger_keltner_squeeze":  true,
	"adx_trend_gate":             true,
	"turtle_soup_reversal":       true,
	"ma_stack_range_breakout":    true,
	"ma_stack_direct_entry":      true,
	"ma_stack_reversal_longonly": true,
	"custom_rule_v1":             true,
}

// SymbolScoped reports whether a strategy with this EngineKey would honor a
// per-automation Symbols override -- see universeScopedEngineKeys.
func SymbolScoped(engineKey string) bool {
	return universeScopedEngineKeys[engineKey]
}

// ResolveFuturesUniverse is ResolveUniverse for an InstrumentType == "futures"
// automation: the same all/watchlist/custom rules, but filtered against the
// continuous single-stock-futures catalog (marketdata.FUTSymbolMap) and
// defaulting to marketdata.FUTSymbols instead of NSESymbols. A watchlist entry
// is matched by its equity ticker OR its "-FUT" ticker, so a user whose
// watchlist holds "RELIANCE" gets RELIANCE-FUT in a futures automation.
func ResolveFuturesUniverse(userID uuid.UUID, mode string, customSymbols []string) (symbols []marketdata.Symbol, source string) {
	switch mode {
	case UniverseModeCustom:
		if picked := filterKnownFuturesSymbols(customSymbols); len(picked) > 0 {
			return picked, UniverseAutomation
		}
		return marketdata.FUTSymbols, UniverseDefault
	case UniverseModeAll:
		return marketdata.FUTSymbols, UniverseDefault
	}

	var tickers []string
	if err := database.DB.Model(&models.WatchlistItem{}).
		Where("user_id = ?", userID).
		Order("created_at asc").
		Pluck("symbol", &tickers).Error; err != nil {
		zap.L().Warn("engine: failed to read watchlist for futures universe selection, falling back to the full futures catalog",
			zap.String("user_id", userID.String()), zap.Error(err))
		return marketdata.FUTSymbols, UniverseDefault
	}
	if len(tickers) == 0 {
		return marketdata.FUTSymbols, UniverseDefault
	}
	if picked := filterKnownFuturesSymbols(tickers); len(picked) > 0 {
		return picked, UniverseWatchlist
	}
	return marketdata.FUTSymbols, UniverseDefault
}

// filterKnownFuturesSymbols is filterKnownSymbols against the futures catalog.
// Each input ticker is accepted as either the "-FUT" ticker itself or the bare
// equity ticker of a catalogued future.
func filterKnownFuturesSymbols(tickers []string) []marketdata.Symbol {
	picked := make([]marketdata.Symbol, 0, len(tickers))
	seen := make(map[string]bool, len(tickers))
	for _, t := range tickers {
		sym, ok := marketdata.FUTSymbolMap[t]
		if !ok {
			if ft, has := marketdata.FuturesTickerFor(t); has {
				sym, ok = marketdata.FUTSymbolMap[ft]
			}
		}
		if !ok || seen[sym.Ticker] {
			continue
		}
		seen[sym.Ticker] = true
		picked = append(picked, sym)
	}
	return picked
}

// filterKnownSymbols dedupes a raw ticker list and drops anything not in
// the tracked universe (no bars behind it, so every strategy would skip it
// anyway -- dropping here makes that explicit instead of silently thin).
// Shared by the override and watchlist paths above so "on the list but not
// tracked" behaves identically for both.
func filterKnownSymbols(tickers []string) []marketdata.Symbol {
	picked := make([]marketdata.Symbol, 0, len(tickers))
	seen := make(map[string]bool, len(tickers))
	for _, t := range tickers {
		if seen[t] {
			continue
		}
		sym, ok := marketdata.SymbolMap[t]
		if !ok {
			continue
		}
		seen[t] = true
		picked = append(picked, sym)
	}
	return picked
}
