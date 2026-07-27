package models

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type User struct {
	ID           uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	Email        string    `gorm:"type:text;uniqueIndex;not null" json:"email"`
	PasswordHash string    `gorm:"type:text;not null" json:"-"`
	CreatedAt    time.Time `gorm:"default:now();not null" json:"created_at"`
	UpdatedAt    time.Time `gorm:"default:now();not null" json:"updated_at"`
}

// Profile.KYCStatus moves through pending -> submitted -> verified|rejected.
// A rejected user can resubmit (back to submitted); verified is terminal --
// see api/handlers/kyc.go for the state machine.
type Profile struct {
	ID        uuid.UUID `gorm:"type:uuid;primaryKey" json:"id"`
	FullName  string    `gorm:"type:text" json:"full_name"`
	Email     string    `gorm:"type:text" json:"email"`
	KYCStatus string    `gorm:"type:text;default:'pending';not null" json:"kyc_status"`
	// PAN/DOB are only ever populated once the user submits KYC -- both
	// empty is indistinguishable from "never submitted" (KYCStatus still
	// 'pending' covers that case).
	PAN            string     `gorm:"type:text" json:"pan"`
	DOB            string     `gorm:"type:text" json:"dob"` // dd/mm/yyyy, same convention as broker.Credentials.DOB
	KYCSubmittedAt *time.Time `gorm:"type:timestamptz" json:"kyc_submitted_at"`
	KYCReviewedAt  *time.Time `gorm:"type:timestamptz" json:"kyc_reviewed_at"`
	// KYCReviewerNotes carries the admin's reason on rejection, or an
	// optional note on approval -- shown back to the user either way.
	KYCReviewerNotes string    `gorm:"type:text" json:"kyc_reviewer_notes"`
	RiskProfile      string    `gorm:"type:text;default:'moderate';not null" json:"risk_profile"`
	CreatedAt        time.Time `gorm:"default:now();not null" json:"created_at"`
}

type UserRole struct {
	ID     uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_user_role" json:"user_id"`
	Role   string    `gorm:"type:text;not null;uniqueIndex:idx_user_role" json:"role"`
}

type Strategy struct {
	ID              uuid.UUID  `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	Name            string     `gorm:"type:text;not null" json:"name"`
	EngineKey       string     `gorm:"type:text;not null;default:''" json:"engine_key"`
	Category        string     `gorm:"type:text;not null" json:"category"`
	Description     string     `gorm:"type:text;not null" json:"description"`
	LongDescription string     `gorm:"type:text" json:"long_description"`
	Config          string     `gorm:"type:jsonb;default:'{}';not null" json:"config"`
	Stats           string     `gorm:"type:jsonb;default:'{}';not null" json:"stats"`
	RiskLevel       string     `gorm:"type:text;default:'medium';not null" json:"risk_level"`
	HoldingPeriod   string     `gorm:"type:text;default:'swing';not null" json:"holding_period"`
	MinCapital      float64    `gorm:"type:numeric;default:50000;not null" json:"min_capital"`
	IsPublic        bool       `gorm:"default:true;not null" json:"is_public"`
	AuthorID        *uuid.UUID `gorm:"type:uuid" json:"author_id"`
	// SEBIRegistrationStatus is a record-keeping field, not an enforcement
	// gate: unregistered|pending|registered. No code path checks this today
	// because no automation places a real broker order yet (see
	// internal/engine -- "live_sim" automations only simulate fills), and
	// SEBI's algo-registration requirement is specifically about automated
	// order flow reaching an exchange, not manual/paper trading. It exists
	// so the operator has one visible, admin-editable place to track actual
	// registration progress for each strategy ahead of that gap closing --
	// see api/handlers/admin.go's UpdateSEBIStatus.
	SEBIRegistrationStatus string    `gorm:"type:text;default:'unregistered';not null" json:"sebi_registration_status"`
	CreatedAt              time.Time `gorm:"default:now();not null" json:"created_at"`
}

type UserStrategy struct {
	ID         uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID     uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_user_strategy" json:"user_id"`
	StrategyID uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_user_strategy" json:"strategy_id"`
	IsFavorite bool      `gorm:"default:true;not null" json:"is_favorite"`
}

