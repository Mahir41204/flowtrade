package middleware

import (
	"strings"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// ApplyTrustedProxies configures which upstream hops gin will believe when it
// derives a client IP from X-Forwarded-For / X-Real-IP.
//
// Gin's default is to trust every proxy, which means c.ClientIP() returns
// whatever the caller put in the header. Every rate limiter in this API keys
// on that value, including the per-IP limit on /auth/register|login|refresh --
// so with the default in place, brute-force and credential-stuffing
// protection was defeated by incrementing a header, and the market-data
// limiter (which exists to stop one client exhausting a shared upstream
// quota for everyone) was equally decorative.
//
// An empty list means "trust nothing": ClientIP() is then the actual TCP peer
// address, which is correct and un-spoofable when the API is reached
// directly. Behind a load balancer that terminates client connections, set
// TRUSTED_PROXIES to that balancer's CIDR so real client addresses are
// recovered from the header it sets -- and only from it.
func ApplyTrustedProxies(r *gin.Engine, raw string) error {
	var proxies []string
	for _, p := range strings.Split(raw, ",") {
		if p = strings.TrimSpace(p); p != "" {
			proxies = append(proxies, p)
		}
	}

	if len(proxies) == 0 {
		zap.L().Info("No TRUSTED_PROXIES configured -- client IPs come from the direct connection " +
			"and X-Forwarded-For is ignored. Set TRUSTED_PROXIES if this API runs behind a load balancer, " +
			"or per-IP rate limits will see the balancer's address for every request.")
		return r.SetTrustedProxies(nil)
	}

	zap.L().Info("Trusting proxy headers from configured networks only",
		zap.Strings("trusted_proxies", proxies))
	return r.SetTrustedProxies(proxies)
}
