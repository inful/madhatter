package auth

import (
	"embed"
	"html/template"
	"strings"
)

// pendingState says what the sign-in page is about.
type pendingState string

const (
	// pendingAwaitingApproval: the sign-up waits for an admin.
	pendingAwaitingApproval pendingState = "awaiting_approval"
	// pendingDeactivated: an admin switched the account off.
	pendingDeactivated pendingState = "deactivated"
	// pendingAccountConflict: the member's address belongs to
	// another login account — the same person signing in through a
	// second provider, or the provider's user id changing.
	pendingAccountConflict pendingState = "account_conflict"
)

// pendingApprovalData is the payload rendered by the sign-in page.
// Field names match the template so callers can swap in their own
// template without changing the callback.
//
// State says why the sign-in did not go through: the account waits
// for a decision, an admin switched it off, or the address on file
// belongs to another login account.
type pendingApprovalData struct {
	Email        string
	Provider     string
	BaseURL      string
	EmailSubject string
	State        pendingState
}

//go:embed pending_approval.html
var pendingApprovalFS embed.FS

// defaultPendingApprovalTemplate is the fallback used when the
// AuthManager has no template wired in. It is parsed once at
// package init; a small CSS block keeps the page self-contained
// without depending on the web bundle.
//
// The template is the file's own: ParseFS gives the file's contents
// to a template named after the file, and parsing them under another
// name left this one empty — every sign-up that waits for approval
// got a 500 instead of the page.
var defaultPendingApprovalTemplate = func() *template.Template {
	t, err := template.ParseFS(pendingApprovalFS, "pending_approval.html")
	if err != nil {
		panic("auth: embedded pending_approval.html missing: " + err.Error())
	}
	return t
}()

// The subjects, one per state. They are shown in the page's <title>
// and the mailto link, and kept in sync with the template body.
const (
	pendingApprovalEmailSubject = "Your MadHatter account is awaiting approval"
	deactivatedEmailSubject     = "Your MadHatter account has been deactivated"
	conflictEmailSubject        = "Your MadHatter account has another address"
)

// subjectFor returns the page's subject for a state.
func subjectFor(state pendingState) string {
	switch state {
	case pendingAwaitingApproval:
		return pendingApprovalEmailSubject
	case pendingDeactivated:
		return deactivatedEmailSubject
	case pendingAccountConflict:
		return conflictEmailSubject
	default:
		return pendingApprovalEmailSubject
	}
}

// renderPendingApproval executes the configured template (or the
// default) and writes the result to w. provider is the OAuth provider
// name (Google, GitLab, fake, …); email is the just-created user's
// email; baseURL is used to construct the "what to do" hint. The
// email is shown in the page body so the user has a clear reference
// when they email an admin, but it is intentionally not pre-filled
// into the mailto link (we don't know the admin addresses here).
//
// state says why the sign-in did not go through.
func renderPendingApproval(
	t *template.Template,
	w pendingApprovalResponseWriter,
	email, provider, baseURL string,
	state pendingState,
) error {
	tmpl := t
	if tmpl == nil {
		tmpl = defaultPendingApprovalTemplate
	}
	var buf strings.Builder
	if err := tmpl.Execute(&buf, pendingApprovalData{
		Email:        email,
		Provider:     provider,
		BaseURL:      baseURL,
		EmailSubject: subjectFor(state),
		State:        state,
	}); err != nil {
		return err
	}
	_, err := w.Write([]byte(buf.String()))
	return err
}

// pendingApprovalResponseWriter is the subset of http.ResponseWriter
// the renderer needs. Pulled out so tests can use a buffer without
// pulling in net/http.
type pendingApprovalResponseWriter interface {
	Write([]byte) (int, error)
}
