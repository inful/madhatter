package api

import (
	"context"
	"net/http"
	"strings"
)

// defaultAPIBaseURL is the origin used when there is no request to
// read one from — the local development default.
const defaultAPIBaseURL = "http://localhost:8080"

// requestKey is the context key under which the request being served
// is stored. HUMA hands a handler a plain context.Context, so a
// handler that needs the request's Host has no other way to reach
// it.
type requestKey struct{}

// withRequest stores the request in its own context so the handlers
// can read it back with requestFromContext.
func withRequest(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestKey{}, r)))
	})
}

// requestFromContext returns the HTTP request the handler is
// serving, or nil when there is none (a unit test calling the
// handler directly).
func requestFromContext(ctx context.Context) *http.Request {
	r, _ := ctx.Value(requestKey{}).(*http.Request)
	return r
}

// apiBaseURL returns the externally visible origin of the request:
// the scheme and the host the client used, so an absolute URL
// handed back to the client points at the server it talked to.
//
// The X-Forwarded-* and Forwarded headers take precedence because the
// app is deployed behind a reverse proxy that terminates TLS: the
// request the app sees is plain HTTP on an internal host.
func apiBaseURL(ctx context.Context) string {
	r := requestFromContext(ctx)
	if r == nil {
		return defaultAPIBaseURL
	}

	host := strings.TrimSpace(r.Header.Get("X-Forwarded-Host"))
	if host == "" {
		host = r.Host
	}

	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if forwarded := strings.TrimSpace(r.Header.Get("Forwarded")); forwarded != "" {
		proto, forwardedHost := parseForwardedHeader(forwarded)
		if proto != "" {
			scheme = proto
		}
		if forwardedHost != "" {
			host = forwardedHost
		}
	} else if proto := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")); proto != "" {
		scheme, _, _ = strings.Cut(proto, ",")
		scheme = strings.TrimSpace(scheme)
	}

	if host == "" {
		host = "localhost"
	}
	return scheme + "://" + host
}

// parseForwardedHeader extracts the proto and the host from a
// `Forwarded:` header value (RFC 7239). The first element wins; the
// header's other parameters (for=, by=) are not used.
func parseForwardedHeader(value string) (proto, host string) {
	first, _, _ := strings.Cut(value, ",")
	for part := range strings.SplitSeq(first, ";") {
		key, val, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		val = strings.Trim(strings.TrimSpace(val), `"`)
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "proto":
			proto = val
		case "host":
			host = val
		}
	}
	return proto, host
}
