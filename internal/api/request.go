package api

import (
	"context"
	"net/http"

	"github.com/inful/madhatter/internal/web"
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
//
// The rule itself lives in the web package, which the API already
// depends on: the two surfaces used to carry their own copy of it,
// and one helper means one answer.
func apiBaseURL(ctx context.Context) string {
	r := requestFromContext(ctx)
	if r == nil {
		return defaultAPIBaseURL
	}

	// The configured origin wins when the operator has told the app
	// which one it is: the subscription URL carries the member's feed
	// token, and a host the client chose would point that token at
	// another origin.
	return web.PublicOrigin(r)
}
