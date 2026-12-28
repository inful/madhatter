package web

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
)

// FlashKind names the set of post-redirect banners the app
// surfaces on its pages. Each kind has its own URL query key; the
// template that consumes the flash switches on Kind to render the
// matching Bulma notification. Adding a new banner means adding a
// new constant here, a new entry in allFlashKinds below, and a
// new case in the consuming template's switch.
//
// The kinds are not strictly tied to a single handler — any
// handler can SetFlash any kind — but the canonical vocabulary
// exists so call sites don't invent arbitrary query keys.
type FlashKind string

const (
	// FlashKindReportWFHToday surfaces the outcome of the dashboard
	// "WFH today" Quick Action (same-day unforeseen WFH). The
	// dashboard template renders it above the Today card.
	FlashKindReportWFHToday FlashKind = "wfh_reported"

	// FlashKindSignalOnSiteToday surfaces the outcome of the
	// dashboard "I'm actually coming in today" button (Phase 2).
	// Same consumer as FlashKindReportWFHToday.
	FlashKindSignalOnSiteToday FlashKind = "wfh_signal_on_site"

	// FlashKindPurgeWFHPeriods surfaces the admin purge result on
	// the /admin/wfh page. The Count field carries the number of
	// rows deleted; Cutoff is the cutoff date string. The row count
	// is encoded AS the kind value (?wfh_purged=3) rather than a
	// companion ?count=3 — this matches the existing wire format
	// so the admin page template that already reads ?wfh_purged=N
	// keeps working without changes.
	FlashKindPurgeWFHPeriods FlashKind = "wfh_purged"

	// FlashKindMarkAdminWFH surfaces the admin set / clear result on
	// the /admin/wfh page. The Reason field carries the message; the
	// kind value is the sub-status: "ok", "cleared", "already",
	// "error".
	FlashKindMarkAdminWFH FlashKind = "wfh_marked"

	// FlashKindReportMemberAdded surfaces the success of /team POST
	// (add member) on the team page.
	FlashKindReportMemberAdded FlashKind = "member_added"

	// FlashKindReportLeaveSubmitted surfaces the success of
	// /leave/report POST on the leave-management page. StartDate
	// and EndDate carry the reported period (display only).
	FlashKindReportLeaveSubmitted FlashKind = "leave_submitted"

	// FlashKindLeaveProposalApproved surfaces the outcome of an
	// admin approving a leave request on /admin/leave/queue.
	FlashKindLeaveProposalApproved FlashKind = "leave_proposal_approved"

	// FlashKindLeaveProposalDenied surfaces the outcome of an admin
	// declining a leave request on /admin/leave/queue.
	FlashKindLeaveProposalDenied FlashKind = "leave_proposal_denied"

	// FlashKindLeaveProposalCancelled surfaces the outcome of a
	// member withdrawing their own leave request on /leave/manage.
	FlashKindLeaveProposalCancelled FlashKind = "leave_proposal_cancelled"

	// FlashKindReportScheduleGenerated surfaces the success of
	// /schedule/generate POST on the schedule page. Count carries
	// the number of working days in the range (display only).
	FlashKindReportScheduleGenerated FlashKind = "schedule_generated"

	// FlashKindReportSwapRequested surfaces the success of
	// /swaps POST (create swap request) on the swaps page. Member
	// carries the target member name (display only).
	FlashKindReportSwapRequested FlashKind = "swap_requested"

	// FlashKindReportWFHRequested surfaces the success of
	// /wfh/request POST (submit a WFH request) on the WFH list page.
	// StartDate carries the requested date (display only).
	FlashKindReportWFHRequested FlashKind = "wfh_requested"

	// FlashKindSignalOnSiteFuture surfaces the outcome of the
	// forward-dated "I'll be in on [date]" control on the
	// dashboard (Phase 3 of the on-site override feature). The
	// Date field carries the target date — set on success and on
	// error so the banner can name what was attempted. Mirrors
	// FlashKindSignalOnSiteToday but with a date payload rather
	// than an implicit "today".
	FlashKindSignalOnSiteFuture FlashKind = "wfh_signal_on_site_future"

	// FlashKindWFHReassign surfaces the outcome of the admin's
	// "Reassign" button on /admin/wfh. The Status carries the
	// sub-status ("missing", "error", "ok") and the Reason the
	// message.
	FlashKindWFHReassign FlashKind = "wfh_reassign"

	// FlashKindWFHSwap surfaces the outcome of a WFH swap: the
	// request, the acceptance, the rejection, the cancellation and
	// the refusal to open a second swap for the same day. The Status
	// carries the sub-status ("requested", "exists", "accepted",
	// "rejected", "cancelled") and the Reason the message.
	FlashKindWFHSwap FlashKind = "wfh_swap"
)

