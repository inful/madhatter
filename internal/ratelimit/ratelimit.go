// Package ratelimit provides a small, in-memory, per-IP token-bucket
// rate limiter. It is sufficient for single-instance deployments; a
// multi-instance deployment should swap the storage backend for a
// shared counter (Redis etc.) but the API stays the same.
package ratelimit

import (
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// TokenBucket is a tiny token-bucket limiter. Each bucket holds up
// to Capacity tokens and refills continuously at RefillRate tokens
// per second. The bucket drains by one token on every Allow.
type TokenBucket struct {
	Capacity   int
	RefillRate float64
	tokens     float64
	lastRefill time.Time
	mu         sync.Mutex
}

// NewTokenBucket constructs a bucket pre-filled to capacity.
func NewTokenBucket(capacity int, refillRate float64) *TokenBucket {
	return &TokenBucket{
		Capacity:   capacity,
		RefillRate: refillRate,
		tokens:     float64(capacity),
		lastRefill: time.Now(),
	}
}

// Allow consumes one token if available. It returns (true, 0) when
// the request may proceed, or (false, retryAfter) when the bucket is
// empty; the caller should respond 429 with Retry-After = retryAfter.
func (b *TokenBucket) Allow() (bool, time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()

	now := time.Now()
	elapsed := now.Sub(b.lastRefill).Seconds()
	b.tokens += elapsed * b.RefillRate
	if b.tokens > float64(b.Capacity) {
		b.tokens = float64(b.Capacity)
	}
	b.lastRefill = now

	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}

	deficit := 1 - b.tokens
	wait := time.Duration(float64(time.Second) * deficit / b.RefillRate)
	return false, wait
}

// lastUsed returns when the bucket last saw a request. The refill
// anchor moves on every Allow, so it doubles as the idle clock the
// sweep reads.
func (b *TokenBucket) lastUsed() time.Time {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.lastRefill
}

// Limiter is a keyed token-bucket registry. The key is typically the
// client IP; the registry lazily creates a bucket the first time it
// sees a key. The per-bucket mutexes keep contention inside a single
// bucket (and thus a single client) from serializing unrelated
// clients.
type Limiter struct {
	Capacity   int
	RefillRate float64
	mu         sync.Mutex
	buckets    map[string]*TokenBucket
	lastSweep  time.Time
}

// New creates a limiter that admits `capacity` requests immediately
// per key and refills at `refillRate` tokens/second (continuous, not
// bursty).
func New(capacity int, refillRate float64) *Limiter {
	return &Limiter{
		Capacity:   capacity,
		RefillRate: refillRate,
		buckets:    make(map[string]*TokenBucket),
	}
}

// Allow returns (true, 0) if the request from key may proceed, or
// (false, retryAfter) if the bucket is empty.
func (r *Limiter) Allow(key string) (bool, time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	// The sweep runs before the lookup: a bucket it drops was idle
	// for a whole window, so it was full again anyway — the request
	// below gets the same allowance either way.
	r.sweepLocked(time.Now())
	b, ok := r.buckets[key]
	if !ok {
		b = NewTokenBucket(r.Capacity, r.RefillRate)
		r.buckets[key] = b
	}
	// The token is consumed while the registry lock is still held.
	// The sweep drops the buckets it finds idle, so a request that
	// gave the lock back before it consumed its token could have
	// its bucket dropped in between: the token would be spent on an
	// orphaned bucket and the next request for that key would start
	// from a fresh, full one — a second full allowance.
	//
	// The bucket has its own mutex, so holding the registry lock
	// across the consumption costs nothing but the few nanoseconds
	// the bucket's own lock takes. The lock order stays the same as
	// the sweep's: registry lock, then bucket lock.
	return b.Allow()
}

// idleTTL is how long a bucket may sit unused before the sweep may
// drop it: the time an empty bucket needs to refill to capacity.
// An idle bucket is full again by then, so dropping it loses
// nothing.
//
// A limiter with no refill (RefillRate 0) has no idle window: its
// buckets stay empty forever, and dropping one would hand the caller
// a fresh full bucket — a rate-limit bypass. The TTL is zero there,
// so nothing is ever evicted.
func (r *Limiter) idleTTL() time.Duration {
	if r.RefillRate <= 0 {
		return 0
	}
	seconds := float64(r.Capacity) / r.RefillRate
	return time.Duration(seconds * float64(time.Second))
}

