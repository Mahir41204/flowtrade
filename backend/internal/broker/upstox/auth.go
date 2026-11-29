package upstox

import (
	"context"
	"encoding/json"
	"flowtrade/internal/broker"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"go.uber.org/zap"
)

// ist is fixed rather than loaded from the system tzdata database, which
// isn't present in minimal container images -- same reasoning as
// marketfeed.IST and motilaloswal's own ist var.
var ist = time.FixedZone("IST", 5*3600+30*60)

const (
	authDialogURL = apiBaseURL + "/v2/login/authorization/dialog"
	tokenURL      = apiBaseURL + "/v2/login/authorization/token"
)

// Login satisfies broker.Broker, but Upstox has no direct-credentials flow
// to implement it with -- see this package's doc comment. Always fails;
// production uses HostedLoginURL/CompleteHostedLogin and sandbox uses the
// explicit app-token session path.
func (c *Client) Login(ctx context.Context, creds broker.Credentials) (broker.Session, error) {
	return broker.Session{}, fmt.Errorf(
		"upstox: direct-credential login isn't supported -- Upstox is OAuth2/hosted-login only: %w",
		broker.ErrNotImplemented)
}

// HostedLoginURL returns the URL to send the user's browser to. Upstox's
// OAuth flow requires redirect_uri as an explicit, exactly-matching query
// param (unlike Motilal Oswal, whose callback is fixed at vendor
// registration and never passed per-request) -- see
// config.Config.UpstoxRedirectURI's doc comment for where that value comes
// from.
func (c *Client) HostedLoginURL() (string, error) {
	if !c.Configured() || strings.EqualFold(c.cfg.Environment, "sandbox") {
		return "", broker.ErrNotConfigured
	}
	if c.cfg.RedirectURI == "" {
		// The env var names belong in the server log for whoever fixes the
		// deployment config, not in a client response -- a customer hitting
		// this can't do anything about a missing UPSTOX_REDIRECT_URI/
		// PUBLIC_APP_URL, and telling them the names only exposes
		// deployment detail that has no business leaving this process. See
		// config.Config.UpstoxRedirectURI's doc comment for where the value
		// should come from.
		zap.L().Error("upstox: HostedLoginURL called with no RedirectURI configured -- set UPSTOX_REDIRECT_URI or PUBLIC_APP_URL")
		return "", broker.ErrNotConfigured
	}
	v := url.Values{}
	v.Set("response_type", "code")
	v.Set("client_id", c.cfg.ClientID)
	v.Set("redirect_uri", c.cfg.RedirectURI)
	return authDialogURL + "?" + v.Encode(), nil
}

// CompleteHostedLogin exchanges the authorization `code` Upstox's redirect
// appended to the callback URL for an access token, per the documented
// OAuth2 authorization-code grant (application/x-www-form-urlencoded body,
// not JSON -- the one endpoint in this package that isn't).
func (c *Client) CompleteHostedLogin(ctx context.Context, callbackQuery url.Values) (broker.Session, error) {
	if !c.Configured() || strings.EqualFold(c.cfg.Environment, "sandbox") {
		return broker.Session{}, broker.ErrNotConfigured
	}

	if errMsg := callbackQuery.Get("error"); errMsg != "" {
		desc := callbackQuery.Get("error_description")
		if desc == "" {
			desc = errMsg
		}
		return broker.Session{}, fmt.Errorf("upstox: login was not completed: %s", desc)
	}
	code := callbackQuery.Get("code")
	if code == "" {
		return broker.Session{}, fmt.Errorf("upstox: callback carried no authorization code")
	}

	form := url.Values{}
	form.Set("code", code)
	form.Set("client_id", c.cfg.ClientID)
	form.Set("client_secret", c.cfg.ClientSecret)
	form.Set("redirect_uri", c.cfg.RedirectURI)
	form.Set("grant_type", "authorization_code")

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return broker.Session{}, fmt.Errorf("upstox: building token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	res, err := c.httpClient.Do(req)
	if err != nil {
		return broker.Session{}, fmt.Errorf("upstox: token exchange request failed: %w", err)
	}
	defer res.Body.Close()

	respBody, err := io.ReadAll(res.Body)
	if err != nil {
		return broker.Session{}, fmt.Errorf("upstox: reading token response: %w", err)
	}
	if res.StatusCode >= 300 {
		return broker.Session{}, fmt.Errorf("upstox: token exchange returned status %d", res.StatusCode)
	}

	// Upstox's docs (fetched 2026-08-01) confirm access_token but don't spell
	// out the rest of the response schema -- user_id/email/user_name are
	// Upstox's commonly-referenced profile fields returned alongside it in
	// community examples, parsed best-effort here rather than assumed
	// authoritative. A missing access_token is the only thing treated as a
	// hard failure below.
	var tok struct {
		AccessToken string `json:"access_token"`
		UserID      string `json:"user_id"`
		Email       string `json:"email"`
		UserName    string `json:"user_name"`
	}
	if err := json.Unmarshal(respBody, &tok); err != nil {
		return broker.Session{}, fmt.Errorf("upstox: decoding token response: %w", err)
	}
	if tok.AccessToken == "" {
		return broker.Session{}, fmt.Errorf("upstox: token exchange succeeded but response carried no access_token")
	}

	return broker.Session{
		Token:          tok.AccessToken,
		ExpiresAt:      next330AMIST(),
		ExternalUserID: tok.UserID,
		Extra:          map[string]string{"email": tok.Email, "user_name": tok.UserName},
	}, nil
}

// next330AMIST assumes Upstox invalidates access tokens once daily like most
// Indian brokers' trading APIs -- UNCONFIRMED against Upstox's own docs,
// which don't state an expiry at all (see this package's doc comment).
// Placeholder pending a real login to observe actual behavior; if tokens
// last a different length of time, only this function needs to change --
// every caller already re-runs the hosted-login flow whenever ExpiresAt has
// passed, exactly like motilaloswal.next6AMIST's callers do.
func next330AMIST() time.Time {
	now := time.Now().In(ist)
	next := time.Date(now.Year(), now.Month(), now.Day(), 3, 30, 0, 0, ist)
	if !now.Before(next) {
		next = next.AddDate(0, 0, 1)
	}
	return next
}
