package web

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/inful/madhatter/internal/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLoadDashboardData_BirthdayBlast_IntegrationFlow is the
// regression test for the confetti-blast-doesn't-fire bug
// (issue: blast never fires for the birthday kid). Existing
// tests call renderDashboardForTest with a hand-built data map
// that bypasses loadTodayContext, OR call funEffectsFor directly,
// OR test loadDashboardData with no birthday member — none of
// them exercise the integrated data flow with a birthday.
//
// The bug: data["UpcomingBirthdays"] was populated AFTER
// loadTodayContext ran, so hasBirthdayToday(data) always
// returned false at the point funEffectsFor was called. The
// birthday banner rendered correctly because the template reads
// UpcomingBirthdays directly, but the data-birthday-confetti
// attribute was always false.
//
// This test pins the integration: loadDashboardData with a
// member whose birthday is today, on a business day, must set
// FunEffectsBirthday=true so the JS recipe fires.
//
// The probe uses today's MM-DD so the test is independent of
// the wall clock. loadDashboardData uses time.Now() for its
// "now" so the assertion holds for any test run date.
func TestLoadDashboardData_BirthdayBlast_IntegrationFlow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db, h, cleanup := setupDashboardTestDB(t)
		t.Cleanup(cleanup)

		// setupDashboardTestDB builds the Handler via a literal
		// so the fun-effects gates are Go zero values (false).
		// This test exercises the birthday-blast gate specifically,
		// so flip it on — the test pins the data flow, not the
		// env-var resolution (handler_fun_effects_test.go covers
		// that separately).
		h.birthdayConfettiEnabled = true

		ctx := context.Background()

		// A Monday, so the blast gate does not short-circuit on a
		// weekend, and the test no longer depends on the day it runs
		// on. The instant is in the local zone, which is the clock the
		// dashboard reads.
		testutil.PinClock(t, time.Date(2026, 3, 2, 9, 0, 0, 0, time.Local))

		// The birthdate is today's MM-DD, read off the same clock.
		now := time.Now()
		bday := time.Date(1990, now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		_, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", &bday)
		require.NoError(t, err)

		data := map[string]any{}
		members, err := db.GetActiveTeamMembers(ctx)
		require.NoError(t, err)
		h.loadDashboardData(ctx, data, members)

		assert.True(t, data["FunEffectsBirthday"].(bool),
			"FunEffectsBirthday must be true on a birthday-today business day; got %v (UpcomingBirthdays=%v)",
			data["FunEffectsBirthday"], data["UpcomingBirthdays"])
	})
}
