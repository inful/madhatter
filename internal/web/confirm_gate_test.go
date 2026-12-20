package web

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestConfirmGateIsWiredUp pins the mechanism the confirmation gate
// depends on.
//
// The gate is `data-confirm` on a form, honored by a delegated
// submit listener in common.js. A test that only reads the templates
// cannot see the listener go missing: the page would still carry the
// attribute, the form would still POST, and every destructive action
// in the app would proceed with no prompt — silently, and with no
// error anywhere.
func TestConfirmGateIsWiredUp(t *testing.T) {
	script, err := os.ReadFile(filepath.Join("assets", "js", "common.js"))
	require.NoError(t, err)
	body := string(script)

	assert.Contains(t, body, "addEventListener('submit'",
		"the confirmation gate must listen for the submit event")
	assert.Contains(t, body, "dataset.confirm",
		"the confirmation gate must read the data-confirm attribute")
	assert.Contains(t, body, "preventDefault",
		"canceling the confirmation must stop the form from POSTing")
}

// TestEveryDestructiveActionIsConfirmed walks the templates that
// carry a destructive form and checks each one has the gate.
//
// The set of destructive actions is spelled out rather than
// discovered: a template that grows a new destructive form is a
// change someone should look at, and the test naming it is the
// reminder.
func TestEveryDestructiveActionIsConfirmed(t *testing.T) {
	cases := []struct {
		file   string
		action string
	}{
		{"schedule_generate.html", "/schedule/generate"},
		{"team.html", "/team/users/{{.ID}}/deny"},
		{"calendar_subscriptions.html", "/calendar/subscriptions/cleanup"},
		{"leave_management.html", "/leave/{{.Leave.ID}}/delete"},
		{"wfh_list.html", "/wfh/{{.ID}}/withdraw"},
		{"wfh_manage.html", "/admin/wfh/{{.ID}}/unmark"},
		{"wfh_purge.html", "/admin/wfh/purge"},
		{"swaps.html", "/swaps/{{.ID}}/delete"},
	}

	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			body, err := os.ReadFile(filepath.Join("templates", tc.file))
			require.NoError(t, err)

			formTag := regexp.MustCompile(`(?s)<form[^>]*action="` + regexp.QuoteMeta(tc.action) + `"[^>]*>`)
			tag := formTag.FindString(string(body))
			require.NotEmpty(t, tag,
				"%s: no form posts to %s", tc.file, tc.action)

			assert.Contains(t, tag, "data-confirm=",
				"%s: the form posting to %s must ask for confirmation", tc.file, tc.action)
		})
	}
}
