package motilaloswal

import (
	"context"
	"flowtrade/internal/broker"
	"fmt"
	"net/url"
	"strings"
	"time"

	"go.uber.org/zap"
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
	authObj, err := c.doObject(ctx, "/rest/login/v7/authdirectapi", authBody, nil)
	if err != nil {
		return broker.Session{}, fmt.Errorf("motilaloswal: login: %w", err)
	}
	authToken := extractString(authObj, "authtoken", "auth_token", "token")
	if authToken == "" {
		return broker.Session{}, fmt.Errorf("motilaloswal: login response had no authtoken")
	}

	return c.sessionFromAuthToken(ctx, creds.ExternalUserID, authToken)
}

// sessionFromAuthToken runs the second documented login step
// (getaccesstoken) shared by both auth flows this adapter supports: direct
// credentials (Login, above) and the hosted login portal redirect
// (CompleteHostedLogin, below) -- both produce an authtoken first, by
// different means, and both still need a separately-issued accesstoken
// before any other endpoint will accept the session (see commonHeaders).
func (c *Client) sessionFromAuthToken(ctx context.Context, externalUserID, authToken string) (broker.Session, error) {
	interim := &broker.Session{Token: authToken}
	tokenBody := map[string]any{"userid": externalUserID}
	tokenObj, err := c.doObject(ctx, "/rest/login/v1/getaccesstoken", tokenBody, interim)
	if err != nil {
		return broker.Session{}, fmt.Errorf("motilaloswal: generating access token: %w", err)
	}
	accessToken := extractString(tokenObj, "accesstoken", "access_token", "token")
	if accessToken == "" {
		return broker.Session{}, fmt.Errorf("motilaloswal: access-token response had no accesstoken")
	}

	return broker.Session{
		Token:          authToken,
		ExpiresAt:      next6AMIST(),
		ExternalUserID: externalUserID,
		Extra:          map[string]string{"accesstoken": accessToken},
	}, nil
}

// loginPortalURL is the hosted login page (Model A) -- not part of the REST
// API base URLs in client.go, it's a browser-facing page on a different
// host. Docs flag two different UAT hostnames appearing across MO's own
// documentation for this specifically (uattrade.motilaloswaluat.com vs
// uattrade.motilaloswal.com:83) -- this uses the one MO's reference
// actually documents; swap it here first if UAT rejects it (see
// docs/motilal-oswal-openapi-reference.md).
func (c *Client) loginPortalURL() string {
	if strings.EqualFold(c.cfg.Environment, "production") {
		return "https://invest.motilaloswal.com/OpenAPI/Login.aspx"
	}
	return "https://uattrade.motilaloswaluat.com/OpenAPI/Login.aspx"
}

// HostedLoginURL implements broker.HostedLoginBroker. The callback this
// redirects back to isn't a request parameter -- it's whatever's registered
// against this app's API key in MO's vendor dashboard (a one-time setup
// step outside this codebase), so unlike a typical OAuth authorize URL,
// there's no redirect_uri/state to attach here.
func (c *Client) HostedLoginURL() (string, error) {
	if !c.Configured() {
		return "", broker.ErrNotConfigured
	}
	return c.loginPortalURL() + "?apikey=" + url.QueryEscape(c.cfg.AppKey), nil
}

