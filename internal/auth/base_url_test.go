package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestAuthManager_BaseURLReadsTheForwardedHostOnlyFromATrustedProxy
// pins that the forwarded host is a claim, not an identity.
//
// The header's presence is not proof: a client that reaches the app
// directly can send X-Forwarded-Host itself. The peer is the proof —
// the same rule the rate limiter buckets on and the calendar URLs use:
// the host decides where the app sends the reader.
func TestAuthManager_BaseURLReadsTheForwardedHostOnlyFromATrustedProxy(t *testing.T) {
	am := &AuthManager{}

	// A client that reached the app directly. Its claim is ignored.
	client := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://app.internal/login", nil)
	client.RemoteAddr = "203.0.113.7:1234"
	client.Header.Set("X-Forwarded-Host", "evil.example")
	assert.Equal(t, "http://app.internal", am.baseURL(client),
		"a forged forwarded host must not name the origin the reader is sent to")

	// A proxy on the loopback: the deployment's own proxy.
	proxy := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://app.internal/login", nil)
	proxy.RemoteAddr = "127.0.0.1:1234"
	proxy.Header.Set("X-Forwarded-Host", "rota.example.com")
	assert.Equal(t, "http://rota.example.com", am.baseURL(proxy),
		"a trusted proxy's forwarded host is the origin the reader is on")
}
