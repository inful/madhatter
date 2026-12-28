package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/inful/madhatter/internal/web"
)

// TestAPIBaseURL_PinsTheForwardedHeaderRules pins the externally
// visible origin the API hands back, and that the web surface agrees
// with it.
//
// The two surfaces each had their own copy of this logic. They now
// share one helper, and this test is the pin that says what it must
// answer: the app runs behind a reverse proxy that terminates TLS, so
// the request it sees is plain HTTP on an internal host, and the
// `Forwarded` and `X-Forwarded-*` headers carry the real origin.
func TestAPIBaseURL_PinsTheForwardedHeaderRules(t *testing.T) {
	cases := []struct {
		name       string
		host       string
		remoteAddr string
		headers    map[string]string
		want       string
	}{
		{
			name: "plain request",
			host: "rota.example.com",
			want: "http://rota.example.com",
		},
		{
			// A proxy sends the real host, and it is on the private
			// network the app documents. The claim is read because the
			// PEER is a trusted proxy — a header's presence would not
			// be enough.
			name:       "forwarded host",
			host:       "internal:8080",
			remoteAddr: "10.0.0.7:54321",
			headers:    map[string]string{"X-Forwarded-Host": "rota.example.com", "X-Forwarded-For": "203.0.113.9"},
			want:       "http://rota.example.com",
		},
		{
			// A client that reaches the app directly can send the
			// proxy marker itself. The peer is public, so the host it
			// claims is not read: the URLs built from it carry the
			// member's feed token, and the host decides where that
			// token goes.
			name:       "forwarded host from a client that reached the app directly",
			host:       "internal:8080",
			remoteAddr: "203.0.113.9:54321",
			headers:    map[string]string{"X-Forwarded-Host": "rota.example.com", "X-Forwarded-For": "203.0.113.9"},
			want:       "http://internal:8080",
		},
		{
			// Without a marker there is nothing in front of the server
			// that wrote the host, so the request's own host stands.
			// The URLs built from it carry the member's feed token:
			// the host decides where that token goes.
			name:    "forwarded host without a proxy marker",
			host:    "internal:8080",
			headers: map[string]string{"X-Forwarded-Host": "rota.example.com"},
			want:    "http://internal:8080",
		},
		{
			name:    "forwarded proto",
			host:    "internal:8080",
			headers: map[string]string{"X-Forwarded-Proto": "https"},
			want:    "https://internal:8080",
		},
		{
			name:       "forwarded header wins over the other two",
			host:       "internal:8080",
			remoteAddr: "10.0.0.7:54321",
			headers: map[string]string{
				"Forwarded":         "for=203.0.113.9;proto=https;host=rota.example.com",
				"X-Forwarded-Host":  "ignored.example.com",
				"X-Forwarded-Proto": "http",
			},
			want: "https://rota.example.com",
		},
		{
			// The RFC 7239 header carried the host with no guard at
			// all: a client could name the host the feed token is
			// handed to.
			name:       "forwarded header from a client that reached the app directly",
			host:       "internal:8080",
			remoteAddr: "203.0.113.9:54321",
			headers: map[string]string{
				"Forwarded": "for=203.0.113.9;proto=https;host=evil.example.com",
			},
			want: "https://internal:8080",
		},
		{
			name:       "forwarded header with a port",
			host:       "internal:8080",
			remoteAddr: "10.0.0.7:54321",
			headers:    map[string]string{"Forwarded": "for=203.0.113.9;proto=https;host=rota.example.com:8443"},
			want:       "https://rota.example.com:8443",
		},
		{
			name:       "first element of a forwarded list wins",
			host:       "internal:8080",
			remoteAddr: "10.0.0.7:54321",
			headers:    map[string]string{"Forwarded": "proto=https;host=first.example.com, proto=http;host=second.example.com"},
			want:       "https://first.example.com",
		},
		{
			name: "no host at all",
			host: "",
			want: "http://localhost",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "http://rota.example.com/", nil)
			r.Host = tc.host
			if tc.remoteAddr != "" {
				r.RemoteAddr = tc.remoteAddr
			}
			for name, value := range tc.headers {
				r.Header.Set(name, value)
			}

			ctx := context.WithValue(context.Background(), requestKey{}, r)

			assert.Equal(t, tc.want, apiBaseURL(ctx), "the API's base URL")
			assert.Equal(t, tc.want, web.BaseURLFromRequest(r),
				"the web surface must answer the same: one helper, one answer")
		})
	}
}

// TestAPIBaseURL_WithoutARequest pins the fallback for a handler that
// has no request to read (a unit test calling it directly).
func TestAPIBaseURL_WithoutARequest(t *testing.T) {
	assert.Equal(t, defaultAPIBaseURL, apiBaseURL(context.Background()))
}