// CompleteHostedLogin implements broker.HostedLoginBroker: it takes the raw
// query parameters MO's redirect appended to our registered callback URL
// and turns them into a full Session, the same way Login does after
// authdirectapi -- just skipping straight to the authtoken MO already
// issued during the hosted login instead of obtaining one via password/TOTP.
//
// Confidence note: MO's docs (see loginPortalURL) don't specify the
// callback's exact query parameter names, so this tries several plausible
// candidates defensively, matching this package's existing style for
// under-specified response shapes (see extractField in client.go). Verify
// the real parameter names the first time this runs against UAT and adjust
// the candidate lists below if MO uses something else.
func (c *Client) CompleteHostedLogin(ctx context.Context, query url.Values) (broker.Session, error) {
	if !c.Configured() {
		return broker.Session{}, broker.ErrNotConfigured
	}

	authToken := firstQueryValue(query, "authtoken", "auth_token", "token")
	if authToken == "" {
		// Logs only the param NAMES, never the query string itself: if MO's
		// real callback uses a param name outside the candidate list above,
		// the value under that name could be the actual auth token, and
		// query.Encode() would put it straight into the log.
		zap.L().Warn("motilaloswal: hosted login callback had no recognized auth token param",
			zap.Strings("param_names", queryKeys(query)))
		return broker.Session{}, fmt.Errorf(
			"motilaloswal: the login callback didn't include a recognized auth token")
	}

	externalUserID := firstQueryValue(query, "userid", "clientcode", "client_code", "loginid", "user_id")
	if externalUserID == "" {
		var err error
		externalUserID, err = c.lookupUserID(ctx, authToken)
		if err != nil {
			return broker.Session{}, err
		}
	}

	return c.sessionFromAuthToken(ctx, externalUserID, authToken)
}

// lookupUserID recovers the account id via getprofile when MO's hosted
// login callback doesn't include one directly -- getaccesstoken requires a
// userid, so a callback that omits it would otherwise leave no way to
// complete the session. Uses just the authtoken (no accesstoken yet), which
// commonHeaders supports since it treats session.Extra as optional.
func (c *Client) lookupUserID(ctx context.Context, authToken string) (string, error) {
	interim := &broker.Session{Token: authToken}
	obj, err := c.doObject(ctx, "/rest/login/v5/getprofile", map[string]any{}, interim)
	if err != nil {
		return "", fmt.Errorf("motilaloswal: looking up account id after hosted login: %w", err)
	}
	id := extractString(obj, "clientcode", "userid", "client_code", "loginid")
	if id == "" {
		// Field names only, never the response body -- getprofile can return
		// PII (name, email, phone) that has no reason to land in logs.
		zap.L().Debug("motilaloswal: getprofile response had no recognized account id field",
			zap.Strings("field_names", objectKeys(obj)))
		return "", fmt.Errorf(
			"motilaloswal: could not determine the account id from the login callback or getprofile")
	}
	return id, nil
}

// Logout implements broker.LogoutBroker via the documented
// /rest/login/v5/logout endpoint. Confirmed live to matter: a hosted-login
// session that's still active on MO's own server when the user reconnects
// (e.g. immediately after disconnecting here, which never told MO anything)
// can make that next hosted login fail with "Invalid User Id, Api Key"
// (MO1001) even though the apikey/userid pair is fine -- MO appears to
// reject issuing a second live authtoken for the same pair. Calling this on
// disconnect closes that window. Best-effort by design (see LogoutBroker's
// doc comment): the caller logs a failure here and proceeds with the local
// disconnect regardless.
func (c *Client) Logout(ctx context.Context, session broker.Session) error {
	if !c.Configured() {
		return broker.ErrNotConfigured
	}
	_, err := c.do(ctx, "/rest/login/v5/logout", map[string]any{"userid": session.ExternalUserID}, &session)
	if err != nil {
		return fmt.Errorf("motilaloswal: logout: %w", err)
	}
	return nil
}

// firstQueryValue returns the first non-empty value among candidates, tried
// in order -- used to defensively parse a callback whose exact param names
// aren't fully documented (see CompleteHostedLogin).
func firstQueryValue(q url.Values, candidates ...string) string {
	for _, c := range candidates {
		if v := q.Get(c); v != "" {
			return v
		}
	}
	return ""
}

// queryKeys and objectKeys return just the field names of a query string /
// decoded JSON object, for logging shapes without values -- see their call
// sites in CompleteHostedLogin/lookupUserID above.
func queryKeys(q url.Values) []string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	return keys
}

func objectKeys(obj map[string]any) []string {
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	return keys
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
