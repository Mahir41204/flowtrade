package handlers

import (
	"encoding/json"
	"errors"
	"flowtrade/internal/audit"
	"flowtrade/internal/broker"
	"flowtrade/internal/brokersession"
	"flowtrade/internal/config"
	"flowtrade/internal/crypto"
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"flowtrade/internal/notify"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

type BrokerHandler struct{}

func (h *BrokerHandler) GetAll(c *gin.Context) {
	userID, _ := c.Get("user_id")

	var brokers []models.BrokerConnection
	if err := database.DB.Where("user_id = ?", userID).Find(&brokers).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch broker connections"})
		return
	}

	c.JSON(http.StatusOK, brokers)
}

type ConnectBrokerRequest struct {
	Broker       string `json:"broker" binding:"required,oneof=zerodha groww upstox angelone dhan motilal_oswal"`
	AccountLabel string `json:"accountLabel"`

	// Motilal Oswal login (never stored in env vars -- see
	// models.BrokerCredential, encrypted at rest). ExternalUserID is MO's
	// userid/client code; DOB is MO's "2FA" value (dd/mm/yyyy); TOTPSecret
	// is the base32 authenticator-app secret used to generate login codes
	// for automatic daily re-auth (see internal/broker/motilaloswal).
	ExternalUserID string `json:"external_user_id" binding:"required_if=Broker motilal_oswal"`
	Password       string `json:"password" binding:"required_if=Broker motilal_oswal"`
	DOB            string `json:"dob" binding:"required_if=Broker motilal_oswal"`
	TOTPSecret     string `json:"totp_secret" binding:"required_if=Broker motilal_oswal"`
}

var brokerDisplayNames = map[string]string{
	"zerodha":       "Zerodha",
	"groww":         "Groww",
	"upstox":        "Upstox",
	"angelone":      "Angel One",
	"dhan":          "Dhan",
	"motilal_oswal": "Motilal Oswal",
}

// betaModeBlocked writes a friendly "beta testing, coming soon" response and
// reports true if config.AppConfig.BetaMode is on -- checked at the very top
// of every handler that would otherwise create or exchange a broker
// connection, before anything happens. This used to only block Motilal
// Oswal/Upstox (the two real integrations), on the reasoning that the four
// simulated ones (zerodha, groww, angelone, dhan) had no real API behind
// them to protect and could stay open as a testing affordance -- but a beta
// tester connecting even a simulated broker had no way to tell it wasn't
// real, and paper trading needs no broker connection at all to work. Now
// blocks all six uniformly. The "code" field lets the frontend show this as
// a dedicated popup instead of a generic error toast (see brokers.tsx).
func betaModeBlocked(c *gin.Context, brokerCode string) bool {
	if !config.AppConfig.BetaMode {
		return false
	}
	// Admins bypass the beta gate: live trading is being verified end-to-end
	// against a real broker account, which requires connecting one. Every
	// other beta user still gets the "coming soon" response below -- broker
	// connections and live trading aren't open to them yet. role is the JWT
	// claim (middleware.JWTAuth), the same source middleware.RequireRole and
	// the live-deploy gates in automation.go read, so a stale client-side
	// check can't spoof it.
	if role, _ := c.Get("role"); role == "admin" {
		return false
	}
	c.JSON(http.StatusServiceUnavailable, gin.H{
		"code": "beta_mode",
		"error": "FlowTrade is currently in beta testing. Broker connections and live " +
			"trading aren't open yet -- paper trading is fully available in the meantime.",
	})
	return true
}

