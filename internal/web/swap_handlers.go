package web

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/inful/madhatter/internal/notify"
)

// resolveMemberID resolves the team member ID for the currently logged-in user.
// Returns empty string if the user is not a team member.
func (h *Handler) resolveMemberID(ctx context.Context, email string) string {
	member, err := h.db.GetMemberByEmail(ctx, email)
	if err != nil || member == nil {
		return ""
	}

	return member.ID
}

// memberNames returns the display name of every team member, keyed
// by member id. A page that shows many members loads them once instead
// of asking for each name.
//
// The names come from the WHOLE list, active or not: a leave, a
// request or a WFH day of a colleague an admin deactivated stays on
// file, and the row has to name the colleague it belongs to. The
// active list alone left those rows nameless — on the requests page,
// the approval queue and the leave page's pending list.
func (h *Handler) memberNames(ctx context.Context) map[string]string {
	members, err := h.db.GetAllTeamMembers(ctx)
	if err != nil {
		return map[string]string{}
	}
	return memberNameMap(members)
}

// memberName returns the display name for a member id, or "" if the
// member doesn't exist. Used to populate the RequesterName/TargetName
// fields on the notify event without making the handler do a second
// lookup if the name is already on hand.
func (h *Handler) memberName(ctx context.Context, memberID string) string {
	if memberID == "" {
		return ""
	}
	member, err := h.db.GetMemberByID(ctx, memberID)
	if err != nil || member == nil {
		return ""
	}
	return member.Name
}

// enrichSwapForNotify loads the missing RequesterDate/TargetDate
// fields on a freshly-fetched swap. We can't always use the cached
// version from GetEnrichedSwaps because the handlers receive a single
// swap, not a list.
func (h *Handler) enrichSwapForNotify(ctx context.Context, swap *database.HatSwap) {
	if swap == nil {
		return
	}
	if swap.RequesterAssignmentID != "" && swap.RequesterDate == "" {
		if a, err := h.db.GetAssignmentByID(ctx, swap.RequesterAssignmentID); err == nil && a != nil {
			swap.RequesterDate = a.Date
		}
	}
	if swap.TargetAssignmentID != "" && swap.TargetDate == "" {
		if a, err := h.db.GetAssignmentByID(ctx, swap.TargetAssignmentID); err == nil && a != nil {
			swap.TargetDate = a.Date
		}
	}
}

func (h *Handler) handleSwaps(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	user := mustGetUser(ctx)

	memberID := h.resolveMemberID(ctx, user.Email)

	data := map[string]any{
		"Template": "swaps",
		"User":     user,
		"IsAdmin":  auth.IsAdminSession(user),
		"MemberID": memberID,
	}

	// The outcome of the last action on this page: a swap was
	// requested, and the reader is told so.
	applyOutcomeFlash(r, data)

	if memberID == "" {
		delete(data, "MemberID")
		data["Error"] = errNotTeamMember
		if err := h.tmpl.ExecuteTemplate(w, "swaps.html", data); err != nil {
			httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		}
		return
	}

	if r.Method == http.MethodPost {
		h.handleSwapRequestPost(w, r, data, memberID)
		return
	}

	h.renderSwapsPage(w, r, data, memberID, "")
}

