package ratelimit

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// alwaysOKHandler is a trivial handler that returns 200; the rate
// limit middleware must not alter this behavior.
var alwaysOKHandler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
})

// TestLimiter_AllowsUpToCapacity verifies a fresh limiter lets
// exactly `capacity` requests through before the first 429.
func TestLimiter_AllowsUpToCapacity(t *testing.T) {
	limiter := New(5, 0) // no refill — bucket empties after 5
	mw := MiddlewareWithKey(limiter, ClientKeyFromRequest, alwaysOKHandler)

	for i := range 5 {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/x", nil)
		req.RemoteAddr = "10.0.0.1:1234"
		rec := httptest.NewRecorder()
		mw.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code, "request %d should pass", i+1)
	}

	// 6th request — bucket is empty.
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/x", nil)
	req.RemoteAddr = "10.0.0.1:1234"
	rec := httptest.NewRecorder()
	mw.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusTooManyRequests, rec.Code,
		"6th request from the same IP must be rejected")
}

// TestLimiter_RetryAfterHeaderIsSet asserts the 429 response
// carries a numeric Retry-After (RFC 9110 §10.2.3).
func TestLimiter_RetryAfterHeaderIsSet(t *testing.T) {
	limiter := New(1, 0.1) // 1 token, refill 1 per 10s
	mw := MiddlewareWithKey(limiter, ClientKeyFromRequest, alwaysOKHandler)

	// First request consumes the initial token.
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/x", nil)
	req.RemoteAddr = "10.0.0.1:1234"
	mw.ServeHTTP(httptest.NewRecorder(), req)

	// Second request — bucket is empty.
	req = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/x", nil)
	req.RemoteAddr = "10.0.0.1:1234"
	rec := httptest.NewRecorder()
	mw.ServeHTTP(rec, req)

	require.Equal(t, http.StatusTooManyRequests, rec.Code)
	retryAfter := rec.Header().Get("Retry-After")
	assert.NotEmpty(t, retryAfter, "Retry-After header must be set")
	secs, err := strconv.Atoi(retryAfter)
	require.NoError(t, err, "Retry-After must be an integer second count")
	assert.GreaterOrEqual(t, secs, 1, "Retry-After must round up to at least 1s")
	assert.LessOrEqual(t, secs, 60, "Retry-After should be reasonable (1s-60s for slow refills)")
}

// TestLimiter_DifferentIPsAreIndependent asserts each IP has its
// own bucket; rate-limiting one client must not affect another.
func TestLimiter_DifferentIPsAreIndependent(t *testing.T) {
	limiter := New(1, 0)
	mw := MiddlewareWithKey(limiter, ClientKeyFromRequest, alwaysOKHandler)

	for _, ip := range []string{"10.0.0.1:1234", "10.0.0.2:1234", "10.0.0.3:1234"} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/x", nil)
		req.RemoteAddr = ip
		rec := httptest.NewRecorder()
		mw.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code, "first request from %s must pass", ip)
	}
}

// TestLimiter_RefillRestoresCapacity asserts a slowly-refilling
// bucket lets through additional requests after the wait.
func TestLimiter_RefillRestoresCapacity(t *testing.T) {
	// 1 token, refill 1000 per second — effectively 1ms per token.
	limiter := New(1, 1000)
	mw := MiddlewareWithKey(limiter, ClientKeyFromRequest, alwaysOKHandler)

	// Consume the initial token.
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/x", nil)
	req.RemoteAddr = "10.0.0.1:1234"
	mw.ServeHTTP(httptest.NewRecorder(), req)

	// Second request rejected.
	req = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/x", nil)
	req.RemoteAddr = "10.0.0.1:1234"
	rec := httptest.NewRecorder()
	mw.ServeHTTP(rec, req)
	require.Equal(t, http.StatusTooManyRequests, rec.Code)

	// Wait long enough for the bucket to refill one token.
	time.Sleep(50 * time.Millisecond)

	// Third request passes.
	req = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/x", nil)
	req.RemoteAddr = "10.0.0.1:1234"
	rec = httptest.NewRecorder()
	mw.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code, "bucket should have refilled")
}

// TestLimiter_PassesThroughHandler verifies the middleware
// forwards successfully to the wrapped handler.
func TestLimiter_PassesThroughHandler(t *testing.T) {
	limiter := New(10, 0)
	mw := MiddlewareWithKey(limiter, ClientKeyFromRequest, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Handler", "yes")
		w.WriteHeader(http.StatusTeapot)
	}))

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/x", nil)
	req.RemoteAddr = "10.0.0.1:1234"
	rec := httptest.NewRecorder()
	mw.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusTeapot, rec.Code)
	assert.Equal(t, "yes", rec.Header().Get("X-Handler"))
}