type BrokerConnection struct {
	ID           uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID       uuid.UUID `gorm:"type:uuid;not null" json:"user_id"`
	Broker       string    `gorm:"type:text;not null" json:"broker"`
	AccountLabel string    `gorm:"type:text" json:"account_label"`
	Status       string    `gorm:"type:text;default:'connected';not null" json:"status"`
	Permissions  string    `gorm:"type:jsonb;default:'[\"read\",\"trade\"]';not null" json:"permissions"`
	// LastError holds the reason the last Connect() attempt failed (empty
	// when Status is healthy) -- so a real broker's login failure is
	// explainable rather than a bare "error" status (see CLAUDE.md's
	// explainability rule).
	LastError string `gorm:"type:text" json:"last_error"`
	// AutoTradingEnabled gates whether the autonomous engine is allowed to
	// route real orders through this connection. Defaults off and is not
	// read anywhere in internal/engine yet -- automated live trading is
	// deliberately not wired up until it's explicitly asked for; this is
	// groundwork plus a user-visible toggle for that future switch.
	AutoTradingEnabled bool `gorm:"default:false;not null" json:"auto_trading_enabled"`
	// AuthMode mirrors BrokerCredential.AuthMode below, denormalized onto
	// this (fully serialized) model so the frontend can tell "hosted" (MO's
	// own login page; daily 6 AM token expiry needs a manual reconnect)
	// apart from "direct" (password on file; re-auths silently) without a
	// second request. Empty for the stub brokers, which have no credential
	// row at all.
	AuthMode    string    `gorm:"type:text" json:"auth_mode"`
	ConnectedAt time.Time `gorm:"default:now();not null" json:"connected_at"`
	LastPingAt  time.Time `gorm:"default:now();not null" json:"last_ping_at"`
}

// BrokerCredential holds a real broker's per-user login material -- kept in
// its own table (not on BrokerConnection) so it can eventually get tighter
// access control, matching db-design.md's original broker_credentials
// design ("no role has broad SELECT"). Every `json:"-"` field must never
// serialize into an API response -- handlers should never return this
// struct directly.
type BrokerCredential struct {
	ID                 uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"-"`
	BrokerConnectionID uuid.UUID `gorm:"type:uuid;not null;uniqueIndex" json:"-"`
	// AuthMode records which Connect flow produced this row: "hosted"
	// (Model A -- the broker's own login page; default, this app never sees
	// the password, so the fields below stay empty) or "direct" (Model B --
	// opt-in, this app holds the password/DOB/TOTP secret so it can
	// re-authenticate silently through the broker's daily token expiry). See
	// broker.HostedLoginBroker and api/handlers/broker.go's resolveSession,
	// which branches on this to decide whether a lapsed session can be
	// silently refreshed or needs the user to reconnect.
	AuthMode string `gorm:"type:text;default:'hosted';not null" json:"-"`
	// ExternalUserID is the broker's own account/client identifier (e.g.
	// Motilal Oswal's userid) -- not secret, just an identifier.
	ExternalUserID string `gorm:"type:text;not null" json:"-"`
	// Only populated when AuthMode is "direct". Encrypted via internal/crypto
	// (AES-256-GCM, CREDENTIAL_ENCRYPTION_KEY). DOB is the broker's "2FA"
	// value (date of birth); TOTPSecret is the base32 authenticator-app
	// secret used to generate login codes for automatic daily re-auth (see
	// internal/broker/motilaloswal).
	PasswordEncrypted   string `gorm:"type:text" json:"-"`
	DOBEncrypted        string `gorm:"type:text" json:"-"`
	TOTPSecretEncrypted string `gorm:"type:text" json:"-"`
	// Cached session -- short-lived (Motilal Oswal's expires daily at 6 AM
	// exchange time) and re-derived from the encrypted credentials above
	// whenever it lapses, so it's stored in plaintext: it grants no more
	// access than those credentials already would, and rotates on its own.
	SessionToken string `gorm:"type:text" json:"-"`
	// SessionExtra is a JSON-encoded map[string]string for broker-specific
	// secondary session state (e.g. Motilal Oswal's separately-issued
	// accesstoken) -- see broker.Session.Extra.
	SessionExtra     string     `gorm:"type:jsonb;default:'{}'" json:"-"`
	SessionExpiresAt *time.Time `json:"-"`
	CreatedAt        time.Time  `gorm:"default:now();not null" json:"-"`
	UpdatedAt        time.Time  `gorm:"default:now();not null" json:"-"`
}

type Portfolio struct {
	ID          uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID      uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_user_mode" json:"user_id"`
	Mode        string    `gorm:"type:text;not null;uniqueIndex:idx_user_mode" json:"mode"`
	Cash        float64   `gorm:"type:numeric;default:0;not null" json:"cash"`
	EquityValue float64   `gorm:"type:numeric;default:0;not null" json:"equity_value"`
	UpdatedAt   time.Time `gorm:"default:now();not null" json:"updated_at"`
}

