package api

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// shutdownReadTimeout is the header timeout of the test's server.
const shutdownReadTimeout = 5 * time.Second

// TestShutdown_StopsTheListenerBeforeTheBackgroundTasks pins that the
// background tasks keep running while the server drains.
//
// The order was the other way round: the cleanup -- the settlement,
// the outbox worker -- was cancelled first, so a settlement in flight
// was abandoned while the server was still accepting requests, and the
// orchestrator's grace period could expire before Shutdown's own
// 30-second timeout even started.
//
// The test uses a real listener and a real request: the shutdown has
// to be observed while a request is in flight, and that cannot be
// faked with a recorder.
func TestShutdown_StopsTheListenerBeforeTheBackgroundTasks(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	// The background tasks run under the cleanup context.
	taskCtx, cancelTasks := context.WithCancel(context.Background())
	server.cleanupCtx = taskCtx
	server.cleanupCancel = cancelTasks

	release := make(chan struct{})
	started := make(chan struct{})
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			close(started)
			<-release
			w.WriteHeader(http.StatusOK)
		}),
		ReadHeaderTimeout: shutdownReadTimeout,
	}

	listener, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)

	serveDone := make(chan error, 1)
	go func() {
		serveDone <- srv.Serve(listener)
	}()

	// A request is in flight when the shutdown starts.
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://"+listener.Addr().String()+"/", nil)
	require.NoError(t, err)
	go func() {
		resp, reqErr := http.DefaultClient.Do(req)
		if reqErr == nil {
			_ = resp.Body.Close()
		}
	}()
	<-started

	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		server.shutdownServer(context.Background(), srv)
	}()

	// The listener closes as the shutdown starts, before the requests
	// in flight are finished.
	select {
	case serveErr := <-serveDone:
		require.ErrorIs(t, serveErr, http.ErrServerClosed)
	case <-time.After(10 * time.Second):
		t.Fatal("the server did not start shutting down")
	}

	// The background tasks must still be running: they are stopped
	// after the server has drained, not before.
	select {
	case <-server.cleanupCtx.Done():
		t.Fatal("the background tasks stopped before the server had drained")
	default:
	}

	close(release)

	select {
	case <-shutdownDone:
	case <-time.After(10 * time.Second):
		t.Fatal("the shutdown did not finish")
	}

	select {
	case <-server.cleanupCtx.Done():
	default:
		t.Fatal("the background tasks must stop when the shutdown is over")
	}
}