// TestLimiter_429ResponseBodyIsPlainText asserts the rejection
// payload is a short, machine-readable string rather than HTML.
func TestLimiter_429ResponseBodyIsPlainText(t *testing.T) {
	limiter := New(1, 0)
	mw := MiddlewareWithKey(limiter, ClientKeyFromRequest, alwaysOKHandler)

	// Consume the token.
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/x", nil)
	req.RemoteAddr = "10.0.0.1:1234"
	mw.ServeHTTP(httptest.NewRecorder(), req)

	// Second request — 429.
	req = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/x", nil)
	req.RemoteAddr = "10.0.0.1:1234"
	rec := httptest.NewRecorder()
	mw.ServeHTTP(rec, req)

	require.Equal(t, http.StatusTooManyRequests, rec.Code)
	ct := rec.Header().Get("Content-Type")
	assert.Contains(t, ct, "text/plain")
	assert.NotEmpty(t, rec.Body.String())
}

// TestTokenBucket_RefillIsContinuous covers the lazy-refill math:
// after `elapsed` seconds, the bucket holds (elapsed * refillRate)
// extra tokens, capped at capacity.
func TestTokenBucket_RefillIsContinuous(t *testing.T) {
	b := NewTokenBucket(10, 2) // 10 tokens, +2/s
	// Drain it.
	for range 10 {
		ok, _ := b.Allow()
		require.True(t, ok)
	}
	ok, _ := b.Allow()
	require.False(t, ok, "11th request must be denied")

	// Wait 1s — at 2 tokens/s refill the bucket is back to 2
	// (capped at 10).
	time.Sleep(1100 * time.Millisecond)
	ok, _ = b.Allow()
	require.True(t, ok, "1s of refill must restore at least one token")
	ok, _ = b.Allow()
	require.True(t, ok)
	ok, _ = b.Allow()
	require.False(t, ok, "after consuming 2 refilled tokens, the 3rd must be denied")
}

// TestLimiter_EvictsIdleBuckets pins that the bucket registry does
// not grow without bound. The calendar feed routes key the bucket on
// the token in a PUBLIC, unauthenticated URL, so a loop of requests to
// random token paths used to leave one permanent bucket per request.
//
// The clock is the synctest fake clock: the wait for the idle window
// costs no wall-clock time.
func TestLimiter_EvictsIdleBuckets(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// A bucket refills to capacity after 30s, so a bucket that
		// has been idle that long is full again and may go.
		limiter := New(30, 1.0)

		for i := range 1000 {
			limiter.Allow("cold-" + strconv.Itoa(i))
		}
		require.Equal(t, 1000, limiter.bucketCount(), "the flood must be registered before the sweep")

		// Wait out the idle window.
		time.Sleep(31 * time.Second)

		// The next request triggers the sweep.
		limiter.Allow("fresh")

		assert.Less(t, limiter.bucketCount(), 10,
			"the idle buckets must be reclaimed — the registry may not grow without bound")
	})
}

// TestLimiter_KeepsBucketsThatAreStillInUse pins the other half of
// the contract: a key that is still in use keeps its bucket, so the
// sweep cannot hand a hot caller a fresh allowance.
func TestLimiter_KeepsBucketsThatAreStillInUse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limiter := New(30, 1.0)

		for i := range 1000 {
			limiter.Allow("cold-" + strconv.Itoa(i))
		}

		// The busy key is used shortly before the sweep runs, so it
		// is not idle for a full window.
		time.Sleep(20 * time.Second)
		limiter.Allow("busy")

		time.Sleep(15 * time.Second)
		limiter.Allow("fresh") // triggers the sweep

		assert.True(t, limiter.hasBucket("busy"),
			"a key that is still in use must keep its bucket")
		assert.False(t, limiter.hasBucket("cold-0"),
			"an idle bucket must be reclaimed")
	})
}

// TestLimiter_NeverEvictsWhenThereIsNoRefill pins the rate-limit
// bypass guard: a limiter without a refill has buckets that stay
// empty forever, so dropping one would hand the caller a fresh full
// bucket. Nothing may be evicted there.
func TestLimiter_NeverEvictsWhenThereIsNoRefill(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limiter := New(1, 0) // no refill

		for i := range 100 {
			limiter.Allow("cold-" + strconv.Itoa(i))
		}
		require.Equal(t, 100, limiter.bucketCount())

		time.Sleep(10 * time.Minute)
		limiter.Allow("fresh")

		assert.Equal(t, 101, limiter.bucketCount(),
			"a limiter without a refill must not evict anything")
	})
}