type Position struct {
	ID          uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	PortfolioID uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_portfolio_symbol" json:"portfolio_id"`
	UserID      uuid.UUID `gorm:"type:uuid;not null" json:"user_id"`
	Symbol      string    `gorm:"type:text;not null;uniqueIndex:idx_portfolio_symbol" json:"symbol"`
	Qty         float64   `gorm:"type:numeric;default:0;not null" json:"qty"`
	AvgCost     float64   `gorm:"type:numeric;default:0;not null" json:"avg_cost"`
	UpdatedAt   time.Time `gorm:"default:now();not null" json:"updated_at"`
}

type Automation struct {
	ID                 uuid.UUID  `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID             uuid.UUID  `gorm:"type:uuid;not null" json:"user_id"`
	StrategyID         uuid.UUID  `gorm:"type:uuid;not null" json:"strategy_id"`
	BrokerConnectionID *uuid.UUID `gorm:"type:uuid" json:"broker_connection_id"`
	Mode               string     `gorm:"type:text;default:'paper';not null" json:"mode"`
	Capital            float64    `gorm:"type:numeric;default:100000;not null" json:"capital"`
	Status             string     `gorm:"type:text;default:'running';not null" json:"status"`
	RiskConfig         string     `gorm:"type:jsonb;default:'{}';not null" json:"risk_config"`
	StartedAt          time.Time  `gorm:"default:now();not null" json:"started_at"`
	LastTickAt         *time.Time `json:"last_tick_at"`
	LastRebalanceAt    *time.Time `json:"last_rebalance_at"`

	// EntriesHaltedAt/EntriesHaltedReason record that the engine has stopped
	// opening NEW positions for this automation while leaving exits enabled
	// -- today only the funding gate sets them (see
	// internal/engine/funding.go), when the account can no longer fund even
	// the smallest permissible order.
	//
	// This is distinct from Status: the automation is still "running" and
	// still evaluating the market, it just isn't allowed to add risk. Stored
	// on the row rather than recomputed so the UI can explain a quiet
	// automation without re-deriving the Risk Engine's cash arithmetic, and
	// so the halt survives a restart.
	EntriesHaltedAt     *time.Time `json:"entries_halted_at"`
	EntriesHaltedReason string     `gorm:"type:text" json:"entries_halted_reason"`

	Strategy Strategy `gorm:"foreignKey:StrategyID" json:"strategies"` // Eager load
}

type Order struct {
	ID           uuid.UUID  `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID       uuid.UUID  `gorm:"type:uuid;not null" json:"user_id"`
	AutomationID *uuid.UUID `gorm:"type:uuid" json:"automation_id"`
	Mode         string     `gorm:"type:text;default:'paper';not null" json:"mode"`
	Symbol       string     `gorm:"type:text;not null" json:"symbol"`
	Side         string     `gorm:"type:text;not null" json:"side"`
	OrderType    string     `gorm:"type:text;default:'market';not null" json:"order_type"`
	Qty          float64    `gorm:"type:numeric;not null" json:"qty"`
	LimitPrice   *float64   `gorm:"type:numeric" json:"limit_price"`
	StopPrice    *float64   `gorm:"type:numeric" json:"stop_price"`
	AlgoID       string     `gorm:"type:text" json:"algo_id"`
	Status       string     `gorm:"type:text;default:'pending';not null" json:"status"`
	Reason       string     `gorm:"type:text" json:"reason"`
	// default:'{}' matters, not just documentation: without it, Go's zero
	// value ("") gets inserted as-is, and Postgres rejects an empty string
	// as invalid JSON for a jsonb column (SQLSTATE 22P02) -- gorm only
	// skips a zero-value field on Create() when the column has a declared
	// default to fall back to. Four call sites in manual_trade.go hit
	// exactly this before the default was added here.
	RiskEval string `gorm:"type:jsonb;default:'{}'" json:"risk_eval"`
	// BrokerConnectionID is set only for orders actually routed to a real
	// broker (see api/handlers/manual_trade.go) -- nil for paper/live-sim
	// orders, which never leave this app's own simulated engine.
	BrokerConnectionID *uuid.UUID `gorm:"type:uuid" json:"broker_connection_id"`
	// BrokerOrderID is the broker's own order identifier, for reconciling
	// against its order book/execution reports later.
	BrokerOrderID string `gorm:"type:text" json:"broker_order_id"`
	// IdempotencyKey makes every order-creation path safe to retry: callers
	// (engine.go, manual_trade.go) always set this before Create(), which
	// uses INSERT ... ON CONFLICT (idempotency_key) DO NOTHING -- a retried
	// tick/request with the same key is a no-op, not a duplicate order.
	// Deliberately no `not null`/`default` here: AutoMigrate would otherwise
	// need to backfill a unique value into every pre-existing row in one
	// statement. Left nullable at the DB level (Postgres allows any number
	// of NULLs in a unique index) -- old rows stay NULL, every new row gets
	// a real key from application code.
	IdempotencyKey string    `gorm:"type:text;uniqueIndex" json:"idempotency_key"`
	CreatedAt      time.Time `gorm:"default:now();not null" json:"created_at"`
}

