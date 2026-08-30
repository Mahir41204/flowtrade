// Package ledger owns every write to the simulated books -- Portfolio cash,
// Position quantity, and the marked-to-market valuation derived from them.
//
// It exists because two separate code paths (internal/engine's tick loop and
// api/handlers/manual_trade.go) each implemented the same buy/sell arithmetic
// by hand, and both did it unsafely:
//
//   - Neither used a transaction. Each read the Portfolio row, mutated the
//     struct in memory, and called Save(), which writes ALL columns. The
//     engine held its copy across an entire tick's order loop while a manual
//     trade could be doing the same thing concurrently, so whichever wrote
//     last silently discarded the other's cash movement. That is money
//     created or destroyed by a race, on the ledger that every risk
//     percentage is computed against.
//
//   - Their arithmetic had drifted apart. On a sell the engine did
//     EquityValue = max(0, EquityValue - qty*avgCost) while manual_trade did
//     an if/else around the same expression; neither ever revalued the book
//     at market, so "equity" was a running cost-basis total that only moved
//     when something was traded.
//
// Everything here runs inside one transaction with the portfolio row locked
// FOR UPDATE, and the portfolio's valuation is RECOMPUTED from its positions
// rather than incrementally adjusted, so it cannot accumulate drift.
package ledger

