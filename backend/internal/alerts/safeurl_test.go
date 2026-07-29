package alerts

import (
	"net"
	"net/http"
	"testing"

	"flowtrade/internal/models"
)

func mustParseIP(t *testing.T, s string) net.IP {
	t.Helper()
	ip := net.ParseIP(s)
	if ip == nil {
		t.Fatalf("net.ParseIP(%q) returned nil -- bad test IP literal", s)
	}
	return ip
}

func TestIsBlockedIP(t *testing.T) {
	blocked := []string{
		"127.0.0.1",              // loopback
		"127.0.0.53",             // loopback range, not just .1
		"169.254.169.254",        // cloud instance metadata -- the whole reason this exists
		"10.0.3.14",              // RFC1918 private (VPC-internal)
		"172.16.0.5",             // RFC1918 private
		"192.168.1.1",            // RFC1918 private
		"0.0.0.0",                // "this" network
		"224.0.0.1",              // multicast
		"100.64.0.1",             // carrier-grade NAT
		"::1",                    // IPv6 loopback
		"fe80::1",                // IPv6 link-local
		"fc00::1",                // IPv6 unique local
		"::ffff:127.0.0.1",       // IPv4-mapped IPv6 loopback -- must not slip through
		"::ffff:169.254.169.254", // IPv4-mapped IPv6 metadata endpoint
	}
	for _, ip := range blocked {
		t.Run(ip, func(t *testing.T) {
			if !isBlockedIP(mustParseIP(t, ip)) {
				t.Errorf("isBlockedIP(%s) = false, want true", ip)
			}
		})
	}
}

func TestIsBlockedIPAllowsPublicAddresses(t *testing.T) {
	public := []string{
		"8.8.8.8",       // Google DNS
		"1.1.1.1",       // Cloudflare DNS
		"93.184.216.34", // example.com (a real public IP at time of writing)
	}
	for _, ip := range public {
		t.Run(ip, func(t *testing.T) {
			if isBlockedIP(mustParseIP(t, ip)) {
				t.Errorf("isBlockedIP(%s) = true, want false -- a public IP must not be blocked", ip)
			}
		})
	}
}

func TestIsBlockedIPHandlesNil(t *testing.T) {
	if !isBlockedIP(nil) {
		t.Error("isBlockedIP(nil) = false, want true -- an unparseable address must fail closed")
	}
}

// Literal IP hostnames resolve via net.LookupIP without an actual DNS
// round-trip (net.LookupIP short-circuits on an already-valid IP literal),
// so these run offline and deterministically.

func TestValidateWebhookURLRejectsLoopback(t *testing.T) {
	if _, err := ValidateWebhookURL("http://127.0.0.1:8080/hook"); err == nil {
		t.Error("ValidateWebhookURL accepted a loopback URL")
	}
}

func TestValidateWebhookURLRejectsCloudMetadataEndpoint(t *testing.T) {
	if _, err := ValidateWebhookURL("http://169.254.169.254/latest/meta-data/iam/security-credentials/"); err == nil {
		t.Error("ValidateWebhookURL accepted the cloud instance metadata address")
	}
}

func TestValidateWebhookURLRejectsPrivateNetwork(t *testing.T) {
	for _, raw := range []string{
		"http://10.0.3.14/internal-admin/",
		"http://172.16.5.5/",
		"http://192.168.1.1/",
	} {
		if _, err := ValidateWebhookURL(raw); err == nil {
			t.Errorf("ValidateWebhookURL(%q) accepted a private-network address", raw)
		}
	}
}

func TestValidateWebhookURLRejectsIPv6Loopback(t *testing.T) {
	if _, err := ValidateWebhookURL("http://[::1]/hook"); err == nil {
		t.Error("ValidateWebhookURL accepted the IPv6 loopback address")
	}
}

func TestValidateWebhookURLRejectsNonHTTPScheme(t *testing.T) {
	for _, raw := range []string{
		"ftp://example.com/hook",
		"file:///etc/passwd",
		"gopher://example.com/hook",
	} {
		if _, err := ValidateWebhookURL(raw); err == nil {
			t.Errorf("ValidateWebhookURL(%q) accepted a non-http(s) scheme", raw)
		}
	}
}

func TestValidateWebhookURLRejectsMalformedURL(t *testing.T) {
	if _, err := ValidateWebhookURL("::not a url::"); err == nil {
		t.Error("ValidateWebhookURL accepted a malformed URL")
	}
}

func TestValidateWebhookURLRejectsMissingHost(t *testing.T) {
	if _, err := ValidateWebhookURL("http:///just-a-path"); err == nil {
		t.Error("ValidateWebhookURL accepted a URL with no hostname")
	}
}

func TestValidateWebhookURLAcceptsAPublicAddress(t *testing.T) {
	// A literal public IP as the host -- resolves locally, no network call.
	u, err := ValidateWebhookURL("https://8.8.8.8/hook")
	if err != nil {
		t.Fatalf("ValidateWebhookURL rejected a public address: %v", err)
	}
	if u.Hostname() != "8.8.8.8" {
		t.Errorf("returned URL host = %q, want 8.8.8.8", u.Hostname())
	}
}

func TestSendWebhookRefusesAnSSRFTarget(t *testing.T) {
	// SendWebhook re-validates at delivery time (not just when the
	// preference was saved) -- confirm an SSRF target is refused here too,
	// without ever attempting the network call.
	err := SendWebhook("http://169.254.169.254/latest/meta-data/", models.Notification{
		Kind: "trade_executed", Title: "test", Body: "test",
	})
	if err == nil {
		t.Error("SendWebhook delivered to the cloud metadata address instead of refusing it")
	}
}

func TestWebhookClientRefusesRedirects(t *testing.T) {
	req, err := http.NewRequest(http.MethodGet, "https://8.8.8.8/hook", nil)
	if err != nil {
		t.Fatalf("failed to build request: %v", err)
	}
	if err := webhookClient.CheckRedirect(req, nil); err == nil {
		t.Error("webhookClient.CheckRedirect returned nil -- a redirect would be followed, defeating the SSRF check on the first hop")
	}
}
