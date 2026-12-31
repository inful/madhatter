package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/inful/madhatter/internal/errreport"
	"github.com/inful/madhatter/internal/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// probe issues a probe request against the assembled router and
// returns the recorder, so a test can read the status and the body.
func probe(t *testing.T, server *Server, path string) *httptest.ResponseRecorder {
	t.Helper()
	recorder := httptest.NewRecorder()
	server.router.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
	return recorder
}

// TestHealthEndpoints_AnswerWithoutASession pins that the two probes
// answer a caller with no credentials.
//
// The probes are the one caller that has no session, no bearer token
// and no CSRF token, and they are registered on the app's own router
// — above the web UI's mount, whose catch-all route would otherwise
// answer them with a page.
func TestHealthEndpoints_AnswerWithoutASession(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	liveness := probe(t, server, "/healthz")
	assert.Equal(t, http.StatusOK, liveness.Code)
	assert.Equal(t, "ok\n", liveness.Body.String())

	readiness := probe(t, server, "/readyz")
	assert.Equal(t, http.StatusOK, readiness.Code)
	assert.Equal(t, "ready\n", readiness.Body.String())
}

// TestReadyz_FailsWhenTheDatabaseIsUnreachable pins the difference
// between the two probes: a database that cannot answer takes the
// readiness probe down and leaves the liveness probe alone.
//
// The liveness probe failing would make the orchestrator restart a
// pod that a restart cannot fix — the database is a file on a volume.
func TestReadyz_FailsWhenTheDatabaseIsUnreachable(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	// Close the database under the running server: the readiness
	// question cannot be answered any more.
	require.NoError(t, server.db.Close())

	readiness := probe(t, server, "/readyz")
	assert.Equal(t, http.StatusServiceUnavailable, readiness.Code)
	assert.Equal(t, "not ready\n", readiness.Body.String())
	assert.NotContains(t, readiness.Body.String(), "closed",
		"the probe must not leak the internal error to an unauthenticated caller")

	liveness := probe(t, server, "/healthz")
	assert.Equal(t, http.StatusOK, liveness.Code,
		"the liveness probe must not depend on the database")
}

// TestReadyz_TheFailureIsNotReportedToTheTracker pins that a failing
// readiness probe stays out of the tracker.
//
// The middleware reports every 5xx, so without the exemption the
// tracker would get one event per probe tick — thirty a minute — for
// as long as the database is unreachable.
func TestReadyz_TheFailureIsNotReportedToTheTracker(t *testing.T) {
	tracker, dsn := testutil.NewFakeTracker(t)
	t.Setenv("SENTRY_DSN", dsn)
	require.NoError(t, errreport.Init())
	t.Cleanup(func() {
		// Leave the global SDK client pointing at a closed server for
		// the next test otherwise.
		t.Setenv("SENTRY_DSN", "")
		require.NoError(t, errreport.Init())
	})

	server, cleanup := setupTestServer(t)
	defer cleanup()
	require.NoError(t, server.db.Close())

	readiness := probe(t, server, "/readyz")
	require.Equal(t, http.StatusServiceUnavailable, readiness.Code)

	tracker.Flush()
	assert.Empty(t, tracker.Received(), "a failing readiness probe must not be reported")
}