// Flash is the typed payload carried in the post-redirect query
// string. The page template that consumes the flash renders
// based on Kind; Status carries the kind-specific sub-status
// (e.g. "ok" / "error" / "already" / "cleared"); Reason /
// Member / Count / Cutoff / StartDate / EndDate are kind-specific
// extras, all optional. Only the fields that are set are written
// to the URL — empty fields are omitted so the query string stays
// minimal.
//
// Status is encoded AS the kind value (?wfh_marked=ok, ?wfh_purged=3)
// rather than as a companion key — this matches the wire format
// the existing admin page template reads (r.URL.Query().Get
// ("wfh_marked") / ("wfh_purged")). Refactoring that template to
// read a separate key would be a wire-format break that older
// tabs in the wild would no longer honor.
type Flash struct {
	Kind      FlashKind
	Status    string
	Reason    string
	Member    string
	Count     int64
	Cutoff    string
	StartDate string
	EndDate   string
	// Date is the generic single-date payload carried by the
	// forward-dated on-site override flash. Distinct from
	// StartDate (which carries the start of a date range for
	// leave reports) so each kind renders unambiguously. Set on
	// both success and error so the banner can name the date
	// the user attempted.
	Date string
}

// flashSignatureKey is the query parameter that carries the flash's
// signature.
const flashSignatureKey = "flash_sig"

// flashSigningKeyBytes is the length of the random key the flash is
// signed with when the operator set no SESSION_SECRET. 32 bytes is
// 256 bits, the same length the session and OAuth tokens use.
const flashSigningKeyBytes = 32

// flashExtraKeys are the query parameters a flash payload carries
// besides its kind.
var flashExtraKeys = []string{"reason", "member", "cutoff", "start_date", "end_date", "date"}

// flashSigningKey returns the key the flash payload is signed with.
//
// SESSION_SECRET when the operator set one — the same key the
// one-click unsubscribe links use. Otherwise a random key for this
// process: a flash only has to survive the redirect that carried it,
// and a process-scoped key is enough to tell the server's own flash
// from a URL somebody made up.
//
// The key is created once. A deployment that restarts invalidates the
// flashes that were in flight, which costs one banner and no more.
var flashSigningKey = sync.OnceValue(func() []byte {
	if secret := strings.TrimSpace(os.Getenv("SESSION_SECRET")); secret != "" {
		return []byte(secret)
	}
	key := make([]byte, flashSigningKeyBytes)
	if _, err := rand.Read(key); err != nil {
		// A key that cannot be generated means no flash is ever
		// signed, and an unsigned flash is never shown.
		return nil
	}
	return key
})

// flashPayload returns the canonical string the signature covers: the
// flash's own parameters, and nothing else.
//
// Only the flash's parameters are signed, so a page that carries
// other query parameters of its own (the zoom of the Gantt, say) does
// not break the signature.
func flashPayload(q url.Values) string {
	payload := url.Values{}
	for _, kind := range allFlashKinds() {
		if value := q.Get(string(kind)); value != "" {
			payload.Set(string(kind), value)
		}
	}
	for _, key := range flashExtraKeys {
		if value := q.Get(key); value != "" {
			payload.Set(key, value)
		}
	}
	return payload.Encode()
}