type Trade struct {
	ID           uuid.UUID  `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID       uuid.UUID  `gorm:"type:uuid;not null;index:idx_trade_user_mode_time" json:"user_id"`
	OrderID      *uuid.UUID `gorm:"type:uuid" json:"order_id"`
	AutomationID *uuid.UUID `gorm:"type:uuid;index:idx_trade_automation_time" json:"automation_id"`
	Mode         string     `gorm:"type:text;default:'paper';not null;index:idx_trade_user_mode_time" json:"mode"`
	Symbol       string     `gorm:"type:text;not null" json:"symbol"`
	Side         string     `gorm:"type:text;not null" json:"side"`
	Qty          float64    `gorm:"type:numeric;not null" json:"qty"`
	// Price is the price actually filled at. IntendedPrice is the reference
	// price the decision was made against; the two differ by slippage, which
	// is why both are stored rather than deriving one from the other later --
	// the reference price is not recoverable after the fact.
	Price         float64 `gorm:"type:numeric;not null" json:"price"`
	IntendedPrice float64 `gorm:"type:numeric;default:0;not null" json:"intended_price"`
	// PriceSource names where Price came from ("yahoo_close", "synthetic",
	// a broker fill) so a backtest or slippage study can exclude fills that
	// were never real prices to begin with.
	PriceSource string    `gorm:"type:text" json:"price_source"`
	PnL         float64   `gorm:"type:numeric;default:0;not null" json:"pnl"`
	Explanation string    `gorm:"type:jsonb;default:'{}';not null" json:"explanation"`
	ExecutedAt  time.Time `gorm:"default:now();not null;index:idx_trade_user_mode_time;index:idx_trade_automation_time" json:"executed_at"`
}

// StrategyDecision is the trade journal: one append-only row per candidate
// signal a strategy produced, recorded whether or not it became an order.
//
// The rejected and no-op rows are the point. A journal of fills alone can
// only ever explain what was traded, never what was considered and passed
// over -- which is exactly the evidence needed to tell "this strategy has no
// edge" apart from "the risk gate blocked everything it tried". Per
// CLAUDE.md's append-only rule this is never updated or deleted; a
// correction is a new row.
type StrategyDecision struct {
	ID           uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID       uuid.UUID `gorm:"type:uuid;not null;index:idx_decision_user_time" json:"user_id"`
	AutomationID uuid.UUID `gorm:"type:uuid;not null;index:idx_decision_automation_time" json:"automation_id"`
	// EngineKey identifies the strategy implementation (models.Strategy's
	// EngineKey), stored flat so a journal query doesn't need a join to
	// group by strategy.
	EngineKey string `gorm:"type:text;not null;index" json:"engine_key"`
	Mode      string `gorm:"type:text;not null" json:"mode"`
	Symbol    string `gorm:"type:text;not null;index" json:"symbol"`
	// Outcome is one of: "filled", "rejected" (risk gate said no), "noop"
	// (approved but already at target / below minimum increment).
	Outcome string `gorm:"type:text;not null;index" json:"outcome"`
	// OrderID links to the resulting order when Outcome is "filled".
	OrderID *uuid.UUID `gorm:"type:uuid" json:"order_id"`

	TargetWeight  float64 `gorm:"type:numeric;not null" json:"target_weight"`
	TriggeredRule string  `gorm:"type:text" json:"triggered_rule"`
	Reason        string  `gorm:"type:text" json:"reason"`
	// RiskReason is the risk engine's explanation when Outcome is "rejected".
	RiskReason string `gorm:"type:text" json:"risk_reason"`

	// ReferencePrice is the price the decision was evaluated against, and
	// BarTS is the timestamp of the most recent bar that fed it -- together
	// they pin the decision to a specific point in the price series, so a
	// later replay can reconstruct exactly what the strategy could see.
	ReferencePrice float64    `gorm:"type:numeric" json:"reference_price"`
	BarTS          *time.Time `json:"bar_ts"`
	// BarCount is how much history the strategy actually had. A decision made
	// on 210 bars is not comparable to one made on 400.
	BarCount int `gorm:"not null;default:0" json:"bar_count"`

	// Features carries the strategy's own numeric inputs at decision time
	// (e.g. {"momentum12_1": 18.4, "sma200": 271.3}). Populated from
	// TargetPosition.Features -- empty for strategies that don't yet report
	// them, see internal/engine/strategies.go.
	Features string `gorm:"type:jsonb;default:'{}';not null" json:"features"`
	// RegimeTag is reserved for the market-regime classifier that gates
	// strategy eligibility; always empty until that exists. Present now so
	// journal rows written before it lands are still shaped to hold it.
	RegimeTag string `gorm:"type:text" json:"regime_tag"`

	DecidedAt time.Time `gorm:"default:now();not null;index:idx_decision_user_time;index:idx_decision_automation_time" json:"decided_at"`
}

// ReconciliationRun is an append-only audit trail of comparing this app's
// local record of a broker connection's orders against what the broker
// itself reports (see internal/reconcile) -- one row per run, never
// updated, so "did we check, and what did we find" stays answerable after
// the fact even if the discrepancies it found were later fixed.
type ReconciliationRun struct {
	ID                 uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID             uuid.UUID `gorm:"type:uuid;not null;index" json:"user_id"`
	BrokerConnectionID uuid.UUID `gorm:"type:uuid;not null;index" json:"broker_connection_id"`
	Status             string    `gorm:"type:text;not null" json:"status"` // ok|discrepancies_found|error
	OrdersChecked      int       `gorm:"not null;default:0" json:"orders_checked"`
	OrdersUpdated      int       `gorm:"not null;default:0" json:"orders_updated"`
	// Discrepancies is a jsonb array of {type, order_id, symbol, detail}
	// objects -- see internal/reconcile.discrepancy.
	Discrepancies string    `gorm:"type:jsonb;default:'[]';not null" json:"discrepancies"`
	ErrorMessage  string    `gorm:"type:text" json:"error_message"`
	RanAt         time.Time `gorm:"default:now();not null;index" json:"ran_at"`
}

// BacktestRun is one full replay of a strategy against stored real market
// history (see internal/backtest) -- append-only: a strategy's rule logic
// doesn't change between runs, but re-running periodically as more real
// history accumulates is expected, so history isn't overwritten in place.
// The aggregate numbers here are also copied onto Strategy.Stats (jsonb)
// after a successful run so the marketplace UI, which already reads
// stats.cagr/sharpe/max_dd/win_rate, picks them up with no separate query.
type BacktestRun struct {
	ID                uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	StrategyID        uuid.UUID `gorm:"type:uuid;not null;index" json:"strategy_id"`
	RequestedByUserID uuid.UUID `gorm:"type:uuid;not null" json:"requested_by_user_id"`
	Status            string    `gorm:"type:text;not null" json:"status"` // completed|failed
	BarsAvailable     int       `gorm:"not null;default:0" json:"bars_available"`
	StartDate         time.Time `json:"start_date"`
	EndDate           time.Time `json:"end_date"`
	CAGRPct           float64   `gorm:"type:numeric" json:"cagr_pct"`
	Sharpe            float64   `gorm:"type:numeric" json:"sharpe"`
	MaxDrawdownPct    float64   `gorm:"type:numeric" json:"max_drawdown_pct"`
	WinRatePct        float64   `gorm:"type:numeric" json:"win_rate_pct"`
	TotalTrades       int       `gorm:"not null;default:0" json:"total_trades"`
	AvgHoldDays       float64   `gorm:"type:numeric" json:"avg_hold_days"`
	// Assumptions is a jsonb array of plain-English strings describing what
	// this run does and doesn't model (see backtest.Result.Assumptions) --
	// carried onto the row so a result viewed later still shows its own
	// caveats, not just whatever the current code comment says.
	Assumptions  string    `gorm:"type:jsonb;default:'[]';not null" json:"assumptions"`
	ErrorMessage string    `gorm:"type:text" json:"error_message"`
	CreatedAt    time.Time `gorm:"default:now();not null;index" json:"created_at"`
}

// BacktestWindowResult is one walk-forward slice of a BacktestRun -- same
// shape as the run's own aggregate fields, scoped to [WindowStart,
// WindowEnd) instead of the full period. See backtest.PeriodResult.
type BacktestWindowResult struct {
	ID             uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	BacktestRunID  uuid.UUID `gorm:"type:uuid;not null;index" json:"backtest_run_id"`
	WindowIndex    int       `gorm:"not null" json:"window_index"`
	WindowStart    time.Time `json:"window_start"`
	WindowEnd      time.Time `json:"window_end"`
	CAGRPct        float64   `gorm:"type:numeric" json:"cagr_pct"`
	Sharpe         float64   `gorm:"type:numeric" json:"sharpe"`
	MaxDrawdownPct float64   `gorm:"type:numeric" json:"max_drawdown_pct"`
	WinRatePct     float64   `gorm:"type:numeric" json:"win_rate_pct"`
	TotalTrades    int       `gorm:"not null;default:0" json:"total_trades"`
	AvgHoldDays    float64   `gorm:"type:numeric" json:"avg_hold_days"`
}

type Notification struct {
	ID     uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID uuid.UUID `gorm:"type:uuid;not null" json:"user_id"`
	Kind   string    `gorm:"type:text;not null" json:"kind"`
	Title  string    `gorm:"type:text;not null" json:"title"`
	Body   string    `gorm:"type:text" json:"body"`
	// default:'{}' for the same reason as models.Order.RiskEval above --
	// five of six Notification-creating call sites across the backend hit
	// this before the default was added (only engine.go's, which always
	// marshals real JSON, happened to avoid it).
	Meta      string     `gorm:"type:jsonb;default:'{}'" json:"meta"`
	ReadAt    *time.Time `json:"read_at"`
	CreatedAt time.Time  `gorm:"default:now();not null" json:"created_at"`
}

// UserAlertPreference is one row per user (see internal/alerts), created
// lazily on first read/write rather than at signup -- most users never
// touch this, so there's no reason every registration should insert one.
// Applies to every Notification.Kind uniformly; no per-kind granularity
// (e.g. "email me on rejections but not fills") yet.
type UserAlertPreference struct {
	ID           uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID       uuid.UUID `gorm:"type:uuid;not null;uniqueIndex" json:"user_id"`
	EmailEnabled bool      `gorm:"default:false;not null" json:"email_enabled"`
	// EmailAddress overrides the account's login email when set -- blank
	// means "use User.Email".
	EmailAddress   string    `gorm:"type:text" json:"email_address"`
	WebhookEnabled bool      `gorm:"default:false;not null" json:"webhook_enabled"`
	WebhookURL     string    `gorm:"type:text" json:"webhook_url"`
	UpdatedAt      time.Time `gorm:"default:now();not null" json:"updated_at"`
}

// ReportPreference is per-user scheduling for the trade report feature (see
// internal/report). Cadences are independent toggles, not a single choice --
// the product default is weekly + monthly both on, daily off, and a user can
// freely enable/disable any combination of the three. Last*ReportAt guards
// against sending the same period's report twice if the scheduler ticks more
// than once within it (see report.Scheduler).
type ReportPreference struct {
	UserID              uuid.UUID  `gorm:"type:uuid;primaryKey" json:"user_id"`
	DailyEnabled        bool       `gorm:"default:false;not null" json:"daily_enabled"`
	WeeklyEnabled       bool       `gorm:"default:true;not null" json:"weekly_enabled"`
	MonthlyEnabled      bool       `gorm:"default:true;not null" json:"monthly_enabled"`
	LastDailyReportAt   *time.Time `json:"last_daily_report_at"`
	LastWeeklyReportAt  *time.Time `json:"last_weekly_report_at"`
	LastMonthlyReportAt *time.Time `json:"last_monthly_report_at"`
	UpdatedAt           time.Time  `gorm:"default:now();not null" json:"updated_at"`
}

// ReportFile holds a generated report's bytes so the notification announcing
// it can link to a download rather than inlining a large attachment into
// every delivery channel. Postgres bytea rather than a filesystem path or
// object-storage bucket -- consistent with how the rest of this app persists
// everything, and reports (one user's trades over a day/week/month) are
// small enough that this carries no real cost. Not linked to a
// notification_id: DownloadReport (api/handlers/report.go) authorizes by
// UserID match instead, so a report can be fetched even if its announcing
// notification was deleted.
type ReportFile struct {
	ID          uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID      uuid.UUID `gorm:"type:uuid;not null;index" json:"user_id"`
	Filename    string    `gorm:"type:text;not null" json:"filename"`
	ContentType string    `gorm:"type:text;not null" json:"content_type"`
	Data        []byte    `gorm:"type:bytea;not null" json:"-"`
	CreatedAt   time.Time `gorm:"default:now();not null" json:"created_at"`
}

type RiskEvent struct {
	ID            uuid.UUID  `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID        uuid.UUID  `gorm:"type:uuid;not null;index:idx_riskevent_user_created" json:"user_id"`
	AutomationID  *uuid.UUID `gorm:"type:uuid;index" json:"automation_id"`
	Kind          string     `gorm:"type:text;not null" json:"kind"`
	Severity      string     `gorm:"type:text;default:'info';not null" json:"severity"`
	Symbol        string     `gorm:"type:text" json:"symbol"`
	RuleTriggered string     `gorm:"type:text" json:"rule_triggered"`
	Threshold     *float64   `gorm:"type:numeric" json:"threshold"`
	Decision      string     `gorm:"type:text" json:"decision"`
	Reason        string     `gorm:"type:text" json:"reason"`
	Payload       string     `gorm:"type:jsonb" json:"payload"`
	CreatedAt     time.Time  `gorm:"default:now();not null;index:idx_riskevent_user_created" json:"created_at"`
}