import (
	"encoding/json"
	"errors"
	"flowtrade/internal/audit"
	"flowtrade/internal/database"
	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// instrumentTypeOrDefault / lotSizeOrOne normalise the optional Fill fields so
// a pre-futures caller (which sets neither) still writes a valid "equity" row.
func instrumentTypeOrDefault(t string) string {
	if t == "" {
		return "equity"
	}
	return t
}

func lotSizeOrOne(l float64) float64 {
	if l <= 0 {
		return 1
	}
	return l
}

var (
	// ErrInsufficientCash means the buy would overdraw the account. Leverage
	// is 0x by policy (see risk.CheckExposure), so this is a hard stop rather
	// than a margin call.
	ErrInsufficientCash = errors.New("ledger: insufficient cash")
	// ErrInsufficientPosition means the sell exceeds what is held. Short
	// positions are not permitted.
	ErrInsufficientPosition = errors.New("ledger: insufficient position")
	// ErrPortfolioMissing means no portfolio row exists for this (user, mode).
	ErrPortfolioMissing = errors.New("ledger: portfolio not found")
	// ErrLiveDepositNotAllowed means a caller tried to deposit into mode
	// "live". See Deposit's own doc comment for why that's refused rather
	// than merely discouraged.
	ErrLiveDepositNotAllowed = errors.New("ledger: cannot deposit into a live portfolio -- live cash is the broker's own balance, never simulated locally")
)

// Deposit adds virtual cash to a user's paper portfolio.
//
// Registration seeds the portfolio at Cash: 0 -- deliberately, not a
// pre-loaded demo balance -- but until this existed there was no way for
// that balance to ever become anything else: no deposit endpoint existed
// anywhere in the API. A brand-new account's funding gate therefore halted
// on its very first evaluation ("Account balance is exhausted (Rs.0.00
// cash)"), and every manual paper order failed on ErrInsufficientCash, with
// no path forward short of a direct database edit. This is the missing
// other half of that deliberate choice: the user decides when and how much
// virtual capital to add, rather than the app assuming an amount for them.
//
// Deliberately excludes mode "live": a live automation's cash is read from
// the broker every tick and is never simulated or assumed locally (see
// CLAUDE.md's ledger-ownership rule and engine.LiveRuntime's own doc
// comment) -- crediting a local Portfolio row for "live" would manufacture
// exactly the number that rule says must never exist. Depositing real money
// happens at the broker, not through this endpoint.
func Deposit(userID uuid.UUID, mode string, amount float64) (models.Portfolio, error) {
	if amount <= 0 {
		return models.Portfolio{}, fmt.Errorf("ledger: deposit amount must be positive (got %v)", amount)
	}
	if mode == "live" {
		return models.Portfolio{}, ErrLiveDepositNotAllowed
	}

	var out models.Portfolio
	err := database.DB.Transaction(func(tx *gorm.DB) error {
		var portfolio models.Portfolio
		// FOR UPDATE for the same reason ApplyFill locks this row below: a
		// deposit racing an engine tick's fill (or another deposit) must not
		// let one silently overwrite the other's cash movement.
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ? AND mode = ?", userID, mode).
			First(&portfolio).Error; err != nil {
			return ErrPortfolioMissing
		}
		portfolio.Cash += amount
		portfolio.Version++
		if err := tx.Save(&portfolio).Error; err != nil {
			return err
		}
		out = portfolio
		return nil
	})
	return out, err
}

// DepositsBetween sums how much virtual cash was added to a portfolio via
// Deposit within [from, to) -- the only external cash injection this app
// has (there is no withdraw). Callers use this to keep a deposit from being
// misread as trading profit: a plain equity delta (current minus some
// earlier snapshot) rises by the deposit amount with nothing to say why, so
// both report.Generate (deposits within the report's period) and
// handlers.PortfolioHandler (deposits since account inception, for the
// dashboard's "return since inception" figure) subtract this back out.
//
// Backed by audit_logs rather than a running counter column: deposits are
// rare enough that this is cheap, and it keeps audit_logs as the one place
// that knows "when, how much" -- see audit.ActionPortfolioDeposit, written
// by Deposit's own caller (handlers.PortfolioHandler.Deposit).
func DepositsBetween(portfolioID uuid.UUID, from, to time.Time) float64 {
	var rows []models.AuditLog
	database.DB.Where("action = ? AND target_type = ? AND target_id = ? AND created_at >= ? AND created_at < ?",
		audit.ActionPortfolioDeposit, "portfolio", portfolioID.String(), from, to).Find(&rows)

	var total float64
	for _, row := range rows {
		var payload struct {
			Amount float64 `json:"amount"`
		}
		if err := json.Unmarshal([]byte(row.After), &payload); err == nil {
			total += payload.Amount
		}
	}
	return total
}

// Fill is one simulated execution to apply.
type Fill struct {
	UserID uuid.UUID
	Mode   string
	Symbol string
	Side   string // "buy" | "sell"
	// Qty is always in UNITS (for a single-stock future, lots x lot size), so
	// notional = Qty*Price is the full contract value and every downstream
	// Qty*price expression (cost basis, mark-to-market, realised P&L) is
	// already correct with no futures-specific arithmetic.
	Qty   float64
	Price float64
	// InstrumentType is "equity" (default) or "futures" -- carried onto the
	// Position row for the UI and for later attribution. LotSize is the
	// contract's board lot in units (1 for equity); used only for a defensive
	// "qty is a whole multiple" guard.
	InstrumentType string
	LotSize        float64
	// PriceOf values the REST of the book after the fill, so the portfolio's
	// EquityValue comes back marked to market rather than at cost. Callers in
	// the tick loop pass a lookup over the candles they already hold. A
	// symbol it can't price is held at its average cost -- unknown, not
	// assumed worthless.
	PriceOf func(symbol string) float64
}

// Result reports the post-fill state.
type Result struct {
	Portfolio models.Portfolio
	Position  models.Position
	// PositionClosed is true when the sell took the holding to zero and the
	// row was deleted.
	PositionClosed bool
	// RealizedPnL is non-zero only on a sell.
	RealizedPnL float64
}

// ApplyFill applies one execution atomically: locks the portfolio, adjusts
// the position, moves cash, and revalues the whole book — all or nothing.
func ApplyFill(f Fill) (Result, error) {
	var out Result
	if f.Qty <= 0 || f.Price <= 0 {
		return out, fmt.Errorf("ledger: qty and price must be positive (got qty=%v price=%v)", f.Qty, f.Price)
	}
	if f.LotSize > 1 && math.Mod(f.Qty, f.LotSize) != 0 {
		return out, fmt.Errorf("ledger: futures qty %v is not a whole multiple of lot size %v", f.Qty, f.LotSize)
	}

	err := database.DB.Transaction(func(tx *gorm.DB) error {
		var portfolio models.Portfolio
		// FOR UPDATE serializes concurrent fills against the same portfolio.
		// Every other reader of this row inside a transaction blocks until
		// this one commits, which is what makes the read-modify-write below
		// safe against the engine tick and a manual order racing.
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ? AND mode = ?", f.UserID, f.Mode).
			First(&portfolio).Error; err != nil {
			return ErrPortfolioMissing
		}

		var pos models.Position
		held := tx.Where("portfolio_id = ? AND symbol = ?", portfolio.ID, f.Symbol).First(&pos).Error == nil

		notional := f.Qty * f.Price

		switch f.Side {
		case "buy":
			if notional > portfolio.Cash {
				return fmt.Errorf("%w: order needs Rs.%.2f, balance is Rs.%.2f", ErrInsufficientCash, notional, portfolio.Cash)
			}
			if held {
				newQty := pos.Qty + f.Qty
				pos.AvgCost = (pos.Qty*pos.AvgCost + notional) / newQty
				pos.Qty = newQty
				if err := tx.Save(&pos).Error; err != nil {
					return err
				}
			} else {
				pos = models.Position{
					ID: uuid.New(), PortfolioID: portfolio.ID, UserID: f.UserID,
					Mode: f.Mode, Symbol: f.Symbol, Qty: f.Qty, AvgCost: f.Price,
					InstrumentType: instrumentTypeOrDefault(f.InstrumentType),
					LotSize:        lotSizeOrOne(f.LotSize),
					UnderlyingSymbol: marketdata.UnderlyingOf(f.Symbol),
				}
				if err := tx.Create(&pos).Error; err != nil {
					return err
				}
			}
			portfolio.Cash -= notional

		case "sell":
			if !held || pos.Qty < f.Qty-1e-9 {
				have := 0.0
				if held {
					have = pos.Qty
				}
				return fmt.Errorf("%w: selling %.4f of %s but only %.4f held", ErrInsufficientPosition, f.Qty, f.Symbol, have)
			}
			out.RealizedPnL = (f.Price - pos.AvgCost) * f.Qty
			remaining := pos.Qty - f.Qty
			if remaining <= 1e-9 {
				if err := tx.Delete(&pos).Error; err != nil {
					return err
				}
				out.PositionClosed = true
			} else {
				pos.Qty = remaining // AvgCost is unchanged by a partial sale
				if err := tx.Save(&pos).Error; err != nil {
					return err
				}
			}
			portfolio.Cash += notional

		default:
			return fmt.Errorf("ledger: unknown side %q", f.Side)
		}

		equity, basis, err := revalue(tx, portfolio.ID, f.PriceOf)
		if err != nil {
			return err
		}
		portfolio.EquityValue = equity
		portfolio.CostBasis = basis
		portfolio.Version++

		if err := tx.Save(&portfolio).Error; err != nil {
			return err
		}
		out.Portfolio = portfolio
		out.Position = pos
		return nil
	})

	return out, err
}

// Revalue marks a portfolio to market without trading: recomputes
// EquityValue and CostBasis from its current positions. Called every engine
// tick so a portfolio's value tracks the market even when nothing is being
// traded -- without it, "portfolio value" only ever changed at the moment of
// a fill.
func Revalue(portfolioID uuid.UUID, priceOf func(string) float64) error {
	return database.DB.Transaction(func(tx *gorm.DB) error {
		var portfolio models.Portfolio
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			First(&portfolio, "id = ?", portfolioID).Error; err != nil {
			return err
		}
		equity, basis, err := revalue(tx, portfolioID, priceOf)
		if err != nil {
			return err
		}
		if equity == portfolio.EquityValue && basis == portfolio.CostBasis {
			return nil // nothing moved; skip the write
		}
		return tx.Model(&models.Portfolio{}).Where("id = ?", portfolioID).
			Updates(map[string]any{
				"equity_value": equity,
				"cost_basis":   basis,
				"version":      portfolio.Version + 1,
			}).Error
	})
}

// revalue totals a portfolio's positions at market and at cost. Must be
// called inside the caller's transaction.
func revalue(tx *gorm.DB, portfolioID uuid.UUID, priceOf func(string) float64) (equity, costBasis float64, err error) {
	var positions []models.Position
	if err := tx.Where("portfolio_id = ?", portfolioID).Find(&positions).Error; err != nil {
		return 0, 0, err
	}
	for _, p := range positions {
		costBasis += p.Qty * p.AvgCost

		price := 0.0
		if priceOf != nil {
			price = priceOf(p.Symbol)
		}
		if price <= 0 {
			// No usable price: carry the position at cost. Valuing it at zero
			// would manufacture a total loss out of a data gap, which is the
			// same failure mode engine.checkDataGate exists to prevent at the
			// signal level.
			price = p.AvgCost
		}
		equity += p.Qty * price
	}
	return equity, costBasis, nil
}
