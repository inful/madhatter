package holiday

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestParseICalContent_YearlyLeapDayIsNotOnMarchFirst pins that a
// yearly 29 February holiday stays in February.
//
// Go's time.Date moves 29 February to 1 March in a year that is not a
// leap year, so the store got holidays on 1 March and none in
// February: the rota skipped a working day and handed out duty on the
// real holiday.
func TestParseICalContent_YearlyLeapDayIsNotOnMarchFirst(t *testing.T) {
	content := `BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//Test//EN
BEGIN:VEVENT
SUMMARY:Leap Day
DTSTART;VALUE=DATE:20240229
RRULE:FREQ=YEARLY
END:VEVENT
END:VCALENDAR`

	holidays, err := ParseICalContent(content)
	require.NoError(t, err)
	require.NotEmpty(t, holidays)

	for _, h := range holidays {
		day, parseErr := time.Parse("2006-01-02", h.Date)
		require.NoError(t, parseErr)
		assert.NotEqual(t, time.March, day.Month(),
			"a 29 February holiday must not land on 1 March: %s", h.Date)
		assert.Equal(t, time.February, day.Month(),
			"the holiday must stay in February: %s", h.Date)
	}
}
