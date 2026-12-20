package dates

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// TestIsWeekend pins the weekend rule the whole app shares: the rota,
// the WFH rules, the dashboard, the leave guidance and the holiday
// calendar must all agree on which days carry no duty.
func TestIsWeekend(t *testing.T) {
	tests := []struct {
		name string
		date time.Time
		want bool
	}{
		{"Monday", time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC), false},
		{"Tuesday", time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC), false},
		{"Friday", time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC), false},
		{"Saturday", time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC), true},
		{"Sunday", time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC), true},
		{"NextMonday", time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC), false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, IsWeekend(tt.date))
		})
	}
}