func (h *BrokerHandler) Connect(c *gin.Context) {
	userID, _ := c.Get("user_id")

	var req ConnectBrokerRequest
	if !bindJSON(c, &req) {
		return
	}
	if betaModeBlocked(c, req.Broker) {
		return
	}

	conn := models.BrokerConnection{
		ID:           uuid.New(),
		UserID:       userID.(uuid.UUID),
		Broker:       req.Broker,
		AccountLabel: req.AccountLabel,
		Status:       "connected",
		Permissions:  `["read","trade"]`,
	}

	var cred *models.BrokerCredential

	// Upstox sandbox tokens are app-scoped rather than obtained through the
	// normal per-user OAuth callback. Keep this explicit path separate from
	// production OAuth and persist the session under a distinct auth mode.
	if req.Broker == "upstox" && strings.EqualFold(config.AppConfig.UpstoxEnvironment, "sandbox") {
		b, ok := broker.Get(req.Broker)
		sandboxBroker, supportsSandbox := b.(broker.SandboxSessionBroker)
		if !ok || !supportsSandbox {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Upstox sandbox is not configured"})
			return
		}
		session, err := sandboxBroker.SandboxSession()
		if err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Upstox sandbox is not configured"})
			return
		}
		conn.AuthMode = "sandbox"
		extraJSON, _ := json.Marshal(session.Extra)
		expiresAt := session.ExpiresAt
		cred = &models.BrokerCredential{
			ID: uuid.New(), BrokerConnectionID: conn.ID, AuthMode: "sandbox",
			SessionToken: session.Token, SessionExtra: string(extraJSON), SessionExpiresAt: &expiresAt,
		}
		finalizeBrokerConnect(c, conn, cred, brokerDisplayNames[req.Broker])
		return
	}

	// Every remaining STUB broker code still gets the pre-existing instant
	// "connected" UX -- see stub.go: their adapter really is a placeholder,
	// and the frontend labels this section "Simulated brokers" up front (see
	// routes/_authenticated/app/brokers.tsx's page subtitle), so this is a
	// disclosed practice/testing affordance, not a fake success. What
	// actually needs guarding is the "live" mode deploy gate accepting one
	// of these as if it could place a real order -- see automation.go's
	// Create, which checks broker.IsStub before letting "live" mode through.
	//
	// A broker with a REAL, non-stub adapter that reaches this branch is a
	// different case entirely: Upstox has one (internal/broker/upstox), but
	// connects through its own OAuth flow (HostedLoginURL/CompleteHostedLogin
	// below), never a password submitted here. Letting it fall through to
	// the generic "connected" branch below would create a row with a
	// "connected" status and no real session or credential behind it at
	// all -- and because it's non-stub, that fake connection would then pass
	// broker.IsStub's live-deploy gate as if it were genuinely authenticated.
	// Rejected here instead, before any row is created.
	if req.Broker == "motilal_oswal" {
		conn.AuthMode = "direct"

		b, ok := broker.Get(req.Broker)
		if !ok {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "motilal oswal adapter not registered"})
			return
		}

		session, err := b.Login(c.Request.Context(), broker.Credentials{
			ExternalUserID: req.ExternalUserID,
			Password:       req.Password,
			DOB:            req.DOB,
			TOTPSecret:     req.TOTPSecret,
		})
		if err != nil {
			// Logged, not stored/returned verbatim: MO's own error text can
			// distinguish "wrong password" from "wrong TOTP", which would let
			// a client differentially enumerate a broker credential.
			// conn.LastError IS persisted and re-served on every later fetch
			// of this connection (see GetAll/finalizeBrokerConnect below), so
			// it must stay a fixed, safe message.
			zap.L().Warn("broker: direct login failed", zap.String("broker", req.Broker), zap.Error(err))
			conn.Status = "error"
			conn.LastError = brokerDisplayNames[req.Broker] + " login failed -- check your credentials and try again"
		} else {
			encCred, err := buildEncryptedCredential(conn.ID, req, session)
			if err != nil {
				conn.Status = "error"
				conn.LastError = err.Error()
			} else {
				cred = encCred
			}
		}
	} else if b, ok := broker.Get(req.Broker); ok && !broker.IsStub(b) {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": brokerDisplayNames[req.Broker] + " connects through its own sign-in flow, not this form -- use the \"Connect\" button on its card in the Brokers page.",
		})
		return
	}

	finalizeBrokerConnect(c, conn, cred, brokerDisplayNames[req.Broker])
}

