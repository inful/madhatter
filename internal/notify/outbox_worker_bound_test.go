package notify

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestWorker_RememberUnmarkedIsBounded pins that the set of
// delivered-but-unmarked rows does not grow for ever.
//
// The set is what stops a message from being sent a second time when
// the bookkeeping write failed. A database that keeps refusing the
// write left every delivered row in it — the one map in the app with
// no bound. The set is emptied when it grows past the bound: a
// forgotten id costs one duplicate mail, which is cheaper than the
// process's memory.
func TestWorker_RememberUnmarkedIsBounded(t *testing.T) {
	w := &Worker{unmarked: map[string]bool{}}

	for i := range maxUnmarkedEntries * 3 {
		w.rememberUnmarked(fmt.Sprintf("row-%d", i))
	}

	assert.LessOrEqual(t, len(w.unmarked), maxUnmarkedEntries,
		"the set must stay bounded")
}

// TestWorker_RememberUnmarkedKeepsTheRecentRows pins that the set
// still does its job: a row that was delivered and not marked is
// remembered, so the message is not sent again.
func TestWorker_RememberUnmarkedKeepsTheRecentRows(t *testing.T) {
	w := &Worker{unmarked: map[string]bool{}}

	w.rememberUnmarked("row-1")

	assert.True(t, w.wasDelivered("row-1"),
		"a delivered row must be remembered so it is not sent again")
}
