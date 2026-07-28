package alerts

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// ---------------------------------------------------------------------------
// SSRF PROTECTION FOR USER-SUPPLIED WEBHOOKS
// ---------------------------------------------------------------------------
// A webhook URL is arbitrary text supplied by any registered user, and this
// server makes an HTTP request to it. Validating only "is it http(s) with a
// host" -- which is all this did -- makes the backend a general-purpose
// request proxy into whatever network it is deployed on:
//
//	http://169.254.169.254/latest/meta-data/iam/security-credentials/
//	http://127.0.0.1:5432/            (the database, on the same host)
//	http://10.0.3.14/internal-admin/  (anything in the VPC)
//
// The response body is never returned to the user, so this is "blind" SSRF --
// but blind SSRF against a cloud metadata endpoint is still how instance
// credentials get stolen, and the planned EKS deployment (see CLAUDE.md's
// stack) is exactly the environment where that matters.
//
// Two controls, because either alone is bypassable:
//
//  1. The hostname is resolved and every resulting IP checked against the
//     private/loopback/link-local ranges BEFORE the request is made. Checking
//     the literal string is not enough -- an attacker controls DNS for their
//     own domain and can simply point it at 127.0.0.1.
//
//  2. Redirects are refused outright. Otherwise a public, allowed URL can
//     answer with 302 -> http://169.254.169.254/... and Go's default client
//     follows it, having validated only the first hop.
//
// A DNS-rebinding race remains theoretically possible (resolve, then the
// record changes before the dial). Closing that needs a custom dialer that
// re-checks the address it actually connected to; noted rather than done,
// and the blast radius is bounded by the redirect ban and the fact that no
// response body ever reaches the user.
// ---------------------------------------------------------------------------

// blockedCIDRs are the ranges a user-supplied webhook may never resolve into.
var blockedCIDRs = func() []*net.IPNet {
	blocks := []string{
		"0.0.0.0/8",      // "this" network
		"10.0.0.0/8",     // RFC1918 private
		"100.64.0.0/10",  // RFC6598 carrier-grade NAT
		"127.0.0.0/8",    // loopback
		"169.254.0.0/16", // link-local -- cloud instance metadata lives here
		"172.16.0.0/12",  // RFC1918 private
		"192.0.0.0/24",   // IETF protocol assignments
		"192.168.0.0/16", // RFC1918 private
		"198.18.0.0/15",  // benchmarking
		"224.0.0.0/4",    // multicast
		"240.0.0.0/4",    // reserved
		"::1/128",        // IPv6 loopback
		"fc00::/7",       // IPv6 unique local
		"fe80::/10",      // IPv6 link-local
		// IPv4-mapped IPv6 (::ffff:a.b.c.d) is handled by normalizing the
		// input IP via To4() in isBlockedIP below, NOT by a CIDR entry here.
		// A "::ffff:0:0/96" entry was tried first and looked right, but
		// net.IPNet.Contains normalizes BOTH sides to 4 bytes when the
		// network address itself is To4()-convertible (::ffff:0:0 is), which
		// collapses a /96 IPv6 mask into an unconstrained 4-byte match --
		// i.e. it silently matched every IPv4 address, not just mapped ones,
		// and every public webhook target was rejected. Caught by
		// safeurl_test.go's public-address cases failing.
	}
	out := make([]*net.IPNet, 0, len(blocks))
	for _, b := range blocks {
		if _, n, err := net.ParseCIDR(b); err == nil {
			out = append(out, n)
		}
	}
	return out
}()

func isBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	// Normalize an IPv4-mapped IPv6 address (::ffff:a.b.c.d) to its plain
	// 4-byte form BEFORE any check below, so ::ffff:127.0.0.1 is judged
	// exactly like 127.0.0.1 -- see blockedCIDRs' doc comment on why this
	// replaced a dedicated (and subtly broken) CIDR entry.
	if ip4 := ip.To4(); ip4 != nil {
		ip = ip4
	}
	if ip.IsUnspecified() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return true
	}
	for _, block := range blockedCIDRs {
		if block.Contains(ip) {
			return true
		}
	}
	return false
}

// ValidateWebhookURL parses and vets a user-supplied webhook URL. Called both
// when the preference is saved (so the user gets immediate feedback) and again
// at delivery time (because DNS can change in between).
func ValidateWebhookURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("not a valid URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("must be an http:// or https:// URL")
	}
	host := u.Hostname()
	if host == "" {
		return nil, fmt.Errorf("must include a hostname")
	}

	ips, err := net.LookupIP(host)
	if err != nil || len(ips) == 0 {
		return nil, fmt.Errorf("hostname %q could not be resolved", host)
	}
	for _, ip := range ips {
		if isBlockedIP(ip) {
			return nil, fmt.Errorf("%q resolves to a private or reserved address (%s) -- webhooks must point at a publicly reachable endpoint", host, ip)
		}
	}
	return u, nil
}

// webhookClient refuses redirects, so a validated public URL cannot bounce the
// request to an internal one.
var webhookClient = &http.Client{
	Timeout: webhookTimeout,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return fmt.Errorf("alerts: webhook endpoint attempted a redirect to %s -- refused", req.URL.Redacted())
	},
}