// finalizeBrokerConnect persists a BrokerConnection (plus its credential row
// when the login succeeded) in one transaction, fires the "connected"
// notification, and writes the response -- shared by Connect (Model B /
// simulated brokers) and CompleteHostedLogin (Model A) below, which differ
// only in how they obtain conn/cred.
func finalizeBrokerConnect(c *gin.Context, conn models.BrokerConnection, cred *models.BrokerCredential, displayName string) {
	if err := database.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&conn).Error; err != nil {
			return err
		}
		if cred != nil {
			if err := tx.Create(cred).Error; err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to connect broker"})
		return
	}

	if conn.Status == "connected" {
		notify.Create(conn.UserID, "broker_connected", displayName+" connected",
			"You can now deploy live-sim automations to this broker.", "")
		c.JSON(http.StatusCreated, conn)
		return
	}

	// Connection attempt failed (broker login error, or credential
	// encryption isn't configured) -- still record it (so it shows up in
	// "Your connections" with an honest error state and can be retried/
	// removed) but respond with the failure so the frontend doesn't
	// celebrate a broken connection.
	c.JSON(http.StatusUnprocessableEntity, gin.H{"error": conn.LastError, "connection": conn})
}

// HostedLoginURL implements the first step of Model A (see
// broker.HostedLoginBroker): it returns the URL to send the user's browser
// to for a broker's own hosted login page. No connection exists yet --
// that's created once the browser lands back on our frontend's callback
// route and posts here, see CompleteHostedLogin.
func (h *BrokerHandler) HostedLoginURL(c *gin.Context) {
	brokerCode := c.Param("broker")
	if betaModeBlocked(c, brokerCode) {
		return
	}
	if brokerCode == "upstox" && strings.EqualFold(config.AppConfig.UpstoxEnvironment, "sandbox") {
		b, ok := broker.Get(brokerCode)
		if _, supportsSandbox := b.(broker.SandboxSessionBroker); !ok || !supportsSandbox {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Upstox sandbox is not configured"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"sandbox_mode": true})
		return
	}
	hl, ok := hostedLoginAdapter(c, brokerCode)
	if !ok {
		return
	}

	loginURL, err := hl.HostedLoginURL()
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"login_url": loginURL})
}

// HostedLoginCallbackRequest carries the raw query string the broker's
// redirect appended to our frontend's callback route (window.location.search)
// -- parsed server-side rather than in the browser since each broker's
// param names differ and aren't always fully documented (see
// motilaloswal.CompleteHostedLogin).
type HostedLoginCallbackRequest struct {
	Query        string `json:"query" binding:"required"`
	AccountLabel string `json:"accountLabel"`
}