// signFlash returns the signature of a flash payload.
func signFlash(payload string) string {
	key := flashSigningKey()
	if len(key) == 0 {
		return ""
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// flashSignatureValid reports whether the signature matches the
// payload.
//
// The flash carries the message the banner shows, and the message
// used to travel in the query string as free text: a link could put
// any sentence in the app's own notification chrome, in the place
// where the server's own messages appear. The signature is what makes
// the payload the server's: a flash nobody signed is not shown.
func flashSignatureValid(payload, signature string) bool {
	if signature == "" {
		return false
	}
	key := flashSigningKey()
	if len(key) == 0 {
		return false
	}
	got, err := base64.RawURLEncoding.DecodeString(signature)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(payload))
	return hmac.Equal(mac.Sum(nil), got)
}

// SetFlash redirects to basePath with the flash payload encoded
// as query parameters. All existing bespoke URL-construction
// (the string concatenation of "?key=val&key=val" in 5+ places)
// routes through this one helper. Empty fields are omitted; the
// redirect always lands on a clean URL the bookmark bar accepts.
//
// For FlashKindPurgeWFHPeriods the row count is encoded AS the
// kind value itself (see FlashKind comment).
func SetFlash(w http.ResponseWriter, r *http.Request, basePath string, f Flash) {
	if f.Kind == "" {
		// No flash payload — just redirect. This shouldn't happen
		// in practice (callers always set Kind), but handling it
		// gracefully is cheaper than a nil-deref.
		http.Redirect(w, r, basePath, http.StatusSeeOther)
		return
	}

	base, rawQuery, _ := strings.Cut(basePath, "?")
	q, err := url.ParseQuery(rawQuery)
	if err != nil {
		q = url.Values{}
	}
	q.Set(string(f.Kind), kindValueFor(f))
	encodeExtras(&q, f)
	// The signature covers the payload the flash carries. Without it
	// the page would render a message out of the query string, and a
	// link could put any sentence in the app's notification chrome.
	q.Set(flashSignatureKey, signFlash(flashPayload(q)))
	basePath = base + "?" + q.Encode()
	http.Redirect(w, r, basePath, http.StatusSeeOther)
}

// kindValueFor returns the value that should appear at the kind's
// URL key. For most kinds it's the sub-status (e.g. "ok" /
// "error"); for the purge kind the value IS the row count to
// preserve the existing wire format (?wfh_purged=N).
func kindValueFor(f Flash) string {
	if f.Kind == FlashKindPurgeWFHPeriods && f.Count > 0 {
		return strconv.FormatInt(f.Count, 10)
	}
	if f.Status != "" {
		return f.Status
	}
	// Default sub-status per kind. The templates that consume
	// these expect these values; setting them explicitly would
	// add noise to every call site.
	switch f.Kind {
	case FlashKindReportWFHToday:
		return "approved"
	case FlashKindSignalOnSiteToday,
		FlashKindSignalOnSiteFuture,
		FlashKindMarkAdminWFH,
		FlashKindReportMemberAdded,
		FlashKindReportLeaveSubmitted,
		FlashKindLeaveProposalApproved,
		FlashKindLeaveProposalDenied,
		FlashKindLeaveProposalCancelled,
		FlashKindReportScheduleGenerated,
		FlashKindReportSwapRequested,
		FlashKindReportWFHRequested:
		return "ok"
	case FlashKindWFHReassign,
		FlashKindWFHSwap:
		// The sub-status says what happened, so the default is only
		// reached when a call site leaves it empty.
		return "ok"
	case FlashKindPurgeWFHPeriods:
		// Purge's Status isn't a label — the row count IS the
		// kind value. kindValueFor returns the count-encoded value
		// before this switch runs, so this case is unreachable.
		return ""
	}
	return ""
}

// encodeExtras writes the optional Flash fields (Reason / Member /
// Cutoff / StartDate / EndDate) into the query. Empty fields are
// omitted so the URL stays minimal. Extracted from SetFlash so
// the cyclomatic complexity of the redirect path stays below the
// linter's cap.
func encodeExtras(q *url.Values, f Flash) {
	if f.Reason != "" {
		q.Set("reason", f.Reason)
	}
	if f.Member != "" {
		q.Set("member", f.Member)
	}
	if f.Cutoff != "" {
		q.Set("cutoff", f.Cutoff)
	}
	if f.StartDate != "" {
		q.Set("start_date", f.StartDate)
	}
	if f.EndDate != "" {
		q.Set("end_date", f.EndDate)
	}
	if f.Date != "" {
		q.Set("date", f.Date)
	}
}

// PopFlash reads and returns the first known flash in the request's
// query string, or nil if none. The page template that consumes
// the flash switches on Kind and renders the matching Bulma
// notification; PopFlash is the read side that turns the query
// string into a typed value.
//
// The payload must carry the signature the redirect wrote. A flash
// nobody signed is not read: the message it carries would otherwise
// be a sentence anybody could put in the app's notification chrome
// with a link.
//
// If multiple kinds are present (unlikely — the redirect URL is
// constructed by a single SetFlash call), the first kind in the
// canonical order wins. Templates should render one banner per
// request; this guard makes that implicit.
func PopFlash(r *http.Request) *Flash {
	q := r.URL.Query()
	if !flashSignatureValid(flashPayload(q), q.Get(flashSignatureKey)) {
		return nil
	}
	for _, kind := range allFlashKinds() {
		raw := q.Get(string(kind))
		if raw == "" {
			continue
		}
		f := &Flash{
			Kind:      kind,
			Status:    raw,
			Reason:    q.Get("reason"),
			Member:    q.Get("member"),
			Cutoff:    q.Get("cutoff"),
			StartDate: q.Get("start_date"),
			EndDate:   q.Get("end_date"),
			Date:      q.Get("date"),
		}
		if kind == FlashKindPurgeWFHPeriods {
			if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
				f.Count = n
				f.Status = "" // status is the count for purge, not a label
			}
		}
		return f
	}
	return nil
}

