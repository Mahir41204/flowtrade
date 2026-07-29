// mo-proxy is a minimal, scoped HTTP CONNECT proxy: it exists only to give
// the FlowTrade backend (deployed somewhere with no static outbound IP,
// e.g. Render's free/default tier) a fixed, known source address for calls
// to Motilal Oswal's API -- see backend/internal/broker/motilaloswal.
// Config.ProxyURL's doc comment for the full reasoning.
//
// Deliberately NOT a general-purpose open proxy:
//   - Only CONNECT is supported (MO's API is HTTPS-only; there is nothing
//     else this needs to relay).
//   - The CONNECT target host must be in the allowlist (Motilal Oswal's
//     production and UAT hosts by default) -- anything else is refused
//     before a connection is ever dialed.
//   - Every request must carry a valid Proxy-Authorization: Basic header
//     matching AUTH_TOKEN below. Go's http.Transport sends this
//     automatically when the proxy URL configured on the client includes
//     userinfo (http://user:token@host:port), which is exactly how
//     MOTILAL_PROXY_URL is meant to be set.
//
// Runs as a systemd service on the Lightsail box (see infra/mo-proxy/
// mo-proxy.service and infra/mo-proxy/README.md for deploy instructions).
package main

import (
	"crypto/subtle"
	"encoding/base64"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

func main() {
	listenAddr := envOr("LISTEN_ADDR", ":8443")
	authToken := os.Getenv("AUTH_TOKEN")
	if authToken == "" {
		log.Fatal("AUTH_TOKEN must be set -- refusing to run an unauthenticated proxy")
	}
	allowedHosts := splitAndTrim(envOr("ALLOWED_HOSTS", "openapi.motilaloswal.com,openapi.motilaloswaluat.com"))

	srv := &http.Server{
		Addr: listenAddr,
		Handler: &proxyHandler{
			authToken:    authToken,
			allowedHosts: allowedHosts,
		},
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Printf("mo-proxy listening on %s, allowed hosts: %v", listenAddr, allowedHosts)
	log.Fatal(srv.ListenAndServe())
}

type proxyHandler struct {
	authToken    string
	allowedHosts []string
}

func (p *proxyHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodConnect {
		http.Error(w, "only CONNECT is supported", http.StatusMethodNotAllowed)
		return
	}
	if !p.authorized(r) {
		w.Header().Set("Proxy-Authenticate", `Basic realm="mo-proxy"`)
		http.Error(w, "proxy authentication required", http.StatusProxyAuthRequired)
		return
	}

	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host // r.Host had no port (unusual for CONNECT, but be safe)
	}
	if !p.hostAllowed(host) {
		log.Printf("refused CONNECT to disallowed host %q", host)
		http.Error(w, "target host not allowed", http.StatusForbidden)
		return
	}

	dest, err := net.DialTimeout("tcp", r.Host, 10*time.Second)
	if err != nil {
		http.Error(w, "failed to reach target", http.StatusBadGateway)
		return
	}
	defer dest.Close()

	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "hijacking not supported", http.StatusInternalServerError)
		return
	}
	clientConn, _, err := hijacker.Hijack()
	if err != nil {
		return
	}
	defer clientConn.Close()

	if _, err := clientConn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n")); err != nil {
		return
	}

	// Splice both directions; either side closing ends the tunnel.
	done := make(chan struct{}, 2)
	go func() { io.Copy(dest, clientConn); done <- struct{}{} }()
	go func() { io.Copy(clientConn, dest); done <- struct{}{} }()
	<-done
}

func (p *proxyHandler) authorized(r *http.Request) bool {
	auth := r.Header.Get("Proxy-Authorization")
	const prefix = "Basic "
	if !strings.HasPrefix(auth, prefix) {
		return false
	}
	decoded, err := base64.StdEncoding.DecodeString(auth[len(prefix):])
	if err != nil {
		return false
	}
	// Username is unchecked on purpose -- the token is the only credential
	// that matters; a fixed "mo" username keeps client-side proxy URLs
	// simple (http://mo:<token>@host:port).
	_, password, ok := strings.Cut(string(decoded), ":")
	if !ok {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(password), []byte(p.authToken)) == 1
}

func (p *proxyHandler) hostAllowed(host string) bool {
	for _, allowed := range p.allowedHosts {
		if strings.EqualFold(host, allowed) {
			return true
		}
	}
	return false
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func splitAndTrim(s string) []string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}