// sweepLocked drops the buckets that have been idle for longer than
// the idle window. Without it the registry grows forever: the
// calendar feed routes key the bucket on the token in a PUBLIC,
// unauthenticated URL, so a loop of requests to random token paths
// left one permanent bucket per request.
//
// The sweep runs at most once per idle window, so the cost is
// amortized: one pass over the registry per window, not one per
// request.
//
// The caller holds r.mu; the buckets' own mutexes are taken inside,
// always in the order r.mu then bucket.mu, so the sweep cannot
// deadlock against Allow.
func (r *Limiter) sweepLocked(now time.Time) {
	ttl := r.idleTTL()
	if ttl <= 0 {
		return
	}
	if !r.lastSweep.IsZero() && now.Sub(r.lastSweep) < ttl {
		return
	}
	r.lastSweep = now
	for key, b := range r.buckets {
		if now.Sub(b.lastUsed()) >= ttl {
			delete(r.buckets, key)
		}
	}
}

// MiddlewareWithKey is Middleware with a caller-supplied key function.
// Use it where the client IP is the wrong bucket: behind an ingress
// proxy every request arrives from the proxy's address, so a per-IP
// limit is one shared bucket that any single client can drain for
// everyone. A per-token or per-user key bounds each caller to itself.
func MiddlewareWithKey(limiter *Limiter, keyFunc func(*http.Request) string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := keyFunc(r)
		ok, retryAfter := limiter.Allow(key)
		if !ok {
			// Round up to whole seconds — Retry-After is in seconds
			// per RFC 9110 §10.2.3.
			secs := int(retryAfter.Seconds())
			if retryAfter > 0 && time.Duration(secs)*time.Second < retryAfter {
				secs++
			}
			if secs < 1 {
				secs = 1
			}
			w.Header().Set("Retry-After", strconv.Itoa(secs))
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte("Too Many Requests\n"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// MiddlewareFactoryWithKey is the chi-compatible middleware form: it
// takes the limiter and the key function at construction time and
// returns the (http.Handler) -> http.Handler shape chi.Use / chi.With
// expects.
func MiddlewareFactoryWithKey(limiter *Limiter, keyFunc func(*http.Request) string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return MiddlewareWithKey(limiter, keyFunc, next)
	}
}

// ClientKeyFromAddr derives a bucket key from a raw RemoteAddr
// string. Prefers the host portion so a forwarded chain with
// mismatched proxy hops can't widen the bucket by varying
// X-Forwarded-For values. When the address doesn't have a port
// (Unix socket, test fixtures, etc.) the raw value is returned —
// every test request then shares one bucket, which is the correct
// shape for asserting rate-limit behavior.
func ClientKeyFromAddr(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return remoteAddr
	}
	return host
}

// ClientKeyFromRequest derives the bucket key for a request, keyed on
// the client rather than on the socket peer.
//
// The app runs behind a TLS-terminating proxy (AUTH_SETUP.md), so
// every request arrives from the proxy's address: a per-peer limit is
// then one shared bucket that any single client can drain for
// everybody. When the proxy reports the client IP, that is the key;
// the peer address is the fallback for a direct connection.
//
// The forwarded headers are read from the RIGHT-most element of the
// list: a proxy appends the address it received the request from, so
// the right-most element is the one the proxy wrote and everything
// before it was supplied by the client.
//
// The headers are only read when the peer is a proxy the deployment
// trusts (see trustForwardedFrom). They are a claim, and the
// container's published port is reachable from the network: a client
// that connects directly and sends its own X-Forwarded-For would
// otherwise choose its own bucket, and the login limiter — the one
// that exists to stop a brute force against the OAuth flow — would
// be reset per request.
func ClientKeyFromRequest(r *http.Request) string {
	if r == nil {
		return ""
	}
	if trustForwardedFrom(r.RemoteAddr) {
		if ip := forwardedClientIP(r); ip != "" {
			return ip
		}
	}
	return ClientKeyFromAddr(r.RemoteAddr)
}

// TrustedProxyPeer reports whether a request from this peer may have
// its forwarded headers read.
//
// It is the rule the rate limiter buckets on, exported because the
// web layer needs the same answer: the origin the app builds the
// calendar subscription URLs from carries the member's feed token, so
// the host that decides where that token goes has to come from a
// proxy the operator trusts and not from the client.
//
// See trustForwardedFrom for the rule itself.
func TrustedProxyPeer(remoteAddr string) bool {
	return trustForwardedFrom(remoteAddr)
}

// trustForwardedFrom reports whether the forwarded headers of a
// request from this peer may be read.
//
// The rule:
//
//   - When TRUSTED_PROXY_CIDRS names the proxies, only those peers
//     may set the header. Everything else is a client.
//   - Otherwise a peer on the loopback or a private network is a
//     proxy on the same host or the same network — the deployment the
//     app documents. A public peer is a client that reached the app
//     directly, and its claim is ignored.
//
// The operator with a different setup names the proxies in
// TRUSTED_PROXY_CIDRS and the guessing stops.
func trustForwardedFrom(remoteAddr string) bool {
	parsed, err := netip.ParseAddr(ClientKeyFromAddr(remoteAddr))
	if err != nil {
		return false
	}
	ip := parsed.Unmap()

	prefixes := trustedProxyPrefixes()
	if len(prefixes) > 0 {
		for _, prefix := range prefixes {
			if prefix.Contains(ip) {
				return true
			}
		}
		return false
	}

	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
}

// trustedProxyPrefixes parses TRUSTED_PROXY_CIDRS.
//
// The value is a comma-separated list of CIDRs ("10.0.0.0/8,
// 172.17.0.1"). An entry that does not parse is skipped.
//
// The parse is cached against the raw value: the value is read on
// every request, and a test that changes it gets a fresh parse.
var (
	trustedProxyMu    sync.Mutex
	trustedProxyRaw   string
	trustedProxyCache []netip.Prefix
	trustedProxySet   bool
)

func trustedProxyPrefixes() []netip.Prefix {
	raw := strings.TrimSpace(os.Getenv("TRUSTED_PROXY_CIDRS"))

	trustedProxyMu.Lock()
	defer trustedProxyMu.Unlock()
	if trustedProxySet && raw == trustedProxyRaw {
		return trustedProxyCache
	}

	var prefixes []netip.Prefix
	for entry := range strings.SplitSeq(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(entry)
		if err != nil {
			slog.Warn("ratelimit: ignoring a TRUSTED_PROXY_CIDRS entry that does not parse", "entry", entry)
			continue
		}
		prefixes = append(prefixes, prefix)
	}

	trustedProxyRaw = raw
	trustedProxyCache = prefixes
	trustedProxySet = true
	return prefixes
}

// forwardedClientIP returns the client address the proxy reports: the
// right-most hop of X-Forwarded-For, or the `for=` parameter of the
// RFC 7239 Forwarded header.
//
// The right-most element is the one the proxy wrote: a proxy appends
// the address it received the request from, so every element before it
// came from the client. Reading the left-most element instead let a
// client mint a fresh rate-limit bucket per request — it sent a
// different X-Forwarded-For value every time, and each value was a
// different bucket.
func forwardedClientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		if ip := rightMostElement(xff); ip != "" {
			return ip
		}
	}
	return forwardedFor(r.Header.Get("Forwarded"))
}

// rightMostElement returns the last element of a comma-separated
// forwarded-header list, with the surrounding whitespace trimmed.
func rightMostElement(value string) string {
	if idx := strings.LastIndex(value, ","); idx >= 0 {
		value = value[idx+1:]
	}
	return strings.TrimSpace(value)
}

// forwardedFor returns the `for=` parameter of the right-most
// Forwarded header element ("for=192.0.2.43;proto=https"). It returns
// "" when the element carries none.
func forwardedFor(value string) string {
	last := rightMostElement(value)
	for part := range strings.SplitSeq(last, ";") {
		key, val, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(key), "for") {
			continue
		}
		return strings.Trim(strings.TrimSpace(val), `"`)
	}
	return ""
}