// CompleteHostedLogin finishes Model A: exchanges the callback query for a
// Session and creates a new BrokerConnection/BrokerCredential tagged
// AuthMode "hosted" -- no password ever reaches this app for this flow.
func (h *BrokerHandler) CompleteHostedLogin(c *gin.Context) {
	userID, _ := c.Get("user_id")
	brokerCode := c.Param("broker")
	// Defensive, not the primary gate: HostedLoginURL above already refuses
	// to hand out a login URL during beta, so the browser has nothing to
	// redirect back with under normal use. This only matters for a stale
	// bookmarked callback URL from before beta mode was turned on, or a
	// direct API call.
	if betaModeBlocked(c, brokerCode) {
		return
	}

	var req HostedLoginCallbackRequest
	if !bindJSON(c, &req) {
		return
	}

	hl, ok := hostedLoginAdapter(c, brokerCode)
	if !ok {
		return
	}

	query, err := url.ParseQuery(strings.TrimPrefix(req.Query, "?"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid callback query: " + err.Error()})
		return
	}

	conn := models.BrokerConnection{
		ID:           uuid.New(),
		UserID:       userID.(uuid.UUID),
		Broker:       brokerCode,
		AccountLabel: req.AccountLabel,
		Status:       "connected",
		Permissions:  `["read","trade"]`,
		AuthMode:     "hosted",
	}

	var cred *models.BrokerCredential
	session, err := hl.CompleteHostedLogin(c.Request.Context(), query)
	if err != nil {
		// Same reasoning as the direct-login path above: conn.LastError is
		// persisted and re-served later, so it must stay a fixed, safe
		// message rather than whatever MO's callback handling returned.
		zap.L().Warn("broker: hosted login callback failed", zap.String("broker", brokerCode), zap.Error(err))
		conn.Status = "error"
		conn.LastError = brokerDisplayNames[brokerCode] + " login failed -- try reconnecting"
	} else {
		extraJSON, _ := json.Marshal(session.Extra)
		expiresAt := session.ExpiresAt
		cred = &models.BrokerCredential{
			ID:                 uuid.New(),
			BrokerConnectionID: conn.ID,
			AuthMode:           "hosted",
			ExternalUserID:     session.ExternalUserID,
			SessionToken:       session.Token,
			SessionExtra:       string(extraJSON),
			SessionExpiresAt:   &expiresAt,
		}
	}

	finalizeBrokerConnect(c, conn, cred, brokerDisplayNames[brokerCode])
}

// hostedLoginAdapter looks up brokerCode's adapter and confirms it supports
// Model A, writing an error response itself on any failure (mirrors
// loadConnection in handlers/motilal.go).
func hostedLoginAdapter(c *gin.Context, brokerCode string) (broker.HostedLoginBroker, bool) {
	b, ok := broker.Get(brokerCode)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "no adapter registered for this broker"})
		return nil, false
	}
	hl, ok := b.(broker.HostedLoginBroker)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": brokerDisplayNames[brokerCode] + " doesn't support hosted login"})
		return nil, false
	}
	return hl, true
}

// buildEncryptedCredential encrypts the login secrets for storage and
// captures the freshly-issued Session so the first call after Connect
// doesn't need to log in again.
func buildEncryptedCredential(connectionID uuid.UUID, req ConnectBrokerRequest, session broker.Session) (*models.BrokerCredential, error) {
	key := config.AppConfig.CredentialEncryptionKey

	passwordEnc, err := crypto.Encrypt(key, req.Password)
	if err != nil {
		return nil, humanizeCryptoErr(err)
	}
	dobEnc, err := crypto.Encrypt(key, req.DOB)
	if err != nil {
		return nil, humanizeCryptoErr(err)
	}
	totpEnc := ""
	if req.TOTPSecret != "" {
		totpEnc, err = crypto.Encrypt(key, req.TOTPSecret)
		if err != nil {
			return nil, humanizeCryptoErr(err)
		}
	}

	extraJSON, _ := json.Marshal(session.Extra)
	expiresAt := session.ExpiresAt

	return &models.BrokerCredential{
		ID:                  uuid.New(),
		BrokerConnectionID:  connectionID,
		AuthMode:            "direct",
		ExternalUserID:      req.ExternalUserID,
		PasswordEncrypted:   passwordEnc,
		DOBEncrypted:        dobEnc,
		TOTPSecretEncrypted: totpEnc,
		SessionToken:        session.Token,
		SessionExtra:        string(extraJSON),
		SessionExpiresAt:    &expiresAt,
	}, nil
}

func humanizeCryptoErr(err error) error {
	if errors.Is(err, crypto.ErrKeyNotConfigured) {
		return errors.New("server isn't configured to store broker credentials yet (CREDENTIAL_ENCRYPTION_KEY missing)")
	}
	zap.L().Warn("broker: credential encrypt/decrypt failed", zap.Error(err))
	return errors.New("stored broker credentials could not be processed -- reconnect your broker")
}