func (h *Handler) handleSwapRequestPost(w http.ResponseWriter, r *http.Request, data map[string]any, memberID string) {
	ctx := r.Context()

	if err := r.ParseForm(); err != nil {
		httpError(w, r, http.StatusBadRequest, "Invalid request.", err)
		return
	}

	requesterAssignmentID := r.FormValue("requester_assignment_id")
	targetAssignmentID := r.FormValue("target_assignment_id")

	if requesterAssignmentID == "" || targetAssignmentID == "" {
		h.renderSwapsPage(w, r, data, memberID, "Please select both assignments.")
		return
	}

	reqAssignment, tgtAssignment, err := h.db.ValidateSwapAssignments(ctx, requesterAssignmentID, targetAssignmentID, memberID)
	if err != nil {
		h.renderSwapsPage(w, r, data, memberID, swapValidationErrorMessage(err))
		return
	}

	if err = h.db.CheckNoOpenSwaps(ctx, requesterAssignmentID, targetAssignmentID); err != nil {
		if errors.Is(err, database.ErrSwapAssignmentBusy) {
			h.renderSwapsPage(w, r, data, memberID, "One of the selected assignments already has an open swap request.")
		} else {
			http.Error(w, "An unexpected error occurred.", http.StatusInternalServerError)
		}

		return
	}

	if _, err = h.db.CreateHatSwap(ctx, requesterAssignmentID, targetAssignmentID, reqAssignment.MemberID, tgtAssignment.MemberID); err != nil {
		h.renderSwapsPage(w, r, data, memberID, swapValidationErrorMessage(err))
		return
	}

	user := mustGetUser(ctx)
	h.notifierOrNil().SwapRequested(ctx, notify.SwapEvent{
		RequesterMemberID: reqAssignment.MemberID,
		RequesterName:     h.memberName(ctx, reqAssignment.MemberID),
		TargetMemberID:    tgtAssignment.MemberID,
		TargetName:        h.memberName(ctx, tgtAssignment.MemberID),
		RequesterDate:     reqAssignment.Date,
		TargetDate:        tgtAssignment.Date,
		ActorName:         user.Name,
	})

	SetFlash(w, r, "/swaps", Flash{
		Kind:   FlashKindReportSwapRequested,
		Member: h.memberName(ctx, tgtAssignment.MemberID),
		Reason: "Swap requested with " + h.memberName(ctx, tgtAssignment.MemberID) + ".",
	})
}

// swapValidationErrorMessage maps domain errors from ValidateSwapAssignments to user-facing messages.
func swapValidationErrorMessage(err error) string {
	errorMessages := []struct {
		target error
		msg    string
	}{
		{database.ErrSwapSameAssignment, "Cannot swap an assignment with itself."},
		{database.ErrRequesterAssignmentNotFound, "Your assignment was not found."},
		{database.ErrTargetAssignmentNotFound, "Target assignment was not found."},
		{database.ErrSwapNotOwner, "You can only swap your own assignments."},
		{database.ErrSwapTargetSelf, "You can only request swaps with another member."},
		{database.ErrSwapRequesterDatePassed, "Your HAT day has already passed and cannot be swapped."},
		{database.ErrSwapTargetDatePassed, "The target HAT day has already passed and cannot be swapped."},
		{database.ErrSwapRequesterDateInvalid, "Your assignment date is invalid."},
		{database.ErrSwapTargetDateInvalid, "The target assignment date is invalid."},
		{database.ErrSwapSameDate, "A swap trades one HAT day for another: pick a target on a different day."},
		{database.ErrSwapRequesterAway, "You are away that day — a swap cannot hand you a duty you cannot work."},
		{database.ErrSwapTargetAway, "The target is away that day — a swap cannot hand them a duty they cannot work."},
	}

	for _, em := range errorMessages {
		if errors.Is(err, em.target) {
			return em.msg
		}
	}

	return "An unexpected error occurred."
}

