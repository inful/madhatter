package calendar

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestICalGenerator_AddSignificantDate_TwoItemsWithTheSameTextKeep
// TheirOwnUID pins that two significant dates with the same text on
// the same day are two events.
//
// The UID was built from the date and the event's text, so two items
// the operator wrote with the same words shared a UID. A calendar
// client keeps one event per UID: one of the two dates the operator
// must not miss was simply not in the feed.
func TestICalGenerator_AddSignificantDate_TwoItemsWithTheSameTextKeepTheirOwnUID(t *testing.T) {
	generator := NewICalGenerator()

	date := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	require.NoError(t, generator.AddSignificantDate("item-1", "Deadline", "Propose your leave", date))
	require.NoError(t, generator.AddSignificantDate("item-2", "Deadline", "Propose your leave", date))

	icalStr, err := generator.Serialize()
	require.NoError(t, err)

	uids := make(map[string]struct{})
	for line := range strings.SplitSeq(icalStr, "\n") {
		if uid, ok := strings.CutPrefix(line, "UID:"); ok {
			uids[uid] = struct{}{}
		}
	}
	assert.Len(t, uids, 2,
		"two items with the same text on the same day must have their own UID")
	assert.Equal(t, 2, strings.Count(icalStr, "BEGIN:VEVENT"),
		"both dates must be in the feed")
}