// allFlashKinds is the canonical lookup order for PopFlash. New
// kinds must be appended; the order only matters when multiple
// kinds appear in one request (unusual). Compile-time check in
// the test file pins the allFlashKinds count and labels.
func allFlashKinds() []FlashKind {
	return []FlashKind{
		FlashKindReportWFHToday,
		FlashKindSignalOnSiteToday,
		FlashKindSignalOnSiteFuture,
		FlashKindPurgeWFHPeriods,
		FlashKindMarkAdminWFH,
		FlashKindReportMemberAdded,
		FlashKindReportLeaveSubmitted,
		FlashKindLeaveProposalApproved,
		FlashKindLeaveProposalDenied,
		FlashKindLeaveProposalCancelled,
		FlashKindReportScheduleGenerated,
		FlashKindReportSwapRequested,
		FlashKindReportWFHRequested,
		FlashKindWFHReassign,
		FlashKindWFHSwap,
	}
}

// applyOutcomeFlash copies the outcome a redirect carried into the
// data map, so the page shows what happened.
//
// The flash carries the message in its Reason field: the redirect
// that produced the outcome wrote it, and the page that lands on it
// shows it. The level and the icon come from the status, so one
// reader serves every outcome.
//
// This is the ONE reader. A page whose outcome needs more than a
// message -- the purge, which shows a count and a cutoff -- keeps its
// own reader and is skipped here, so the page never shows the same
// outcome twice.
func applyOutcomeFlash(r *http.Request, data map[string]any) {
	f := PopFlash(r)
	if f == nil || f.Reason == "" {
		return
	}
	if f.Kind == FlashKindPurgeWFHPeriods {
		// The purge shows a count and a cutoff, not a message.
		return
	}
	style := outcomeStyle(f.Status)
	data["OutcomeMessage"] = f.Reason
	data["OutcomeLevel"] = style.level
	data["OutcomeIcon"] = style.icon
}

// outcomeBannerStyle is the look of an outcome banner: the Bulma
// level and the icon.
//
// One table, so the level and the icon cannot drift apart, and a new
// status is one line.
type outcomeBannerStyle struct {
	level string
	icon  string
}

// outcomeStyles maps a flash's status onto its banner.
var outcomeStyles = map[string]outcomeBannerStyle{
	"ok":        {level: "success", icon: "check-circle"},
	"cleared":   {level: "success", icon: "undo"},
	"already":   {level: "warning", icon: "exclamation-triangle"},
	"exists":    {level: "warning", icon: "exclamation-triangle"},
	"rejected":  {level: "warning", icon: "exclamation-triangle"},
	"cancelled": {level: "info", icon: "info-circle"},
	"warning":   {level: "warning", icon: "exclamation-triangle"},
	"error":     {level: "danger", icon: "exclamation-triangle"},
}

// outcomeStyle returns the banner look for a status. An unknown
// status is a success: it is an outcome nobody classified, and it
// still happened.
func outcomeStyle(status string) outcomeBannerStyle {
	if style, known := outcomeStyles[status]; known {
		return style
	}
	return outcomeBannerStyle{level: "success", icon: "check-circle"}
}