// TestLimiter_RequestHoldsTheRegistryLockWhileItConsumes pins the
// lock discipline that closes the race between the sweep and the
// token consumption.
//
// Allow looked the bucket up, released the registry lock and only
// then consumed the token. The sweep reads a bucket's idle clock
// under the bucket's own mutex, so it drops a bucket that no request
// is inside — but a request between the lookup and the consumption
// is inside neither: it holds no lock at all. A sweep that takes
// the bucket's mutex in that window drops the bucket, the request
// consumes its token from an orphaned bucket, and the next request
// for that key starts from a fresh, full one: the caller gets a
// second full allowance. On the public calendar feed routes that is
// 30 extra unauthenticated renders per token per idle window.
//
// The token is consumed while the registry lock is held now, so no
// sweep can run between the lookup and the consumption.
//
// The window itself is a few instructions wide, so the test pins the
// property that closes it: the request holds the registry lock while
// it waits for the bucket's mutex.
func TestLimiter_RequestHoldsTheRegistryLockWhileItConsumes(t *testing.T) {
	limiter := New(1, 10)

	ok, _ := limiter.Allow("k")
	require.True(t, ok)

	// The bucket's own mutex holds the request right before it
	// consumes its token.
	b := limiter.buckets["k"]
	b.mu.Lock()

	requested := make(chan struct{})
	go func() {
		defer close(requested)
		limiter.Allow("k")
	}()
	defer func() {
		b.mu.Unlock()
		<-requested
	}()

	// The request takes the registry lock at the start of its Allow
	// and gives it back only when it has consumed its token. Wait
	// for it to hold the lock.
	deadline := time.Now().Add(200 * time.Millisecond)
	held := false
	for time.Now().Before(deadline) {
		if limiter.mu.TryLock() {
			limiter.mu.Unlock()
			time.Sleep(time.Millisecond)
			continue
		}
		held = true
		break
	}
	require.True(t, held,
		"the request must hold the registry lock while it consumes its token")

	// And it must keep holding it: a request that gives the lock
	// back before it consumes its token lets a sweep drop the
	// bucket it is about to consume from.
	time.Sleep(20 * time.Millisecond)
	if limiter.mu.TryLock() {
		limiter.mu.Unlock()
		t.Fatal("the request released the registry lock before it consumed its token")
	}
}

// bucketCount returns how many buckets the registry holds.
func (l *Limiter) bucketCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.buckets)
}

// hasBucket reports whether the registry still holds a bucket for the
// given key.
func (l *Limiter) hasBucket(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, ok := l.buckets[key]
	return ok
}

// TestClientKeyFromRequest_StripsPort asserts the bucket key uses the
// host portion of RemoteAddr only.
func TestClientKeyFromRequest_StripsPort(t *testing.T) {
	r1 := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	r1.RemoteAddr = "192.0.2.1:55555"
	r2 := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	r2.RemoteAddr = "192.0.2.1:99999"

	assert.Equal(t, ClientKeyFromRequest(r1), ClientKeyFromRequest(r2),
		"requests from the same IP on different ports must share a bucket")
}

// TestClientKeyFromRequest_UsesTheForwardedClientIP pins the proxy
// rule: the app runs behind a TLS-terminating proxy, so every request
// arrives from the proxy's address. The bucket must key on the client
// the proxy reports, or one client drains the whole team's allowance.
func TestClientKeyFromRequest_UsesTheForwardedClientIP(t *testing.T) {
	r1 := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	r1.RemoteAddr = "10.0.0.1:1234" // the proxy
	r1.Header.Set("X-Forwarded-For", "203.0.113.9")

	r2 := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	r2.RemoteAddr = "10.0.0.1:1234" // the same proxy
	r2.Header.Set("X-Forwarded-For", "203.0.113.10")

	assert.Equal(t, "203.0.113.9", ClientKeyFromRequest(r1))
	assert.NotEqual(t, ClientKeyFromRequest(r1), ClientKeyFromRequest(r2),
		"two clients behind one proxy must not share a bucket")
}

// TestClientKeyFromRequest_ReadsTheForwardedHeader pins the RFC 7239
// header too: a proxy may report the client in either header.
func TestClientKeyFromRequest_ReadsTheForwardedHeader(t *testing.T) {
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	r.RemoteAddr = "10.0.0.1:1234"
	r.Header.Set("Forwarded", "for=203.0.113.9;proto=https")

	assert.Equal(t, "203.0.113.9", ClientKeyFromRequest(r))
}

// TestClientKeyFromRequest_FallsBackToThePeerAddress pins the direct
// connection: with no proxy in front there is no forwarded header, so
// the peer address is the key.
func TestClientKeyFromRequest_FallsBackToThePeerAddress(t *testing.T) {
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	r.RemoteAddr = "192.0.2.1:55555"

	assert.Equal(t, "192.0.2.1", ClientKeyFromRequest(r))
}

// TestLimiter_ForwardedClientsGetTheirOwnBucket is the end-to-end
// shape of the fix: behind the proxy, one client's burst must not
// lock out the others.
func TestLimiter_ForwardedClientsGetTheirOwnBucket(t *testing.T) {
	limiter := New(2, 0) // no refill — the bucket empties after 2
	mw := MiddlewareWithKey(limiter, ClientKeyFromRequest, alwaysOKHandler)

	request := func(client string) int {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/x", nil)
		req.RemoteAddr = "10.0.0.1:1234" // the proxy
		req.Header.Set("X-Forwarded-For", client)
		rec := httptest.NewRecorder()
		mw.ServeHTTP(rec, req)
		return rec.Code
	}

	assert.Equal(t, http.StatusOK, request("203.0.113.9"))
	assert.Equal(t, http.StatusOK, request("203.0.113.9"))
	assert.Equal(t, http.StatusTooManyRequests, request("203.0.113.9"),
		"the third request from the same client must be refused")
	assert.Equal(t, http.StatusOK, request("203.0.113.10"),
		"another client behind the same proxy has its own bucket")
}
