package database

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAtHomeMemberIDs pins the one rule the app uses to answer "who is
// working from home on this day".
//
// Two things put a member at home: an approved WFH row for that date,
// and a contractual recurring weekday that covers it — the member is
// at home on their contracted day whether or not the materialiser has
// written the row yet. An explicit decision for that day (a
// withdrawal, a denial, a cancellation) wins over the contractual day:
// the member said they are coming in.
//
// Every surface that answers the question goes through this rule — the
// dashboard, the API, the leave guidance, the planning board and the
// calendar feed — so they cannot disagree about the same day.
func TestAtHomeMemberIDs(t *testing.T) {
	monday := time.Date(2026, 1, 19, 0, 0, 0, 0, time.UTC)
	require.Equal(t, time.Monday, monday.Weekday())

	contractual := TeamMember{ID: "m1", Name: "Alice", RecurringWFHMonday: true}
	colleague := TeamMember{ID: "m2", Name: "Bob"}
	members := []TeamMember{contractual, colleague}

	cases := []struct {
		name    string
		rows    []WFHRequest
		onLeave map[string]struct{}
		want    []string
	}{
		{
			name: "a contractual day is at home before the row exists",
			want: []string{"m1"},
		},
		{
			name: "an approved row puts a member at home",
			rows: []WFHRequest{{MemberID: "m2", Date: "2026-01-19", Status: WFHStatusApproved}},
			want: []string{"m1", "m2"},
		},
		{
			// The explicit decision wins: the member withdrew the
			// recurring day, so they are coming in.
			name: "a withdrawn row beats the contractual day",
			rows: []WFHRequest{{MemberID: "m1", Date: "2026-01-19", Status: WFHStatusWithdrawn}},
			want: nil,
		},
		{
			name: "a denied row beats the contractual day",
			rows: []WFHRequest{{MemberID: "m1", Date: "2026-01-19", Status: WFHStatusDenied}},
			want: nil,
		},
		{
			name: "a row for another day does not count",
			rows: []WFHRequest{{MemberID: "m1", Date: "2026-01-20", Status: WFHStatusWithdrawn}},
			want: []string{"m1"},
		},
		{
			name:    "a member on leave is not at home — they are away",
			onLeave: map[string]struct{}{"m1": {}},
			want:    nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			atHome := AtHomeMemberIDs(members, "2026-01-19", tc.rows, tc.onLeave)

			assert.Len(t, atHome, len(tc.want))
			for _, id := range tc.want {
				assert.Contains(t, atHome, id)
			}
		})
	}
}
