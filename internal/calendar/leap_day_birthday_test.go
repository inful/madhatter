package calendar

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestICalGenerator_AddBirthday_LeapDayIsNotOnMarchFirst pins that a
// 29 February birthday stays in February.
//
// Go's time.Date moves 29 February to 1 March in a year that is not a
// leap year, so the feed put the cake on the wrong day — while the
// dashboard, which has the rule, said 28 February.
func TestICalGenerator_AddBirthday_LeapDayIsNotOnMarchFirst(t *testing.T) {
	generator := NewICalGenerator()

	born := time.Date(2000, time.February, 29, 0, 0, 0, 0, time.UTC)
	require.NoError(t, generator.AddBirthday("member-alice", "Alice", born))

	icalStr, err := generator.Serialize()
	require.NoError(t, err)

	year := time.Now().UTC().Format("2006")
	assert.NotContains(t, icalStr, "DTSTART;VALUE=DATE:"+year+"0301",
		"a 29 February birthday must not land on 1 March")
	assert.Contains(t, icalStr, "DTSTART;VALUE=DATE:"+year+"0228",
		"the birthday must sit on 28 February when the year is not a leap year")
}
