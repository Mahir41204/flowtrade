package upstox

import (
	"context"
	"flowtrade/internal/broker"
	"strings"
	"testing"
)

func TestConfigured(t *testing.T) {
	cases := []struct {
		name string
		cfg  Config
		want bool
	}{
		{"empty config", Config{}, false},
		{"only client id", Config{ClientID: "abc"}, false},
		{"only client secret", Config{ClientSecret: "xyz"}, false},
		{"both set", Config{ClientID: "abc", ClientSecret: "xyz"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := New(tc.cfg)
			if got := c.Configured(); got != tc.want {
				t.Errorf("Configured() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestHostedLoginURL(t *testing.T) {
	c := New(Config{ClientID: "my-client-id", ClientSecret: "secret", RedirectURI: "https://example.com/cb"})
	url, err := c.HostedLoginURL()
	if err != nil {
		t.Fatalf("HostedLoginURL() error = %v", err)
	}
	if !strings.HasPrefix(url, authDialogURL) {
		t.Errorf("URL %q does not start with %q", url, authDialogURL)
	}
	for _, want := range []string{"response_type=code", "client_id=my-client-id", "redirect_uri=https%3A%2F%2Fexample.com%2Fcb"} {
		if !strings.Contains(url, want) {
			t.Errorf("URL %q missing expected param %q", url, want)
		}
	}
}

func TestHostedLoginURLRequiresConfig(t *testing.T) {
	c := New(Config{})
	if _, err := c.HostedLoginURL(); err == nil {
		t.Fatal("expected an error for an unconfigured client, got nil")
	}
}

func TestHostedLoginURLRequiresRedirectURI(t *testing.T) {
	c := New(Config{ClientID: "id", ClientSecret: "secret"})
	if _, err := c.HostedLoginURL(); err == nil {
		t.Fatal("expected an error when RedirectURI is empty, got nil")
	}
}

func TestUpstoxOrderType(t *testing.T) {
	cases := map[string]string{
		"market":      "MARKET",
		"limit":       "LIMIT",
		"stop":        "SL",
		"unknown-abc": "MARKET",
	}
	for in, want := range cases {
		if got := upstoxOrderType(in); got != want {
			t.Errorf("upstoxOrderType(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestUpstoxProduct(t *testing.T) {
	cases := map[string]string{
		"":                "D",
		"DELIVERY":        "D",
		"SOMETHINGCUSTOM": "SOMETHINGCUSTOM",
	}
	for in, want := range cases {
		if got := upstoxProduct(in); got != want {
			t.Errorf("upstoxProduct(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestUpstoxCandleUnit(t *testing.T) {
	cases := []struct {
		interval     string
		wantUnit     string
		wantInterval string
	}{
		{"1min", "minutes", "1"},
		{"5min", "minutes", "5"},
		{"15min", "minutes", "15"},
		{"1day", "days", "1"},
		{"", "days", "1"},
		{"garbage", "days", "1"},
	}
	for _, tc := range cases {
		unit, interval, barsPerDay := upstoxCandleUnit(tc.interval)
		if unit != tc.wantUnit || interval != tc.wantInterval {
			t.Errorf("upstoxCandleUnit(%q) = (%q, %q), want (%q, %q)",
				tc.interval, unit, interval, tc.wantUnit, tc.wantInterval)
		}
		if barsPerDay <= 0 {
			t.Errorf("upstoxCandleUnit(%q) returned non-positive barsPerDay %d", tc.interval, barsPerDay)
		}
	}
}

func TestLoginIsNotImplemented(t *testing.T) {
	c := New(Config{ClientID: "id", ClientSecret: "secret"})
	if _, err := c.Login(context.Background(), broker.Credentials{}); err == nil {
		t.Fatal("expected Login to fail -- Upstox has no direct-credential flow")
	}
}