// resolveSession returns a valid broker.Session for this connection,
// re-authenticating with the stored (decrypted) credentials if the cached
// one has expired or never existed. Shared by every handler that needs to
// call a broker.Broker method past Login (see motilal.go, manual_trade.go).
// The actual logic lives in internal/brokersession so internal/reconcile
// can resolve a session too, without an in-flight HTTP request to hang a
// context off of.
func resolveSession(c *gin.Context, conn models.BrokerConnection) (broker.Session, error) {
	return brokersession.Resolve(c.Request.Context(), conn)
}

func (h *BrokerHandler) Delete(c *gin.Context) {
	userIDVal, _ := c.Get("user_id")
	userID := userIDVal.(uuid.UUID)
	id := c.Param("id")

	connID, err := uuid.Parse(id)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid broker connection id"})
		return
	}

	var conn models.BrokerConnection
	if err := database.DB.Where("id = ? AND user_id = ?", connID, userID).First(&conn).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "broker connection not found"})
		return
	}

	// Refuse while a live automation still routes through it.
	//
	// Deleting the connection out from under a running automation used to
	// leave it in a permanent, silent failure loop: LiveRuntime logged
	// "broker connection missing" every 60 seconds forever, the automation
	// kept its "running" badge, and the user was never told their strategy had
	// stopped being able to trade. Refusing here makes the dependency
	// visible and forces an explicit decision about the automation first.
	var blocking []models.Automation
	database.DB.Preload("Strategy").
		Where("broker_connection_id = ? AND status IN ?", connID,
			[]string{models.AutomationRunning, models.AutomationSuspended, models.AutomationPaused}).
		Find(&blocking)
	if len(blocking) > 0 {
		names := make([]string, 0, len(blocking))
		for _, a := range blocking {
			names = append(names, a.Strategy.Name)
		}
		c.JSON(http.StatusConflict, gin.H{
			"error": fmt.Sprintf("%d automation(s) still trade through this connection (%s). Stop them first -- disconnecting now would leave them unable to place or close orders.",
				len(blocking), strings.Join(names, ", ")),
			"blocking_automations": blocking,
		})
		return
	}

	// Best-effort: end the session on the broker's own server too, not just
	// our copy of it. See broker.LogoutBroker's doc comment -- for a broker
	// that tracks "is this apikey+userid pair already logged in" (confirmed
	// for Motilal Oswal), skipping this can make the user's very next
	// reconnect attempt fail even though nothing here is broken. Never blocks
	// or fails the actual disconnect.
	if lb, ok := broker.Get(conn.Broker); ok {
		if logoutBroker, ok := lb.(broker.LogoutBroker); ok {
			if session, err := resolveSession(c, conn); err == nil {
				if err := logoutBroker.Logout(c.Request.Context(), session); err != nil {
					zap.L().Warn("broker: best-effort logout on disconnect failed",
						zap.String("broker", conn.Broker), zap.Error(err))
				}
			}
		}
	}

	res := database.DB.Where("id = ? AND user_id = ?", connID, userID).
		Delete(&models.BrokerConnection{})
	if res.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to delete broker connection"})
		return
	}
	if res.RowsAffected == 0 {
		// Already gone -- a concurrent duplicate delete request, most likely.
		// The row we fetched above no longer matches by the time this DELETE
		// ran, so report the same 404 a fresh lookup would give rather than a
		// false "success".
		c.JSON(http.StatusNotFound, gin.H{"error": "broker connection not found"})
		return
	}
	database.DB.Where("broker_connection_id = ?", connID).Delete(&models.BrokerCredential{})

	audit.Record(c, audit.Entry{
		Action: audit.ActionBrokerDisconnect, TargetType: "broker_connection", TargetID: connID.String(),
		Summary: "disconnected " + brokerDisplayNames[conn.Broker],
		Before:  map[string]any{"broker": conn.Broker, "auth_mode": conn.AuthMode},
	})

	c.JSON(http.StatusOK, gin.H{"success": true})
}

