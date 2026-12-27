package server

import (
	"net"
	"net/http"
	"sync"
	"time"
)

// loginRateWindow and loginRateLimit define a simple sliding-window rate
// limit: at most loginRateLimit failed login attempts are allowed per IP
// within any loginRateWindow-long span. "Sliding" here is approximate rather
// than a true rolling window — see loginEntry — but it is enough to blunt
// brute-force password guessing without the complexity of a precise
// token-bucket or leaky-bucket algorithm.
const (
	loginRateWindow = time.Minute
	loginRateLimit  = 10 // max failed attempts per IP per window before lockout
)

// loginEntry tracks failed login attempts for a single IP address within a
// sliding time window.
type loginEntry struct {
	failures  int
	windowEnd time.Time
}

// rateLimiter counts failed login attempts per IP and blocks requests that
// exceed the threshold. It is safe for concurrent use.
//
// net/http runs each incoming request on its own goroutine, so two logins
// from different IPs (or even a burst of retries from the same IP) can call
// allow/recordFailure/clear concurrently. mu is a plain sync.Mutex (not a
// RWMutex) because every method here mutates the entries map — there is no
// read-only fast path worth splitting out, unlike srv.backupMu in
// server.go/backup.go which does have a many-readers/one-writer split.
type rateLimiter struct {
	mu      sync.Mutex
	entries map[string]*loginEntry // keyed by client IP address
}

func newRateLimiter() *rateLimiter {
	return &rateLimiter{entries: make(map[string]*loginEntry)}
}

// allow returns true when the IP has not exceeded the failure threshold.
// It also evicts stale entries from the map to bound memory use.
//
// Callers (handleLogin) check allow before verifying the submitted password,
// so a locked-out IP is rejected without the cost of a bcrypt comparison.
// recordFailure is only called after a real credential check fails, so the
// counter reflects failed attempts specifically — not every request that
// merely hit the endpoint (which would let an attacker exhaust a victim's
// login budget just by sending well-formed-but-unauthenticated requests from
// the victim's own IP, e.g. via CSRF).
func (rl *rateLimiter) allow(ip string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := time.Now()

	// Evict all windows that have expired.
	for k, e := range rl.entries {
		if now.After(e.windowEnd) {
			delete(rl.entries, k)
		}
	}

	e, ok := rl.entries[ip]
	if !ok {
		return true // no recorded failures in the current window
	}

	return e.failures < loginRateLimit
}

// recordFailure increments the failure counter for the IP. If no window is
// active for this IP a fresh one is started.
func (rl *rateLimiter) recordFailure(ip string) {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := time.Now()

	e, ok := rl.entries[ip]
	if !ok || now.After(e.windowEnd) {
		rl.entries[ip] = &loginEntry{failures: 1, windowEnd: now.Add(loginRateWindow)}

		return
	}

	e.failures++
}

// clear removes any failure record for the IP. Called on successful login so
// that a user who previously had failures is not penalized for past mistakes.
func (rl *rateLimiter) clear(ip string) {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	delete(rl.entries, ip)
}

// clientIP returns the address to rate-limit a request by.
//
// Normally that is the host from the request's RemoteAddr field, with the port
// stripped. When idtrack runs behind a reverse proxy on the same machine,
// however, every request arrives from the loopback address, and using it would
// put all users in one bucket: ten bad guesses by anyone would lock everyone
// out. So if, and only if, the direct peer is loopback, the X-Real-IP header
// is used instead.
//
// A remote client that connects directly can't spoof this, because its peer
// address isn't loopback. A client coming through the proxy can't either, as
// long as the proxy overwrites the header, e.g. in nginx:
//
//	proxy_set_header X-Real-IP $remote_addr;
//
// X-Forwarded-For is deliberately not consulted: proxies commonly append to
// it, which leaves client-supplied values at the front.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}

	if peer := net.ParseIP(host); peer != nil && peer.IsLoopback() {
		if real := net.ParseIP(r.Header.Get("X-Real-IP")); real != nil {
			return real.String()
		}
	}

	return host
}
