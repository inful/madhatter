package ratelimit

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestClientKeyFromRequest_IgnoresAClientSuppliedHeader pins the
// rule that keeps a client from choosing its own bucket.
//
// The forwarded headers are a claim. The container's published port is
// reachable from the network, so a client that connects directly and
// sends its own X-Forwarded-For would otherwise get a fresh bucket
// per request -- and the login limiter, the one that exists to stop a
// brute force against the OAuth flow, would never bite.
//
// A public peer is a client: its claim is ignored and the bucket key
// is the peer address.
func TestClientKeyFromRequest_IgnoresAClientSuppliedHeader(t *testing.T) {
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	r.RemoteAddr = "203.0.113.9:54321" // a public peer: a client
	r.Header.Set("X-Forwarded-For", "198.51.100.7")

	assert.Equal(t, "203.0.113.9", ClientKeyFromRequest(r),
		"a public peer's claim is ignored")
}

// TestClientKeyFromRequest_ReadsTheProxysClaim pins the other half:
// a peer on the loopback or a private network is the proxy the app
// documents, and its claim is the client address.
func TestClientKeyFromRequest_ReadsTheProxysClaim(t *testing.T) {
	for _, peer := range []string{"127.0.0.1:1234", "10.0.0.1:1234", "192.168.1.5:1234"} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
		r.RemoteAddr = peer
		r.Header.Set("X-Forwarded-For", "198.51.100.7")

		assert.Equal(t, "198.51.100.7", ClientKeyFromRequest(r),
			"the proxy's claim is read for peer %s", peer)
	}
}

// TestClientKeyFromRequest_TrustedProxyCIDRs pins the operator's
// lever: naming the proxies stops the guessing, and a peer that is
// not named loses the right to set the header.
func TestClientKeyFromRequest_TrustedProxyCIDRs(t *testing.T) {
	t.Setenv("TRUSTED_PROXY_CIDRS", "172.20.0.0/16")

	// The named proxy: its claim is read.
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	r.RemoteAddr = "172.20.0.5:1234"
	r.Header.Set("X-Forwarded-For", "198.51.100.7")
	assert.Equal(t, "198.51.100.7", ClientKeyFromRequest(r),
		"a named proxy's claim is read")

	// A peer that is not named: even a private one loses the right.
	r2 := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	r2.RemoteAddr = "10.0.0.1:1234"
	r2.Header.Set("X-Forwarded-For", "198.51.100.7")
	assert.Equal(t, "10.0.0.1", ClientKeyFromRequest(r2),
		"a peer that is not named loses the right to set the header")
}

// TestLimiter_NamedProxySpoofingDoesNotBuyAFreshBucket pins the whole
// point: with the proxies named, a client that varies the part of the
// header it controls still lands in the same bucket.
func TestLimiter_NamedProxySpoofingDoesNotBuyAFreshBucket(t *testing.T) {
	t.Setenv("TRUSTED_PROXY_CIDRS", "172.20.0.0/16")
	limiter := New(3, 0)
	mw := MiddlewareWithKey(limiter, ClientKeyFromRequest, alwaysOKHandler)

	const proxyWritten = "198.51.100.7"
	for i := range 5 {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/x", nil)
		req.RemoteAddr = "172.20.0.5:1234" // the named proxy
		req.Header.Set("X-Forwarded-For",
			"203.0.113."+strconv.Itoa(i)+", "+proxyWritten)
		rec := httptest.NewRecorder()
		mw.ServeHTTP(rec, req)

		if i < 3 {
			assert.Equal(t, http.StatusOK, rec.Code, "request %d should pass", i+1)
			continue
		}
		assert.Equal(t, http.StatusTooManyRequests, rec.Code,
			"request %d must be refused: a spoofed header must not buy a fresh bucket", i+1)
	}
}
