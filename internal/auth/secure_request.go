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
// cookie issued without Secure.
//
// The forwarded claim is only trusted when the request also carries a
// proxy marker — X-Forwarded-For, or the RFC 7239 Forwarded header —
// which a direct client cannot produce without a proxy in front of
// the server that rewrites it.
//
// This is the app's one rule. The session cookie, the OAuth state
// cookie, the CSRF cookie and the HSTS header all go through it, so
// they cannot disagree about what "over HTTPS" means. The rule lives
// here so internal/web (which sets the HSTS header) and internal/auth
// (which sets the cookie flags) share it — see
// internal/web/security_headers.go.
func IsSecureRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if !hasProxyMarker(r) {
		return false
	}
	return strings.EqualFold(forwardedScheme(r), "https")
}

// RequestScheme returns the scheme the request reached the server
// over: "https" or "http".
//
// It reads the same headers as IsSecureRequest, so a link built from
// it names the origin the user is on. It does not ask for the proxy
// marker: a URL is not a security decision, and a deployment whose
// proxy sets only X-Forwarded-Proto would otherwise get an http://
// link in every notification.
func RequestScheme(r *http.Request) string {
	if r.TLS != nil {
		return "https"
	}
	if strings.EqualFold(forwardedScheme(r), "https") {
		return "https"
	}
	return "http"
}

// hasProxyMarker reports whether the request carries a header only a
// proxy in front of the server would add.
func hasProxyMarker(r *http.Request) bool {
	return HasProxyMarker(r)
}

// HasProxyMarker reports whether the request carries a header only a
// proxy in front of the server would add.
//
// Exported because the web layer asks the same question when it
// builds an absolute URL: a forwarded host is a claim, and a claim
// is only worth reading when something in front of the server wrote
// it.
func HasProxyMarker(r *http.Request) bool {
	return r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("Forwarded") != ""
}

// forwardedScheme reads the scheme the client used from the
// forwarded headers.
//
// X-Forwarded-Proto wins; the RFC 7239 Forwarded header is the
// fallback. Both may be a list: a proxy that appends sends
// "https, http". The list is cut at its first comma and the first
// element decides, because that is the scheme the client used — the
// later elements are the hops after it.
func forwardedScheme(r *http.Request) string {
	if proto := firstElement(r.Header.Get("X-Forwarded-Proto")); proto != "" {
		return proto
	}
	return forwardedProto(firstElement(r.Header.Get("Forwarded")))
}

// firstElement returns the first element of a comma-separated header
// value, trimmed.
func firstElement(value string) string {
	first, _, _ := strings.Cut(value, ",")
	return strings.TrimSpace(first)
}

// forwardedProto returns the proto parameter of an RFC 7239
// Forwarded header element ("for=192.0.2.43;proto=https"). It
// returns "" when the element carries none.
func forwardedProto(element string) string {
	for part := range strings.SplitSeq(element, ";") {
		key, value, ok := strings.Cut(part, "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(key), "proto") {
			continue
		}
		return strings.Trim(strings.TrimSpace(value), `"`)
	}
	return ""
}