func (h *Handler) handleSwapCancel(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	user := mustGetUser(ctx)
	memberID := h.resolveMemberID(ctx, user.Email)

	swapID := chi.URLParam(r, "id")

	swap, err := h.db.GetHatSwapByID(ctx, swapID)
	if err != nil || swap == nil {
		http.Error(w, "swap not found", http.StatusNotFound)
		return
	}

	if swap.RequesterMemberID != memberID {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	if swap.Status != database.SwapStatusPending {
		http.Error(w, "swap is no longer pending", http.StatusBadRequest)
		return
	}

	if err := h.db.UpdateHatSwapStatus(ctx, swapID, database.SwapStatusCancelled); err != nil {
		if errors.Is(err, database.ErrSwapNotPending) {
			http.Error(w, "swap is no longer pending", http.StatusConflict)
			return
		}

		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	h.enrichSwapForNotify(ctx, swap)
	h.notifierOrNil().SwapCancelled(ctx, notify.SwapEvent{
		SwapID:            swapID,
		RequesterMemberID: swap.RequesterMemberID,
		RequesterName:     h.memberName(ctx, swap.RequesterMemberID),
		TargetMemberID:    swap.TargetMemberID,
		TargetName:        h.memberName(ctx, swap.TargetMemberID),
		RequesterDate:     swap.RequesterDate,
		TargetDate:        swap.TargetDate,
		ActorName:         user.Name,
	})

	http.Redirect(w, r, "/swaps", http.StatusSeeOther)
}

func (h *Handler) handleSwapAccept(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	user := mustGetUser(ctx)
	memberID := h.resolveMemberID(ctx, user.Email)

	swapID := chi.URLParam(r, "id")

	swap, err := h.db.GetHatSwapByID(ctx, swapID)
	if err != nil || swap == nil {
		http.Error(w, "swap not found", http.StatusNotFound)
		return
	}

	if swap.TargetMemberID != memberID {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	if swap.Status != database.SwapStatusPending {
		h.renderSwapsErrorPage(w, r, user, memberID, "This swap is no longer pending.")
		return
	}

	if err := h.db.ExecuteSwap(ctx, swapID); err != nil {
		if errors.Is(err, database.ErrSwapDatePassed) || errors.Is(err, database.ErrSwapNotPending) {
			_, _ = h.db.CleanupExpiredPendingSwaps(ctx)
			h.renderSwapsErrorPage(w, r, user, memberID, "This swap has expired because one of the HAT days has already passed.")
			return
		}

		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	h.enrichSwapForNotify(ctx, swap)
	h.notifierOrNil().SwapAccepted(ctx, notify.SwapEvent{
		SwapID:            swapID,
		RequesterMemberID: swap.RequesterMemberID,
		RequesterName:     h.memberName(ctx, swap.RequesterMemberID),
		TargetMemberID:    swap.TargetMemberID,
		TargetName:        h.memberName(ctx, swap.TargetMemberID),
		RequesterDate:     swap.RequesterDate,
		TargetDate:        swap.TargetDate,
		ActorName:         user.Name,
	})

	http.Redirect(w, r, "/swaps", http.StatusSeeOther)
}

func (h *Handler) handleSwapReject(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	user := mustGetUser(ctx)
	memberID := h.resolveMemberID(ctx, user.Email)

	swapID := chi.URLParam(r, "id")

	swap, err := h.db.GetHatSwapByID(ctx, swapID)
	if err != nil || swap == nil {
		http.Error(w, "swap not found", http.StatusNotFound)
		return
	}

	if swap.TargetMemberID != memberID {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	if swap.Status != database.SwapStatusPending {
		http.Error(w, "swap is no longer pending", http.StatusBadRequest)
		return
	}

	if err := h.db.UpdateHatSwapStatus(ctx, swapID, database.SwapStatusRejected); err != nil {
		if errors.Is(err, database.ErrSwapNotPending) {
			http.Error(w, "swap is no longer pending", http.StatusConflict)
			return
		}

		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	h.enrichSwapForNotify(ctx, swap)
	h.notifierOrNil().SwapRejected(ctx, notify.SwapEvent{
		SwapID:            swapID,
		RequesterMemberID: swap.RequesterMemberID,
		RequesterName:     h.memberName(ctx, swap.RequesterMemberID),
		TargetMemberID:    swap.TargetMemberID,
		TargetName:        h.memberName(ctx, swap.TargetMemberID),
		RequesterDate:     swap.RequesterDate,
		TargetDate:        swap.TargetDate,
		ActorName:         user.Name,
	})

	http.Redirect(w, r, "/swaps", http.StatusSeeOther)
}

func (h *Handler) handleSwapAdminDelete(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	user := mustGetUser(ctx)

	if !auth.IsAdminSession(user) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	swapID := chi.URLParam(r, "id")

	if err := h.db.DeleteHatSwap(ctx, swapID); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	http.Redirect(w, r, "/swaps", http.StatusSeeOther)
}

// renderSwapsPage loads and renders the swaps page with enriched swap data.
func (h *Handler) renderSwapsPage(w http.ResponseWriter, r *http.Request, data map[string]any, memberID, errMsg string) {
	ctx := r.Context()

	if errMsg != "" {
		data["Error"] = errMsg
	}

	from := swapsWindowStart(r)
	data["From"] = from

	if err := h.loadSwapsData(ctx, data, memberID, from); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	if err := h.tmpl.ExecuteTemplate(w, "swaps.html", data); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
	}
}

// swapsWindowMonths is how far back the swaps page looks by default.
//
// The page re-rendered a member's whole swap history on every visit,
// including every rejected and cancelled row, and nothing ever
// removes those rows. A year of history is the useful part; the rest
// is reachable with ?from=.
const swapsWindowMonths = 12

// swapsWindowStart returns the date the swaps list starts at: a year
// back by default, or the ?from= parameter when it carries a date the
// app can read.
//
// A bad ?from= is ignored rather than refused: the page still works,
// it just shows the default window.
//
// The window is not clamped: ?from= moves it, and the older history
// is the reason the parameter exists. The rows behind it are bounded
// anyway — a swap row dies with the rota assignment it references,
// and the assignments are pruned after the retention window — so
// there is no history for an unbounded window to fetch.
func swapsWindowStart(r *http.Request) string {
	if raw := strings.TrimSpace(r.URL.Query().Get("from")); raw != "" {
		if _, err := time.Parse("2006-01-02", raw); err == nil {
			return raw
		}
	}
	return time.Now().UTC().AddDate(0, -swapsWindowMonths, 0).Format("2006-01-02")
}

func (h *Handler) renderSwapsErrorPage(w http.ResponseWriter, r *http.Request, user *sqlc.GetSessionByTokenRow, memberID, errMsg string) {
	data := map[string]any{
		"Template": "swaps",
		"User":     user,
		"IsAdmin":  auth.IsAdminSession(user),
		"MemberID": memberID,
	}

	h.renderSwapsPage(w, r, data, memberID, errMsg)
}

// cancelExpiredPendingSwaps marks the pending swaps whose day has
// passed as cancelled, in the loaded list and on disk.
//
// The write runs only when there is something to cancel: the cleanup
// used to run on every visit to the swaps page, so a page read took
// the database's single write lock for an UPDATE that almost always
// matched nothing.
func (h *Handler) cancelExpiredPendingSwaps(ctx context.Context, swaps []database.HatSwap) {
	today := time.Now().UTC().Format("2006-01-02")
	expired := false
	for i := range swaps {
		s := &swaps[i]
		if s.Status != database.SwapStatusPending {
			continue
		}
		if s.RequesterDate < today || s.TargetDate < today {
			expired = true
			s.Status = database.SwapStatusCancelled
		}
	}
	if !expired {
		return
	}
	if _, err := h.db.CleanupExpiredPendingSwaps(ctx); err != nil {
		slog.ErrorContext(ctx, "could not cancel the expired swaps", "error", err)
	}
}

// loadSwapsData populates data with swaps and assignment lists for a member.
//
//nolint:cyclop // Swaps page assembly merges several independent query results.
func (h *Handler) loadSwapsData(ctx context.Context, data map[string]any, memberID, from string) error {
	swaps, err := h.db.GetSwapsForMemberSince(ctx, memberID, from)
	if err != nil {
		return err
	}

	swaps, err = h.db.GetEnrichedSwaps(ctx, swaps)
	if err != nil {
		return err
	}

	// The swaps whose day has passed are shown as cancelled. The
	// write that makes it so runs only when there is one to cancel:
	// the page used to run the cleanup before it read anything, so
	// every visit took the database's single write lock for an UPDATE
	// that almost always matched nothing.
	h.cancelExpiredPendingSwaps(ctx, swaps)

	var incoming, others []database.HatSwap

	for i := range swaps {
		s := &swaps[i]
		if s.TargetMemberID == memberID && s.Status == database.SwapStatusPending {
			incoming = append(incoming, *s)
		} else {
			others = append(others, *s)
		}
	}

	data["Incoming"] = incoming
	data["Others"] = others

	myAssignments, err := h.db.GetFutureAssignmentsForMember(ctx, memberID)
	if err != nil {
		return err
	}

	data["MyAssignments"] = myAssignments

	allAssignments, err := h.db.GetFutureAssignments(ctx)
	if err != nil {
		return err
	}

	var targetAssignments []database.RotaAssignment

	for i := range allAssignments {
		if allAssignments[i].MemberID != memberID {
			targetAssignments = append(targetAssignments, allAssignments[i])
		}
	}

	data["TargetAssignments"] = targetAssignments

	return nil
}
