package testutil

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/getsentry/sentry-go"
)

// flushTimeout bounds how long the SDK's transport may take to deliver
// what it has queued.
const flushTimeout = 2 * time.Second

// FakeTracker is a stand-in for a Sentry ingest endpoint. It records
// every envelope posted to it, so a test can assert on what the SDK
// actually sent — not on an internal call count.
//
// It lives here because the error tracker's own tests and the tests of
// the workers that report to it need the same thing, and a package's
// test files cannot share code except through a helper package.
type FakeTracker struct {
	server *httptest.Server

	mu        sync.Mutex
	envelopes []string
}

// NewFakeTracker starts a fake tracker and returns it with the DSN
// that points the SDK at it.
func NewFakeTracker(t *testing.T) (*FakeTracker, string) {
	t.Helper()

	tracker, dsn := NewFakeTrackerServer()
	t.Cleanup(tracker.server.Close)
	return tracker, dsn
}

// NewFakeTrackerServer starts a fake tracker without a test to hang
// its cleanup on. The caller closes it. It exists for the callers
// that start the tracker outside a test — the e2e harness, which
// starts one in TestMain and points the app under test at it.
func NewFakeTrackerServer() (*FakeTracker, string) {
	tracker := &FakeTracker{}
	tracker.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		tracker.mu.Lock()
		tracker.envelopes = append(tracker.envelopes, string(body))
		tracker.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))

	dsn := fmt.Sprintf("http://abc123@%s/1", strings.TrimPrefix(tracker.server.URL, "http://"))
	return tracker, dsn
}

// Close shuts the fake tracker down. The callers that use the
// testing.T cleanup do not need it; the ones that start the tracker
// outside a test do.
func (t *FakeTracker) Close() {
	t.server.Close()
}

// Received returns the envelopes the tracker has seen so far.
func (t *FakeTracker) Received() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.envelopes...)
}

// Flush waits for the SDK's transport to deliver what it has queued.
func (t *FakeTracker) Flush() {
	sentry.Flush(flushTimeout)
}