type RiskSetting struct {
	UserID                        uuid.UUID `gorm:"type:uuid;primaryKey" json:"user_id"`
	RiskProfile                   string    `gorm:"type:text;default:'balanced';not null" json:"risk_profile"`
	MaxDailyLossPct               float64   `gorm:"type:numeric;default:3;not null" json:"max_daily_loss_pct"`
	MaxWeeklyLossPct              float64   `gorm:"type:numeric;default:6;not null" json:"max_weekly_loss_pct"`
	MaxMonthlyLossPct             float64   `gorm:"type:numeric;default:13.5;not null" json:"max_monthly_loss_pct"`
	MaxPositionPct                float64   `gorm:"type:numeric;default:15;not null" json:"max_position_pct"`
	MaxSectorPct                  float64   `gorm:"type:numeric;default:25;not null" json:"max_sector_pct"`
	CashReservePct                float64   `gorm:"type:numeric;default:10;not null" json:"cash_reserve_pct"`
	MaxOpenPositions              int       `gorm:"default:8;not null" json:"max_open_positions"`
	LeverageAllowed               bool      `gorm:"default:false;not null" json:"leverage_allowed"`
	RiskPerTradePct               float64   `gorm:"type:numeric;default:1;not null" json:"risk_per_trade_pct"`
	CorrelationThreshold          float64   `gorm:"type:numeric;default:0.7;not null" json:"correlation_threshold"`
	MaxCorrelatedPositions        int       `gorm:"default:3;not null" json:"max_correlated_positions"`
	AccountAutoSuspendDrawdownPct float64   `gorm:"type:numeric;default:13.5;not null" json:"account_auto_suspend_drawdown_pct"`
	KillSwitch                    bool      `gorm:"default:false;not null" json:"kill_switch"`
	UpdatedAt                     time.Time `gorm:"default:now();not null" json:"updated_at"`
}

