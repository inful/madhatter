package ratelimit

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestLimiter_SpoofedForwardedForDoesNotBuyAFreshBucket pins the
// rate-limit bypass: a client that sends its own X-Forwarded-For used
// to get a fresh bucket for every request, so the limit never bit.
//
// A proxy appends the address it received the request from, so the
// header the server sees is "<what the client sent>, <what the proxy
// wrote>". The bucket key is the right-most element — the one the
// proxy wrote — so a client that varies the part it controls still
// lands in the same bucket.
func TestLimiter_SpoofedForwardedForDoesNotBuyAFreshBucket(t *testing.T) {
	limiter := New(3, 0) // no refill — the bucket empties after 3
	mw := MiddlewareWithKey(limiter, ClientKeyFromRequest, alwaysOKHandler)

	// The address the proxy wrote is the same on every request: it
	// is the same client talking to the same proxy.
	const proxyWritten = "198.51.100.7"

	for i := range 5 {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/x", nil)
		req.RemoteAddr = "10.0.0.1:1234" // the proxy
		req.Header.Set("X-Forwarded-For",
			"203.0.113."+strconv.Itoa(i)+", "+proxyWritten) // spoofed, then the proxy's own entry
		rec := httptest.NewRecorder()
		mw.ServeHTTP(rec, req)

		if i < 3 {
			assert.Equal(t, http.StatusOK, rec.Code, "request %d should pass", i+1)
			continue
		}
		assert.Equal(t, http.StatusTooManyRequests, rec.Code,
			"request %d must be refused: a spoofed X-Forwarded-For must not buy a fresh bucket", i+1)
	}
}

// TestClientKeyFromRequest_UsesTheRightMostForwardedElement pins which
// element of the forwarded list wins: the last one, because that is
// the entry the proxy appended.
func TestClientKeyFromRequest_UsesTheRightMostForwardedElement(t *testing.T) {
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	r.RemoteAddr = "10.0.0.1:1234"
	r.Header.Set("X-Forwarded-For", "203.0.113.9, 198.51.100.7, 192.0.2.1")

	assert.Equal(t, "192.0.2.1", ClientKeyFromRequest(r),
		"the right-most element is the one the proxy wrote")
}

// TestClientKeyFromRequest_UsesTheRightMostForwardedHeader pins the
// same rule for the RFC 7239 header: the elements form a list, and
// the last one is the proxy's own entry.
func TestClientKeyFromRequest_UsesTheRightMostForwardedHeader(t *testing.T) {
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	r.RemoteAddr = "10.0.0.1:1234"
	r.Header.Set("Forwarded", "for=203.0.113.9;proto=https, for=192.0.2.1;proto=https")

	assert.Equal(t, "192.0.2.1", ClientKeyFromRequest(r),
		"the right-most Forwarded element is the one the proxy wrote")
}
