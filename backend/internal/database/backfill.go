package database

import (
	"flowtrade/internal/config"
	"flowtrade/internal/crypto"
	"flowtrade/internal/models"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

// Backfill brings rows written before a schema change into line with what
// the current code expects. Every step here is idempotent and safe to run on
// every boot -- they all filter to exactly the rows that still need work, so
// a second run does nothing.
//
// This exists because the project uses GORM's AutoMigrate rather than
// versioned migration files: AutoMigrate adds a column but has no notion of
// populating it, so a new NOT NULL-with-default column silently leaves every
// pre-existing row at that default even when the correct value is derivable.
func Backfill() {
	backfillPositionMode()
	backfillPortfolioCostBasis()
	migratePlaintextKYC()
	backfillEmailVerification()
	backfillBeginnerFriendlyStrategies()
	backfillFuturesCapableStrategies()
	backfillInstrumentTypeDefaults()
	backfillAdminScopes()
}

// futuresCapableEngineKeys is the curated set behind Strategy.SupportsFutures --
// the liquid momentum / trend strategies from the engine.SymbolScoped allowlist
// (a fixed-sleeve or fundamentals strategy has no meaning on single-stock
// futures). Kept small on purpose for the admin-only first cut; an admin PATCH
// can enable more. Verified against engine.StrategyRegistry at wiring time.
var futuresCapableEngineKeys = []string{
	"momentum_12_1",
	"donchian_breakout",
	"macd_crossover",
	"triple_ma_alignment",
	"volume_confirmed_breakout",
	"atr_channel_breakout",
}

// backfillFuturesCapableStrategies flips SupportsFutures on for the curated
// list. Idempotent, and an admin toggle-off stays off (same contract as
// backfillBeginnerFriendlyStrategies).
func backfillFuturesCapableStrategies() {
	res := DB.Model(&models.Strategy{}).
		Where("engine_key IN ? AND supports_futures = false", futuresCapableEngineKeys).
		Update("supports_futures", true)
	if res.Error != nil {
		zap.L().Error("backfill: failed to flag futures-capable strategies", zap.Error(res.Error))
		return
	}
	if res.RowsAffected > 0 {
		zap.L().Info("backfill: flagged futures-capable strategies", zap.Int64("rows", res.RowsAffected))
	}
}

// backfillInstrumentTypeDefaults is a belt-and-braces step for the new
// instrument_type / lot_size columns on orders/trades/positions/automations.
// Postgres 11+ back-populates a constant DEFAULT at ADD COLUMN time, so this is
// usually a no-op -- kept to honour the project's "AutoMigrate never populates
// a column" convention explicitly rather than relying on the PG version.
func backfillInstrumentTypeDefaults() {
	for _, tbl := range []string{"orders", "trades", "positions", "automations"} {
		DB.Exec("UPDATE " + tbl + " SET instrument_type = 'equity' WHERE instrument_type IS NULL OR instrument_type = ''")
	}
	for _, tbl := range []string{"orders", "trades", "positions"} {
		DB.Exec("UPDATE " + tbl + " SET lot_size = 1 WHERE lot_size IS NULL OR lot_size = 0")
	}
	DB.Exec("UPDATE backtest_runs SET instrument = 'equity' WHERE instrument IS NULL OR instrument = ''")
}

// beginnerFriendlyEngineKeys is the curated set behind Strategy.BeginnerFriendly
// -- picked 2026-08-01 from this deployment's own real backtest results
// (models.Strategy.Stats, populated by internal/backtest via
// handlers.BacktestHandler.Run), not marketing copy or the aspirational
// HoldingPeriod label. Criteria: a real backtested Sharpe ratio above zero,
// max drawdown well under 40%, an actual average holding period (avg_hold_days
// in Stats) under ~45 days -- genuinely short-to-medium, not the "intraday"
// label some longer-holding strategies carry without enforcing it -- simple
// single/dual/triple-indicator entry logic (no multi-factor ranking or
// fundamentals), and the standard 5,000-rupee MinCapital (nothing requiring
// an unusually large first deposit). Re-evaluate this list if Stats ever gets
// recomputed with materially different numbers -- see BeginnerFriendly's own
// doc comment for why that isn't done automatically.
var beginnerFriendlyEngineKeys = []string{
	"short_term_reversal",       // Contrarian Rotation -- avg hold ~3.6 days, Sharpe 0.25, CAGR 20.66%
	"macd_crossover",            // Momentum Shift -- avg hold ~17.8 days, Sharpe 0.31
	"donchian_breakout",         // Breakout Rider -- avg hold ~36.3 days, Sharpe 0.37
	"volume_confirmed_breakout", // Confirmed Breakout -- avg hold ~41.0 days, Sharpe 0.31, MaxDD 21.5%
	"triple_ma_alignment",       // Triple Trend Confirm -- avg hold ~40.4 days, best Sharpe of the five (0.46)
}

// backfillBeginnerFriendlyStrategies flips BeginnerFriendly on for the
// curated list above. Runs on every boot like every other step here, but
// only ever touches rows that don't already match -- a strategy an admin
// has manually toggled off stays off.
func backfillBeginnerFriendlyStrategies() {
	res := DB.Model(&models.Strategy{}).
		Where("engine_key IN ? AND beginner_friendly = false", beginnerFriendlyEngineKeys).
		Update("beginner_friendly", true)
	if res.Error != nil {
		zap.L().Error("backfill: failed to flag beginner-friendly strategies", zap.Error(res.Error))
		return
	}
	if res.RowsAffected > 0 {
		zap.L().Info("backfill: flagged beginner-friendly strategies", zap.Int64("rows", res.RowsAffected))
	}
}

// backfillEmailVerification marks every account that predates the
// EmailVerifiedAt column as already verified, at its own creation time.
// Login now hard-gates on this column (see handlers.AuthHandler.Login) --
// without this backfill, every existing account, including whichever one
// carries the admin role, would be locked out the moment this shipped, since
// they registered before there was anything to verify.
func backfillEmailVerification() {
	res := DB.Exec(`UPDATE users SET email_verified_at = created_at WHERE email_verified_at IS NULL`)
	if res.Error != nil {
		zap.L().Error("backfill: failed to mark pre-existing accounts as email-verified", zap.Error(res.Error))
		return
	}
	if res.RowsAffected > 0 {
		zap.L().Info("backfill: marked pre-existing accounts as email-verified at their creation time",
			zap.Int64("rows", res.RowsAffected))
	}
}

// backfillPositionMode populates Position.Mode from the owning Portfolio.
// Positions predate the column, so they all arrive at its 'paper' default --
// which would mis-attribute every live_sim position to the paper book, the
// exact confusion the column was added to end.
func backfillPositionMode() {
	res := DB.Exec(`
		UPDATE positions p
		SET mode = f.mode
		FROM portfolios f
		WHERE p.portfolio_id = f.id
		  AND (p.mode IS NULL OR p.mode = '' OR p.mode <> f.mode)`)
	if res.Error != nil {
		zap.L().Error("backfill: failed to set position mode from portfolio", zap.Error(res.Error))
		return
	}
	if res.RowsAffected > 0 {
		zap.L().Info("backfill: set position mode from owning portfolio", zap.Int64("rows", res.RowsAffected))
	}
}

// backfillPortfolioCostBasis seeds Portfolio.CostBasis from the positions
// actually held. Before mark-to-market existed, EquityValue WAS the cost
// basis, so the old column's value is the right starting point for the new
// one -- but deriving from positions instead is strictly better, since
// EquityValue had accumulated rounding drift from being adjusted per fill
// rather than recomputed.
//
// EquityValue itself needs no backfill: the first engine tick recomputes it
// from live prices (see engine.markToMarket).
func backfillPortfolioCostBasis() {
	res := DB.Exec(`
		UPDATE portfolios f
		SET cost_basis = COALESCE(agg.basis, 0)
		FROM (
			SELECT f2.id AS portfolio_id,
			       (SELECT COALESCE(SUM(p.qty * p.avg_cost), 0)
			          FROM positions p WHERE p.portfolio_id = f2.id) AS basis
			  FROM portfolios f2
		) agg
		WHERE f.id = agg.portfolio_id
		  AND f.cost_basis = 0
		  AND agg.basis <> 0`)
	if res.Error != nil {
		zap.L().Error("backfill: failed to seed portfolio cost basis", zap.Error(res.Error))
		return
	}
	if res.RowsAffected > 0 {
		zap.L().Info("backfill: seeded portfolio cost basis from held positions", zap.Int64("rows", res.RowsAffected))
	}
}

// migratePlaintextKYC moves any PAN/DOB still sitting in the legacy plaintext
// columns into their encrypted counterparts and blanks the originals.
//
// Skipped entirely when CREDENTIAL_ENCRYPTION_KEY isn't configured: blanking
// the plaintext without being able to write the ciphertext would destroy the
// user's submission, and leaving it readable is the lesser harm until the
// operator sets the key. That case is logged at warn level on every boot so
// it can't be missed indefinitely.
func migratePlaintextKYC() {
	key := config.AppConfig.CredentialEncryptionKey

	var stale []models.Profile
	if err := DB.Where("(pan <> '' AND pan IS NOT NULL) OR (dob <> '' AND dob IS NOT NULL)").
		Find(&stale).Error; err != nil {
		zap.L().Error("backfill: failed to scan for plaintext KYC details", zap.Error(err))
		return
	}
	if len(stale) == 0 {
		return
	}

	if key == "" {
		zap.L().Warn("backfill: profiles still hold plaintext PAN/DOB but CREDENTIAL_ENCRYPTION_KEY is not set -- "+
			"set it and restart to encrypt them at rest (they are never serialized into API responses either way)",
			zap.Int("profiles", len(stale)))
		return
	}

	migrated := 0
	for _, p := range stale {
		updates := map[string]any{}
		if p.PAN != "" {
			enc, err := crypto.Encrypt(key, p.PAN)
			if err != nil {
				zap.L().Error("backfill: failed to encrypt PAN", zap.String("profile_id", p.ID.String()), zap.Error(err))
				continue
			}
			updates["pan_encrypted"] = enc
			updates["pan"] = ""
		}
		if p.DOB != "" {
			enc, err := crypto.Encrypt(key, p.DOB)
			if err != nil {
				zap.L().Error("backfill: failed to encrypt DOB", zap.String("profile_id", p.ID.String()), zap.Error(err))
				continue
			}
			updates["dob_encrypted"] = enc
			updates["dob"] = ""
		}
		if len(updates) == 0 {
			continue
		}
		if err := DB.Model(&models.Profile{}).Where("id = ?", p.ID).Updates(updates).Error; err != nil {
			zap.L().Error("backfill: failed to store encrypted KYC details",
				zap.String("profile_id", p.ID.String()), zap.Error(err))
			continue
		}
		migrated++
	}

	zap.L().Info("backfill: encrypted previously-plaintext KYC details at rest",
		zap.Int("profiles_migrated", migrated), zap.Int("profiles_found", len(stale)))
}

// backfillAdminScopes grandfathers every pre-existing "admin" account into
// all three granular admin scopes (models.AdminScopes). Every admin endpoint
// used to require nothing but role="admin"; the moment middleware.RequireScope
// starts gating a subset of them, an admin account with no scope rows would
// be locked out of its own panel. Idempotent: only inserts a (user_id, scope)
// pair that doesn't already exist, so a scope an operator later deliberately
// revokes stays revoked across restarts rather than being re-granted here.
func backfillAdminScopes() {
	var adminIDs []uuid.UUID
	if err := DB.Model(&models.UserRole{}).Where("role = ?", "admin").
		Pluck("user_id", &adminIDs).Error; err != nil {
		zap.L().Error("backfill: failed to list admin accounts for scope grant", zap.Error(err))
		return
	}
	if len(adminIDs) == 0 {
		return
	}

	granted := 0
	for _, userID := range adminIDs {
		for _, scope := range models.AdminScopes {
			res := DB.Exec(`
				INSERT INTO user_roles (user_id, role)
				SELECT ?, ?
				WHERE NOT EXISTS (SELECT 1 FROM user_roles WHERE user_id = ? AND role = ?)`,
				userID, scope, userID, scope)
			if res.Error != nil {
				zap.L().Error("backfill: failed to grant admin scope",
					zap.String("user_id", userID.String()), zap.String("scope", scope), zap.Error(res.Error))
				continue
			}
			granted += int(res.RowsAffected)
		}
	}
	if granted > 0 {
		zap.L().Info("backfill: granted granular admin scopes to pre-existing admin accounts",
			zap.Int("rows", granted), zap.Int("admin_accounts", len(adminIDs)))
	}
}
