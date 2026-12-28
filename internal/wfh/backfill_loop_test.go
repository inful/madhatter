package wfh

import (
	"context"
	"testing"
	"time"
)

// TestBackfillCoPresenceWindow_StopsWhenTheContextIsCancelled pins
// that the co-presence backfill stops.
//
// The pass walks the last few working days and writes the pairs for
// each. It counts the days it has written and stops at seven, but
// the error paths do not count a day: a failing query used to leave
// the walk going, one failing query per calendar day, for ever.
//
// The context is the trigger that matters. The scheduler cancels the
// settlement's context and then waits for the goroutine: a backfill
// that kept walking on a cancelled context would spin until the
// process was killed, so the shutdown would never finish.
func TestBackfillCoPresenceWindow_StopsWhenTheContextIsCancelled(t *testing.T) {
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	cfg := pickerTestConfig()
	svc := NewService(db, cfg)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	done := make(chan struct{})
	go func() {
		defer close(done)
		svc.backfillCoPresenceWindow(ctx)
	}()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the co-presence backfill did not stop when the context was cancelled")
	}
}
