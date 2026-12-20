package auth

import (
	"net/http"
	"strings"
)

// IsSecureRequest reports whether the request reached the server over
// HTTPS, and therefore whether a cookie issued for it must carry the
// Secure attribute.
//
// A real TLS connection always decides: the connection is a fact, the
// forwarded header is a claim. Without that rule a client with a TLS
// connection that sends "X-Forwarded-Proto: http" got the session
// cookie issued without Secure, and a proxy that appends to the
// header ("http, https") was read as "http" for the same reason.
//
// The forwarded header is only trusted when the request also carries
// X-Forwarded-For, which a direct client cannot produce without a
// proxy in front of the server that rewrites it. This is the same
// rule the CSRF cookie uses (see internal/web/csrf.go, which calls
// this helper).
func IsSecureRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	proto := r.Header.Get("X-Forwarded-Proto")
	forwardedFor := r.Header.Get("X-Forwarded-For")
	return strings.EqualFold(proto, "https") && forwardedFor != ""
}
