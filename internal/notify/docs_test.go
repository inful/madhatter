package notify

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// readRepoFile reads a file from the repository root. The doc
// assertions live next to the code they describe, so a doc that drifts
// away from the code fails the build.
func readRepoFile(t *testing.T, rel string) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
	//nolint:gosec // G304: the path is a literal from this test, joined to the repository root.
	content, err := os.ReadFile(filepath.Join(root, rel))
	require.NoError(t, err)
	return string(content)
}

// docLine returns the first line of the document that contains the
// needle, so a table row can be asserted on its own.
func docLine(t *testing.T, doc, needle string) string {
	t.Helper()
	for line := range strings.SplitSeq(doc, "\n") {
		if strings.Contains(line, needle) {
			return line
		}
	}
	t.Fatalf("no line containing %q in the document", needle)
	return ""
}

// docSection returns the part of the document between the heading and
// the next one, so a claim can be asserted on the section that owns it.
func docSection(t *testing.T, doc, heading string) string {
	t.Helper()
	start := strings.Index(doc, heading)
	require.NotEqual(t, -1, start, "no %q section in the document", heading)
	rest := doc[start+len(heading):]
	if end, _, found := strings.Cut(rest, "\n## "); found {
		return end
	}
	return rest
}

// TestDocs_SMTPIdentityDoesNotDefaultToTheUsername pins the one env
// var whose documented default was wrong.
//
// The doc said the identity "defaults to the username". The code
// passes the identity VERBATIM: the fallback broke the SMTP provider
// (every send failed with 535 5.7.8), so it was removed. An operator
// who followed the doc set NOTIFY_SMTP_IDENTITY to their address and
// every send failed authentication.
func TestDocs_SMTPIdentityDoesNotDefaultToTheUsername(t *testing.T) {
	doc := readRepoFile(t, "docs/NOTIFICATIONS.md")
	row := docLine(t, doc, "NOTIFY_SMTP_IDENTITY")

	assert.NotContains(t, row, "defaults to the username",
		"the identity is passed verbatim; the username fallback was removed")
	assert.Contains(t, row, "verbatim",
		"the doc must say what the code does with the identity")

	// The Go struct comment repeated the same wrong claim.
	source := readRepoFile(t, "internal/notify/config.go")
	assert.NotContains(t, source, "empty defaults to User",
		"the struct comment must not claim a fallback the code does not have")
}

// TestDocs_ReadmeListsTheSMTPVariables pins the README's env table
// against the variables the email channel reads. The AGENTS.md
// documentation rule says every env var appears in the README table;
// three were only in docs/NOTIFICATIONS.md.
func TestDocs_ReadmeListsTheSMTPVariables(t *testing.T) {
	readme := readRepoFile(t, "README.md")
	section := docSection(t, readme, "#### Notifications")

	for _, envVar := range []string{"NOTIFY_SMTP_USER", "NOTIFY_SMTP_PASSWORD", "NOTIFY_SMTP_IDENTITY"} {
		assert.Contains(t, section, envVar,
			"the README env table must list "+envVar)
	}
}

// TestDocs_WFHSwapAcceptNotifiesBothSides pins the recipients of the
// WFH-swap events. The doc said the acceptance goes to the requester;
// the code emails the requester AND the target, and each side also
// gets a WFH state-change email — four emails, not one.
func TestDocs_WFHSwapAcceptNotifiesBothSides(t *testing.T) {
	doc := readRepoFile(t, "docs/NOTIFICATIONS.md")
	row := docLine(t, doc, "WFH swap accepted")

	assert.Contains(t, row, "requester", "the requester is notified")
	assert.Contains(t, row, "target", "the target is notified too")
}

// TestDocs_PendingApprovalSkipsAdminsWithoutATeamRow pins the
// recipients of the pending-sign-up event. The doc said "every active
// admin"; the resolver looks the recipient up in team_members, so an
// admin account with no team_members row is never told.
func TestDocs_PendingApprovalSkipsAdminsWithoutATeamRow(t *testing.T) {
	doc := readRepoFile(t, "docs/NOTIFICATIONS.md")
	row := docLine(t, doc, "New user pending approval")

	assert.NotContains(t, row, "every active admin |",
		"the recipient is resolved through team_members, so not every admin is told")
	assert.Contains(t, row, "team member",
		"the doc must say who actually receives the event")
}

// TestDocs_AssignedWFH_SwapCostsTheTargetQuota pins what a swap costs
// the person who ends up with the day. The doc said "the quota is
// preserved either way"; the code counts a swap-origin row as a
// voluntary WFH day for the target, so the day comes out of THEIR
// quota.
func TestDocs_AssignedWFH_SwapCostsTheTargetQuota(t *testing.T) {
	doc := readRepoFile(t, "docs/ASSIGNED_WFH.md")
	section := docSection(t, doc, "### As a regular team member")

	assert.NotContains(t, section, "The quota is preserved either way",
		"a swap day is a voluntary WFH day for the target")
	assert.Contains(t, section, "voluntary quota",
		"the doc must say what the swap costs")
}

// TestDocs_AssignedWFH_CoPresenceCohortIsCapped pins the cohort the
// co-presence score is measured against. The code truncates the
// cohort to three people and scores against those three; the code
// comments claimed the picker "falls back to the sentinel" (no score)
// when the cohort is larger.
func TestDocs_AssignedWFH_CoPresenceCohortIsCapped(t *testing.T) {
	doc := readRepoFile(t, "docs/ASSIGNED_WFH.md")
	section := docSection(t, doc, "## How the picker decides")

	assert.Contains(t, section, "three",
		"the doc must say how large the co-presence cohort is")
	assert.NotContains(t, section, "sentinel",
		"the cohort is truncated and scored against those three")
}
