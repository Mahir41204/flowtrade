// Package brokersession resolves a broker.Session for a stored
// models.BrokerConnection -- reusing a still-valid cached session, or
// silently re-authenticating via the stored (encrypted) credentials for
// "direct" (Model B) connections. Extracted from api/handlers/broker.go so
// internal/reconcile can resolve a session too, without needing an
// in-flight HTTP request (api/handlers depends on *gin.Context; a
// background reconciliation job has no request to hang one off of).
package brokersession

import (
	"context"
	"encoding/json"
	"errors"
	"flowtrade/internal/broker"
	"flowtrade/internal/config"
	"flowtrade/internal/crypto"
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"fmt"
	"time"

	"go.uber.org/zap"
)

// brokerDisplayNames mirrors api/handlers/broker.go's map of the same name
// -- duplicated rather than imported (importing api/handlers from here
// would run business logic through the HTTP layer's package, backwards
// from the dependency direction the rest of this app follows). Both must be
// kept in sync if a broker is added; see api/handlers/broker.go.
var brokerDisplayNames = map[string]string{
	"zerodha":       "Zerodha",
	"groww":         "Groww",
	"upstox":        "Upstox",
	"angelone":      "Angel One",
	"dhan":          "Dhan",
	"motilal_oswal": "Motilal Oswal",
}

// humanizeCryptoErr mirrors api/handlers/broker.go's function of the same
// name/purpose (also duplicated, same reasoning as brokerDisplayNames above).
// Anything other than a missing key (a tampered/corrupted ciphertext, e.g.)
// is logged here rather than returned to the caller -- the raw Go crypto
// error string is an internal detail, not something a client response
// should carry (CLAUDE.md's error-envelope rule).
func humanizeCryptoErr(err error) error {
	if errors.Is(err, crypto.ErrKeyNotConfigured) {
		return errors.New("server isn't configured to store broker credentials yet (CREDENTIAL_ENCRYPTION_KEY missing)")
	}
	zap.L().Warn("brokersession: credential decrypt failed", zap.Error(err))
	return errors.New("stored broker credentials could not be read -- reconnect your broker")
}

// Resolve returns a usable Session for conn, silently refreshing it via
// stored credentials if the cached one has lapsed. Hosted-login (Model A)
// connections have no password on file, so a lapsed session there is
// reported as an error the user must act on (reconnect), not silently
// retried.
func Resolve(ctx context.Context, conn models.BrokerConnection) (session broker.Session, err error) {
	// Named returns + defer so every return path below -- the cache hit,
	// a fresh login, or any of the several error returns (missing
	// credential row, no adapter, hosted-login expired, a decrypt
	// failure, a broker login failure) -- reports through one place. See
	// broker.RecordSessionResolve's own doc comment for why a cache HIT
	// still counts as success: this measures whether the connection HAS a
	// usable session, not whether a network call just happened.
	defer func() { broker.RecordSessionResolve(conn.Broker, err == nil) }()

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

	if cred.AuthMode == "hosted" {
		return broker.Session{}, fmt.Errorf(
			"your %s session expired -- reconnect from the Brokers page", brokerDisplayNames[conn.Broker])
	}
	if cred.AuthMode == "sandbox" {
		return broker.Session{}, fmt.Errorf("your %s sandbox session expired -- reconnect from the Brokers page", brokerDisplayNames[conn.Broker])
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

	session, err = b.Login(ctx, broker.Credentials{
		ExternalUserID: cred.ExternalUserID,
		Password:       password,
		DOB:            dob,
		TOTPSecret:     totpSecret,
	})
	if err != nil {
		// The raw upstream error is logged, not returned: MO's own message
		// can distinguish "wrong password" from "wrong TOTP", which would
		// let a client differentially enumerate a broker credential by
		// reading error text alone.
		zap.L().Warn("brokersession: broker login failed", zap.String("broker", conn.Broker), zap.Error(err))
		return broker.Session{}, fmt.Errorf("%s login failed -- check your stored credentials or reconnect from the Brokers page", brokerDisplayNames[conn.Broker])
	}

	extraJSON, _ := json.Marshal(session.Extra)
	database.DB.Model(&cred).Updates(map[string]any{
		"session_token":      session.Token,
		"session_extra":      string(extraJSON),
		"session_expires_at": session.ExpiresAt,
	})

	return session, nil
}