// ToggleAutoTradingRequest is the body for PATCH /api/brokers/:id/auto-trading.
type ToggleAutoTradingRequest struct {
	Enabled bool `json:"enabled"`
}

// ToggleAutoTrading flips whether the autonomous live-trading runtime may
// place real orders through this connection.
//
// This IS enforced: engine.LiveRuntime checks it before contemplating any
// order and halts the automation's entries when it's off (see live.go). It
// previously wasn't -- the flag was written here and read nowhere, so a user
// switching it off believed they had disarmed unattended real-money trading
// while the runtime carried on placing orders. Defaults off.
func (h *BrokerHandler) ToggleAutoTrading(c *gin.Context) {
	userID, _ := c.Get("user_id")
	id := c.Param("id")

	var req ToggleAutoTradingRequest
	if !bindJSON(c, &req) {
		return
	}

	var conn models.BrokerConnection
	if err := database.DB.Where("id = ? AND user_id = ?", id, userID).First(&conn).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "broker connection not found"})
		return
	}

	conn.AutoTradingEnabled = req.Enabled
	if err := database.DB.Save(&conn).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to update connection"})
		return
	}
	c.JSON(http.StatusOK, conn)
}

// accountResponse is the honest shape for GET /api/brokers/:id/account: it
// always reports whether the connection has completed login, rather than
// returning an empty list that could be misread as "no positions."
type accountResponse struct {
	TradingConfigured bool              `json:"trading_configured"`
	Message           string            `json:"message,omitempty"`
	Positions         []broker.Position `json:"positions"`
	Holdings          []broker.Holding  `json:"holdings"`
	Balance           *broker.Balance   `json:"balance"`
	// Errors names the sections that failed to load, so a broker call that
	// errored is reported as unknown rather than as empty. Without this the
	// handler contradicted this struct's own reason for existing: a failed
	// Positions() call returned trading_configured=true and an empty array,
	// which reads as "you hold nothing" -- the exact misreading it was
	// written to prevent.
	Errors map[string]string `json:"errors,omitempty"`
}

// GetAccount returns real positions/holdings/balance from the connected
// broker, re-authenticating via the stored encrypted credentials if the
// cached session has expired (see resolveSession).
func (h *BrokerHandler) GetAccount(c *gin.Context) {
	userID, _ := c.Get("user_id")
	id := c.Param("id")

	var conn models.BrokerConnection
	if err := database.DB.Where("id = ? AND user_id = ?", id, userID).First(&conn).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "broker connection not found"})
		return
	}

	b, ok := broker.Get(conn.Broker)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "no adapter registered for this broker"})
		return
	}

	session, err := resolveSession(c, conn)
	if err != nil {
		c.JSON(http.StatusOK, accountResponse{TradingConfigured: false, Message: err.Error()})
		return
	}

	ctx := c.Request.Context()
	resp := accountResponse{
		TradingConfigured: true,
		Positions:         []broker.Position{},
		Holdings:          []broker.Holding{},
		Errors:            map[string]string{},
	}

	if positions, err := b.Positions(ctx, session); err != nil {
		resp.Errors["positions"] = brokerErrorMessage(conn, err)
	} else {
		resp.Positions = positions
	}
	if holdings, err := b.Holdings(ctx, session); err != nil {
		resp.Errors["holdings"] = brokerErrorMessage(conn, err)
	} else {
		resp.Holdings = holdings
	}
	if balance, err := b.Balance(ctx, session); err != nil {
		resp.Errors["balance"] = brokerErrorMessage(conn, err)
	} else {
		resp.Balance = &balance
	}

	if len(resp.Errors) == 0 {
		resp.Errors = nil
	}
	c.JSON(http.StatusOK, resp)
}
