package motilaloswal

import (
	"context"
	"encoding/json"
	"fmt"
	"ruleforge/internal/broker"
	"time"
)

// ist avoids depending on the system tzdata database (not always present
// in minimal container images) for a fixed, well-known offset.
var ist = time.FixedZone("IST", 5*3600+30*60)

// Login implements the documented two-step auth: authdirectapi (returns an
// authtoken) then getaccesstoken (returns a second, separately-required
// accesstoken) -- both are sent as distinct headers on every later call
// (see commonHeaders). OTP-based login (omitting totp) isn't implemented;
// every login here requires creds.TOTPSecret.
func (c *Client) Login(ctx context.Context, creds broker.Credentials) (broker.Session, error) {
	if !c.Configured() {
		return broker.Session{}, broker.ErrNotConfigured
	}
	if creds.ExternalUserID == "" || creds.Password == "" || creds.DOB == "" {
		return broker.Session{}, fmt.Errorf("motilaloswal: userid, password, and DOB (2FA) are required")
	}
	if creds.TOTPSecret == "" {
		return broker.Session{}, fmt.Errorf(
			"motilaloswal: a TOTP secret is required -- OTP-based login isn't supported yet")
	}

	totp, err := generateTOTP(creds.TOTPSecret)
	if err != nil {
		return broker.Session{}, err
	}

	authBody := map[string]any{
		"userid":   creds.ExternalUserID,
		"password": hashPassword(creds.Password, c.cfg.AppKey),
		"2FA":      creds.DOB,
		"totp":     totp,
	}
	authData, err := c.do(ctx, "/rest/login/v7/authdirectapi", authBody, nil)
	if err != nil {
		return broker.Session{}, fmt.Errorf("motilaloswal: login: %w", err)
	}
	var authObj map[string]any
	if err := json.Unmarshal(authData, &authObj); err != nil {
		return broker.Session{}, fmt.Errorf("motilaloswal: decoding login response: %w", err)
	}
	authToken := extractString(authObj, "authtoken", "auth_token", "token")
	if authToken == "" {
		return broker.Session{}, fmt.Errorf("motilaloswal: login response had no authtoken")
	}

	interim := &broker.Session{Token: authToken}
	tokenBody := map[string]any{"userid": creds.ExternalUserID}
	tokenData, err := c.do(ctx, "/rest/login/v1/getaccesstoken", tokenBody, interim)
	if err != nil {
		return broker.Session{}, fmt.Errorf("motilaloswal: generating access token: %w", err)
	}
	var tokenObj map[string]any
	if err := json.Unmarshal(tokenData, &tokenObj); err != nil {
		return broker.Session{}, fmt.Errorf("motilaloswal: decoding access-token response: %w", err)
	}
	accessToken := extractString(tokenObj, "accesstoken", "access_token", "token")
	if accessToken == "" {
		return broker.Session{}, fmt.Errorf("motilaloswal: access-token response had no accesstoken")
	}

	return broker.Session{
		Token:          authToken,
		ExpiresAt:      next6AMIST(),
		ExternalUserID: creds.ExternalUserID,
		Extra:          map[string]string{"accesstoken": accessToken},
	}, nil
}

// next6AMIST returns today's 6 AM IST if it hasn't passed yet, otherwise
// tomorrow's -- matching MO's documented daily token expiry.
func next6AMIST() time.Time {
	now := time.Now().In(ist)
	expiry := time.Date(now.Year(), now.Month(), now.Day(), 6, 0, 0, 0, ist)
	if !expiry.After(now) {
		expiry = expiry.Add(24 * time.Hour)
	}
	return expiry
}
