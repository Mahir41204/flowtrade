package engine

import (
	"flowtrade/internal/database"
	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

// UniverseSource names where an automation's candidate pool came from, so a
// journal row or a log line can say which of the two rules below applied
// rather than leaving the user to guess why a strategy considered a
// particular set of stocks.
const (
	// UniverseWatchlist means the user has explicitly added stocks and the
	// strategy was confined to those.
	UniverseWatchlist = "watchlist"
	// UniverseDefault means the user has added nothing yet, so the strategy
	// ranked over the full tracked NSE universe (NIFTY 50 + the Gold ETF).
	UniverseDefault = "nifty50"
)

// ResolveUniverse returns the candidate pool one automation is allowed to
// consider, and which rule produced it.
//
// This is the "pool" half of stock selection; the strategy's own ranking is
// the "pick" half, and the two are deliberately separate. Before this
// existed every strategy ranked over all 50 NIFTY constituents regardless of
// what the user had actually shown interest in, so deploying anything
// immediately spread orders across the whole index -- which reads as the
// engine trading at random even though each individual pick was ranked, and
// guarantees most candidates get rejected for want of capital once the
// account is spread that thin.
//
// The rule: if the user has added stocks to their watchlist, that IS the
// universe -- an explicit statement of "these are the names I want traded."
// An empty watchlist falls back to the full index, because a user who has
// added nothing has expressed no preference, and abstaining entirely would
// be a worse answer than ranking over the default list.
//
// Note what this does NOT do: it never widens the pool beyond the tracked
// NSE list (a watchlist entry with no market data behind it is dropped, not
// traded on faith), and it has no say in which pool members actually get
// bought -- that stays with the strategy's own criteria (momentum rank,
// F-Score, relative strength, ...) and then the Risk Engine.
func ResolveUniverse(userID uuid.UUID) (symbols []marketdata.Symbol, source string) {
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

	picked := make([]marketdata.Symbol, 0, len(tickers))
	seen := make(map[string]bool, len(tickers))
	for _, t := range tickers {
		if seen[t] {
			continue
		}
		sym, ok := marketdata.SymbolMap[t]
		if !ok {
			// On the watchlist but not in the tracked universe -- there are no
			// bars for it, so every strategy would skip it anyway. Dropping it
			// here makes that explicit instead of silently thin.
			continue
		}
		seen[t] = true
		picked = append(picked, sym)
	}
	if len(picked) == 0 {
		return marketdata.NSESymbols, UniverseDefault
	}
	return picked, UniverseWatchlist
}
