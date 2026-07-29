package motilaloswal

import (
	"net/http"
	"testing"
)

// TestNewWithoutProxyURLUsesDefaultTransport covers the unchanged path --
// most deployments have no MOTILAL_PROXY_URL set and should keep dialing
// Motilal Oswal directly, exactly as before Config.ProxyURL existed.
func TestNewWithoutProxyURLUsesDefaultTransport(t *testing.T) {
	c := New(Config{AppKey: "key", AppSecret: "secret", Environment: "uat"})
	if c.httpClient.Transport != nil {
		t.Errorf("httpClient.Transport = %v, want nil (default transport) when ProxyURL is unset", c.httpClient.Transport)
	}
}

// TestNewWithProxyURLConfiguresProxyTransport covers the case this field
// exists for: a deployment with no static outbound IP of its own routes MO
// traffic through a dedicated relay (see infra/mo-proxy) instead.
func TestNewWithProxyURLConfiguresProxyTransport(t *testing.T) {
	c := New(Config{
		AppKey: "key", AppSecret: "secret", Environment: "production",
		ProxyURL: "http://mo:some-token@203.0.113.5:8443",
	})
	transport, ok := c.httpClient.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("httpClient.Transport = %T, want *http.Transport when ProxyURL is set", c.httpClient.Transport)
	}
	if transport.Proxy == nil {
		t.Fatal("transport.Proxy is nil -- ProxyURL was set but no proxy function was configured")
	}

	req, err := http.NewRequest(http.MethodGet, baseURLProduction+"/some/path", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	proxyURL, err := transport.Proxy(req)
	if err != nil {
		t.Fatalf("transport.Proxy(req): %v", err)
	}
	if proxyURL == nil || proxyURL.Host != "203.0.113.5:8443" {
		t.Errorf("proxy target = %v, want host 203.0.113.5:8443", proxyURL)
	}
	if proxyURL.User == nil || proxyURL.User.Username() != "mo" {
		t.Errorf("proxy userinfo = %v, want username mo (carries the auth token Go sends as Proxy-Authorization)", proxyURL.User)
	}
}
