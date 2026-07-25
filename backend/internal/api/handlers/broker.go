package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"ruleforge/internal/broker"
	"ruleforge/internal/config"
	"ruleforge/internal/crypto"
	"ruleforge/internal/database"
	"ruleforge/internal/models"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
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

func (h *BrokerHandler) Connect(c *gin.Context) {
	userID, _ := c.Get("user_id")

	var req ConnectBrokerRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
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

	// Every other broker code still gets the pre-existing instant
	// "connected" UX (see stub.go -- their adapter is a placeholder, so
	// there's nothing real to log into yet). Motilal Oswal is the one
	// broker with a real adapter: this actually logs into MO here, so bad
	// credentials surface immediately instead of a connection that silently
	// can't fetch anything later. This is Model B (opt-in, password on
	// file) -- the default hosted-login path (Model A) never reaches this
	// handler at all, see HostedLoginURL/CompleteHostedLogin below.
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
			conn.Status = "error"
			conn.LastError = err.Error()
		} else {
			encCred, err := buildEncryptedCredential(conn.ID, req, session)
			if err != nil {
				conn.Status = "error"
				conn.LastError = err.Error()
			} else {
				cred = encCred
			}
		}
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
		database.DB.Create(&models.Notification{
			ID:     uuid.New(),
			UserID: conn.UserID,
			Kind:   "broker_connected",
			Title:  displayName + " connected",
			Body:   "You can now deploy live-sim automations to this broker.",
			Meta:   "{}", // see models.Order.RiskEval / manual_trade.go for why this can't be omitted
		})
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

	var req HostedLoginCallbackRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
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
		conn.Status = "error"
		conn.LastError = err.Error()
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
	return err
}

// resolveSession returns a valid broker.Session for this connection,
// re-authenticating with the stored (decrypted) credentials if the cached
// one has expired or never existed. Shared by every handler that needs to
// call a broker.Broker method past Login (see motilal.go, manual_trade.go).
func resolveSession(c *gin.Context, conn models.BrokerConnection) (broker.Session, error) {
	var cred models.BrokerCredential
	if err := database.DB.Where("broker_connection_id = ?", conn.ID).First(&cred).Error; err != nil {
		return broker.Session{}, errors.New("this connection never completed login")
	}

	if cred.SessionToken != "" && cred.SessionExpiresAt != nil && time.Now().Before(*cred.SessionExpiresAt) {
		var extra map[string]string
		_ = json.Unmarshal([]byte(cred.SessionExtra), &extra)
		return broker.Session{
			Token:          cred.SessionToken,
			ExpiresAt:      *cred.SessionExpiresAt,
			ExternalUserID: cred.ExternalUserID,
			Extra:          extra,
		}, nil
	}

	b, ok := broker.Get(conn.Broker)
	if !ok {
		return broker.Session{}, errors.New("no adapter registered for this broker")
	}

	// Hosted-login (Model A) connections never had a password to store, so
	// there's nothing to silently re-authenticate with -- unlike Model B,
	// this is an expected, user-visible daily event, not an error state to
	// paper over.
	if cred.AuthMode == "hosted" {
		return broker.Session{}, fmt.Errorf(
			"your %s session expired -- reconnect from the Brokers page", brokerDisplayNames[conn.Broker])
	}

	key := config.AppConfig.CredentialEncryptionKey
	password, err := crypto.Decrypt(key, cred.PasswordEncrypted)
	if err != nil {
		return broker.Session{}, humanizeCryptoErr(err)
	}
	dob, err := crypto.Decrypt(key, cred.DOBEncrypted)
	if err != nil {
		return broker.Session{}, humanizeCryptoErr(err)
	}
	totpSecret := ""
	if cred.TOTPSecretEncrypted != "" {
		totpSecret, err = crypto.Decrypt(key, cred.TOTPSecretEncrypted)
		if err != nil {
			return broker.Session{}, humanizeCryptoErr(err)
		}
	}

	session, err := b.Login(c.Request.Context(), broker.Credentials{
		ExternalUserID: cred.ExternalUserID,
		Password:       password,
		DOB:            dob,
		TOTPSecret:     totpSecret,
	})
	if err != nil {
		return broker.Session{}, err
	}

	extraJSON, _ := json.Marshal(session.Extra)
	database.DB.Model(&cred).Updates(map[string]any{
		"session_token":      session.Token,
		"session_extra":      string(extraJSON),
		"session_expires_at": session.ExpiresAt,
	})

	return session, nil
}

func (h *BrokerHandler) Delete(c *gin.Context) {
	userID, _ := c.Get("user_id")
	id := c.Param("id")

	if err := database.DB.Where("id = ? AND user_id = ?", id, userID).Delete(&models.BrokerConnection{}).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to delete broker connection"})
		return
	}
	database.DB.Where("broker_connection_id = ?", id).Delete(&models.BrokerCredential{})

	c.JSON(http.StatusOK, gin.H{"success": true})
}

// ToggleAutoTradingRequest is the body for PATCH /api/brokers/:id/auto-trading.
type ToggleAutoTradingRequest struct {
	Enabled bool `json:"enabled"`
}

// ToggleAutoTrading flips whether the (currently nonexistent) autonomous
// live-trading path is allowed to use this connection. Nothing reads this
// flag yet -- internal/engine never routes real orders -- this is the
// user-facing switch for that, requested ahead of automated trading being
// built, defaulting off.
func (h *BrokerHandler) ToggleAutoTrading(c *gin.Context) {
	userID, _ := c.Get("user_id")
	id := c.Param("id")

	var req ToggleAutoTradingRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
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
	resp := accountResponse{TradingConfigured: true, Positions: []broker.Position{}, Holdings: []broker.Holding{}}

	if positions, err := b.Positions(ctx, session); err == nil {
		resp.Positions = positions
	}
	if holdings, err := b.Holdings(ctx, session); err == nil {
		resp.Holdings = holdings
	}
	if balance, err := b.Balance(ctx, session); err == nil {
		resp.Balance = &balance
	}

	c.JSON(http.StatusOK, resp)
}
