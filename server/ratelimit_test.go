package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

const testIP = "1.2.3.4"

func TestRateLimiter_AllowsInitially(t *testing.T) {
	rl := newRateLimiter()

	if !rl.allow(testIP) {
		t.Error("fresh IP should be allowed")
	}
}

func TestRateLimiter_BlocksAfterLimit(t *testing.T) {
	rl := newRateLimiter()

	ip := "10.0.0.1"

	// Record loginRateLimit failures — the (limit+1)th attempt should be blocked.
	for i := 0; i < loginRateLimit; i++ {
		rl.recordFailure(ip)
	}

	if rl.allow(ip) {
		t.Errorf("IP should be blocked after %d failures", loginRateLimit)
	}
}

func TestRateLimiter_AllowedBelowLimit(t *testing.T) {
	rl := newRateLimiter()

	ip := "10.0.0.2"

	for i := 0; i < loginRateLimit-1; i++ {
		rl.recordFailure(ip)
	}

	if !rl.allow(ip) {
		t.Errorf("IP should be allowed when below limit (%d failures)", loginRateLimit-1)
	}
}

func TestRateLimiter_ClearResetsCounter(t *testing.T) {
	rl := newRateLimiter()

	ip := "10.0.0.3"

	for i := 0; i < loginRateLimit; i++ {
		rl.recordFailure(ip)
	}

	rl.clear(ip)

	if !rl.allow(ip) {
		t.Error("IP should be allowed after clear")
	}
}

func TestRateLimiter_ClearNonexistent(t *testing.T) {
	rl := newRateLimiter()

	// Should not panic.
	rl.clear("not-seen-before")
}

func TestRateLimiter_DifferentIPsIndependent(t *testing.T) {
	rl := newRateLimiter()

	ip1, ip2 := "192.168.1.1", "192.168.1.2"

	for i := 0; i < loginRateLimit; i++ {
		rl.recordFailure(ip1)
	}

	if !rl.allow(ip2) {
		t.Error("ip2 should not be blocked by ip1's failures")
	}
}

func TestClientIP_WithPort(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "1.2.3.4:5678"

	ip := clientIP(r)
	if ip != testIP {
		t.Errorf("clientIP: got %q, want %q", ip, testIP)
	}
}

func TestClientIP_NoPort(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = testIP

	ip := clientIP(r)
	// net.SplitHostPort will fail; fallback is the raw RemoteAddr.
	if ip != testIP {
		t.Errorf("clientIP fallback: got %q, want %q", ip, testIP)
	}
}

func TestClientIP_IPv6(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "[::1]:9000"

	ip := clientIP(r)
	if ip != "::1" {
		t.Errorf("clientIP IPv6: got %q, want %q", ip, "::1")
	}
}

func TestClientIP_BehindProxy(t *testing.T) {
	tests := []struct {
		name       string
		remoteAddr string
		realIP     string
		want       string
	}{
		{"loopback proxy, IPv4 client", "127.0.0.1:5000", "203.0.113.7", "203.0.113.7"},
		{"loopback proxy, IPv6 client", "[::1]:5000", "2001:db8::7", "2001:db8::7"},
		{"loopback without header", "127.0.0.1:5000", "", "127.0.0.1"},
		{"loopback with invalid header", "127.0.0.1:5000", "not-an-ip", "127.0.0.1"},
		{"direct client can't spoof", "198.51.100.9:5000", "203.0.113.7", "198.51.100.9"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/api/login", nil)
			r.RemoteAddr = tt.remoteAddr

			// A forwarded-for value must never influence the result.
			r.Header.Set("X-Forwarded-For", "192.0.2.1")

			if tt.realIP != "" {
				r.Header.Set("X-Real-IP", tt.realIP)
			}

			if got := clientIP(r); got != tt.want {
				t.Errorf("clientIP: got %q, want %q", got, tt.want)
			}
		})
	}
}