type PortfolioHistory struct {
	ID     uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID uuid.UUID `gorm:"type:uuid;not null" json:"user_id"`
	Mode   string    `gorm:"type:text;not null" json:"mode"`
	Equity float64   `gorm:"type:numeric;not null" json:"equity"`
	TS     time.Time `gorm:"default:now();not null" json:"ts"`
}

// MarketBar is a persisted OHLCV bar. Charts read from this table rather
// than calling a vendor per page load, which is what makes the "freeze
// outside market hours" behaviour fall out for free: the collector (see
// internal/marketfeed) simply stops writing at the 15:30 IST close, and
// reads keep serving the last stored bars until the next session opens.
//
// Deliberately NOT append-only, unlike the financial/audit tables CLAUDE.md
// governs: a bar for the current interval is refined by later ticks within
// that same interval (high/low/close/volume all move), so the collector
// upserts on the (symbol, interval, ts) unique index. These are market
// observations, not records of anything this platform did.
type MarketBar struct {
	ID       uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	Symbol   string    `gorm:"type:text;not null;uniqueIndex:idx_bar_symbol_interval_ts" json:"symbol"`
	Interval string    `gorm:"type:text;not null;uniqueIndex:idx_bar_symbol_interval_ts" json:"interval"`
	// TS is the bar's opening timestamp, stored UTC (see CLAUDE.md's
	// timestamp convention); presentation converts to IST.
	TS     time.Time `gorm:"not null;uniqueIndex:idx_bar_symbol_interval_ts;index:idx_bar_symbol_interval_ts_desc,sort:desc" json:"ts"`
	Open   float64   `gorm:"type:numeric;not null" json:"open"`
	High   float64   `gorm:"type:numeric;not null" json:"high"`
	Low    float64   `gorm:"type:numeric;not null" json:"low"`
	Close  float64   `gorm:"type:numeric;not null" json:"close"`
	Volume int64     `gorm:"not null;default:0" json:"volume"`
	// Source names where the bar came from ("motilal_oswal", "yahoo",
	// "synthetic") so a chart can be labelled honestly and a bad vendor's
	// data can be identified and purged without touching the rest.
	Source    string    `gorm:"type:text;not null" json:"source"`
	UpdatedAt time.Time `gorm:"default:now();not null" json:"updated_at"`
}

type WatchlistItem struct {
	ID        uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID    uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_user_symbol" json:"user_id"`
	Symbol    string    `gorm:"type:text;not null;uniqueIndex:idx_user_symbol" json:"symbol"`
	Notes     string    `gorm:"type:text" json:"notes"`
	CreatedAt time.Time `gorm:"default:now();not null" json:"created_at"`
}

// Migrate will auto migrate all tables
func Migrate(db *gorm.DB) error {
	return db.AutoMigrate(
		&User{},
		&Profile{},
		&UserRole{},
		&Strategy{},
		&UserStrategy{},
		&BrokerConnection{},
		&BrokerCredential{},
		&Portfolio{},
		&Position{},
		&Automation{},
		&Order{},
		&Trade{},
		&Notification{},
		&RiskEvent{},
		&RiskSetting{},
		&PortfolioHistory{},
		&WatchlistItem{},
		&MarketBar{},
		&StrategyDecision{},
		&UserAlertPreference{},
		&ReportPreference{},
		&ReportFile{},
		&ReconciliationRun{},
		&BacktestRun{},
		&BacktestWindowResult{},
	)
}
