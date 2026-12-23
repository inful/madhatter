package web

import (
	"context"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/ratelimit"
)

func (h *Handler) registerRoutes() {
	// Replace chi's plain-text default 404 with our styled page so
	// mistyped URLs don't look like the server crashed. The
	// MethodNotAllowedHandler still returns the bare 405 — there's no
	// useful UX for that case beyond what chi already emits.
	h.router.NotFound(h.handleNotFound)

	// Auth routes (no authentication required) - only if auth is configured.
	if h.authManager != nil {
		// In development mode, skip registering the production login handler.
		// The development handler will be registered later in registerDevelopmentRoutes().
		if !h.development {
			h.router.HandleFunc("/login", h.authManager.HandleLoginView)
		}
		// The OAuth initiation route is the one an attacker would
		// brute-force against. Apply the per-IP rate limit so a
		// single source can't drive the whole login flow at full
		// TCP speed.
		//
		// The callback is limited too: it validates the state cookie
		// and then makes the server call the provider, so an
		// attacker with one captured state could otherwise keep the
		// server talking to the provider on every request. It gets a
		// bucket of its own, because a login is two requests (the
		// initiation and the callback) and one shared bucket made a
		// login cost two tokens: five logins per minute per client
		// instead of ten. Behind the TLS-terminating proxy the app
		// documents, every request arrives from the proxy's address,
		// so that bucket was the whole team's.
		//
		// The logout route is not limited because it needs a session
		// and a CSRF token, and it destroys nothing on a bad request.
		if h.authRateLimiter != nil {
			callbackLimiter := ratelimit.New(defaultAuthRateLimit, defaultAuthRateRefill)
			// The bucket keys on the client the proxy reports, not on
			// the socket peer: behind the TLS-terminating proxy the
			// app documents, every request arrives from the proxy's
			// address, so a per-peer bucket was the whole team's.
			h.router.With(ratelimit.MiddlewareFactoryWithKey(h.authRateLimiter, ratelimit.ClientKeyFromRequest)).
				HandleFunc("/auth/login/{provider}", h.authManager.HandleLogin)
			h.router.With(ratelimit.MiddlewareFactoryWithKey(callbackLimiter, ratelimit.ClientKeyFromRequest)).
				HandleFunc("/auth/callback", h.authManager.HandleCallback)
		} else {
			h.router.HandleFunc("/auth/login/{provider}", h.authManager.HandleLogin)
			h.router.HandleFunc("/auth/callback", h.authManager.HandleCallback)
		}
		// Logout is a POST: the session cookie is SameSite=Lax, so a
		// cross-site top-level GET carries it, and a GET logout would
		// let an attacker's page destroy the victim's session with a
		// single link. The POST is covered by the CSRF middleware.
		h.router.Post("/auth/logout", h.authManager.HandleLogout)
	} else {
		// Provide a helpful page instead of a 404 when auth is disabled.
		h.router.HandleFunc("/login", h.handleLoginUnavailable)
	}

	// Public routes (no authentication required, but user info loaded if available).
	if h.authMiddleware != nil {
		// When auth is configured, hide the schedule until the user has authenticated.
		h.router.Group(func(r chi.Router) {
			r.Use(h.safeRequireAuth)
			r.Use(pendingLeaveCountMiddleware(h.db))
			r.HandleFunc("/", h.handleDashboard)
		})
	} else {
		h.router.Group(func(r chi.Router) {
			r.Use(h.safeAuthMiddleware)
			r.Use(pendingLeaveCountMiddleware(h.db))
			r.HandleFunc("/", h.handleDashboard)
		})
	}

	// The calendar feeds are public (the subscription token is the
	// only auth) and each request walks ~90 days of presence data, so
	// they are rate limited. The bucket is keyed on the token in the
	// path, not the client IP: behind the ingress proxy every request
	// arrives from the proxy's address, so a per-IP limit would be one
	// shared bucket that any single poller could drain for the whole
	// team. Per-token bounds each subscriber to itself.
	feedKey := func(r *http.Request) string {
		return feedTokenFromPath(r.URL.Path)
	}
	h.router.With(h.feedRateLimit(feedKey)).
		HandleFunc("/calendar/{token}/ics", h.handleCalendarICS)
	h.router.With(h.feedRateLimit(feedKey)).
		HandleFunc("/calendar/{token}/team.ics", h.handleTeamCalendarICS)
	h.router.With(h.feedRateLimit(feedKey)).
		HandleFunc("/calendar/{token}/meetings.ics", h.handleMeetingsCalendarICS)
	h.router.With(h.feedRateLimit(feedKey)).
		HandleFunc("/calendar/{token}/meetings/{date}.html", h.handleMeetingsDayHTML)
	h.router.With(h.safeAuthMiddleware, pendingLeaveCountMiddleware(h.db)).HandleFunc("/help", h.handleHelp)

	// Public one-click unsubscribe endpoints. The token in the
	// query string is the only auth — there is no session — so
	// the handler must verify the HMAC before touching state.
	// The /resume endpoint reverses an earlier unsubscribe.
	h.router.HandleFunc("/unsubscribe", h.handleUnsubscribe)
	h.router.Post("/unsubscribe/resume", h.handleUnsubscribeResume)

	// The browser error endpoint. It is public: a failure on the
	// login page happens before there is a session, and that is
	// exactly the failure nobody would otherwise hear about. It
	// changes nothing — it forwards a message to the error tracker
	// and answers 202 — so it needs no CSRF token, but it is bounded
	// per client so one caller cannot fill the tracker.
	browserErrorLimiter := ratelimit.New(browserErrorRateBurst, browserErrorRatePerSecond)
	h.router.With(h.safeAuthMiddleware,
		ratelimit.MiddlewareFactoryWithKey(browserErrorLimiter, ratelimit.ClientKeyFromRequest)).
		Post("/errreport", h.handleBrowserError)

	// Protected routes (require authentication).
	h.router.Group(func(r chi.Router) {
		r.Use(h.safeRequireAuth)
		// The menu counts the leave requests waiting for a decision,
		// so an admin can see the queue is not empty from any page.
		r.Use(pendingLeaveCountMiddleware(h.db))

		r.HandleFunc("/leave/report", h.handleLeaveReport)
		r.HandleFunc("/leave/report-sick", h.handleLeaveReportSick)
		// The impact strip the proposal form loads as the member
		// picks dates: the on-site headcount each day would look
		// like, against the floor the team keeps.
		r.HandleFunc("/leave/impact", h.handleLeaveImpact)
		r.HandleFunc("/leave/manage", h.handleLeaveManagement)
		// The planning board is gone. The requests page's Gantt
		// answers the same question — who is away, and which requests
		// are waiting for a decision — over the whole horizon instead
		// of one month, and its month zoom is the board's view. Old
		// links land there rather than on a 404.
		r.HandleFunc("/leave/planning", h.handleLeavePlanningRedirect)
		// Every leave request at once, whoever asked for it and
		// whatever became of it. Everyone can read it.
		r.HandleFunc("/leave/requests", h.handleLeaveRequests)
		r.Post("/leave/{id}/edit", h.handleLeaveEdit)
		r.Post("/leave/{id}/delete", h.handleLeaveDelete)
		// The proposal lifecycle: a member files a request and can
		// withdraw it; an admin approves or declines it.
		r.Post("/leave/proposals/{id}/cancel", h.handleLeaveProposalCancel)
		r.HandleFunc("/calendar", h.handleCalendar)
		r.HandleFunc("/swaps", h.handleSwaps)
		r.Post("/swaps/{id}/cancel", h.handleSwapCancel)
		r.Post("/swaps/{id}/accept", h.handleSwapAccept)
		r.Post("/swaps/{id}/reject", h.handleSwapReject)

		r.HandleFunc("/wfh", h.handleWFHList)
		// /wfh/list is a common typo for /wfh (the URL the Quick
		// Actions menu links to). 301 redirect so a logged-in user
		// who bookmarks the wrong path lands on the list page with
		// the canonical URL in the address bar. Note that
		// unauthenticated users land on /login via the auth
		// middleware before this handler runs — that's the same
		// destination they'd get from /wfh directly, so the
		// redirect is effectively a no-op for them but a
		// convenience for anyone with a bookmarked typo.
		r.Get("/wfh/list", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/wfh", http.StatusMovedPermanently)
		})
		r.HandleFunc("/wfh/request", h.handleWFHRequest)
		r.Post("/wfh/report-today", h.handleWFHReportToday)
		// /wfh/today/on-site is the dashboard "I'm actually coming
		// in today" affordance: a member projected as WFH today
		// (recurring weekday, permanent-WFH, or approved ad-hoc)
		// clicks the button to flip today's row to withdrawn so the
		// dashboard status flips to On-site. The handler doesn't
		// need a row ID — the service finds today's approved row
		// and withdraws it. No-op when there's nothing to
		// override.
		r.Post("/wfh/today/on-site", h.handleWFHTodayOnSite)
		// /wfh/on-site is the Phase 3 forward-dated sibling of
		// /wfh/today/on-site. The dashboard surfaces a "I'll be in
		// on [date]" control when the member has at least one
		// future approved WFH row in the rolling settlement
		// window. The chosen date is posted as the `date` query
		// parameter; the service validates the date and withdraws
		// the matching row.
		r.Post("/wfh/on-site", h.handleWFHOnSiteOnDate)
		r.Post("/wfh/{id}/cancel", h.handleWFHCancel)
		r.Post("/wfh/{id}/withdraw", h.handleWFHSelfWithdraw)
		r.Get("/wfh/{id}/swap", h.handleWFHSwapForm)
		r.Post("/wfh/{id}/swap", h.handleWFHSwapCreate)
		r.Get("/wfh/swap/inbox", h.handleWFHSwapInbox)
		r.Post("/wfh/swap/{swapId}/accept", h.handleWFHSwapAccept)
		r.Post("/wfh/swap/{swapId}/reject", h.handleWFHSwapReject)
		r.Post("/wfh/swap/{swapId}/cancel", h.handleWFHSwapCancel)
	})

	// Admin routes (require authentication and admin privileges).
	h.router.Group(func(r chi.Router) {
		r.Use(h.safeRequireAuth)
		r.Use(h.safeRequireAdmin)
		r.Use(pendingLeaveCountMiddleware(h.db))

		// /team is GET (list members) + POST (create new member).
		// The two methods are split into separate r.HandleFunc
		// calls so a future code change can't accidentally add
		// a mutation path on GET.
		r.Get("/team", h.handleTeam)
		r.Post("/team", h.handleTeamPost)
		r.Post("/team/{id}/edit", h.handleTeamMemberEdit)
		r.Post("/team/{id}/recurring-wfh", h.handleTeamMemberPermanentWFHUpdate)
		r.Post("/team/{id}/permanent-wfh", h.handleTeamMemberPermanentWFHUpdate)
		r.Post("/team/{id}/exempt", h.handleTeamMemberExemptUpdate)
		r.Post("/team/{id}/delete", h.handleTeamMemberDelete)
		// Security review follow-up: every user-management
		// mutation is r.Post so a phishing link or a stray
		// `<img src="/team/users/X/approve">` from a logged-in
		// admin's browser cannot silently approve / deny /
		// deactivate / reactivate a user. Each handler still
		// has an internal method check as defense-in-depth, but
		// the route table now refuses the wrong method before
		// the handler runs.
		r.Post("/team/users/{id}/admin", h.handleUserAdminUpdate)
		r.Post("/team/users/{id}/approve", h.handleUserApprove)
		r.Post("/team/users/{id}/deny", h.handleUserDeny)
		r.Post("/team/users/{id}/deactivate", h.handleUserDeactivate)
		r.Post("/team/users/{id}/reactivate", h.handleUserReactivate)
		// /schedule/generate is a heavy DB mutation; the GET
		// path on this route used to be an unauthenticated
		// mutation vector (any GET would trigger a regen).
		r.Get("/schedule/generate", h.handleScheduleGenerate)
		r.Post("/schedule/generate", h.handleScheduleGenerate)
		r.Get("/admin/database/backup", h.handleDatabaseBackup)
		r.Get("/admin/database/restore", h.handleDatabaseRestore)
		r.Post("/admin/database/restore", h.handleDatabaseRestorePost)
		r.Get("/calendar/subscriptions", h.handleCalendarSubscriptions)
		// The page has no POST of its own: the form on it posts to the
		// cleanup route below. A POST on the page itself would render
		// the page again and change nothing.
		r.Post("/calendar/subscriptions/cleanup", h.handleCalendarSubscriptionsCleanup)
		r.Post("/swaps/{id}/delete", h.handleSwapAdminDelete)
		r.Get("/admin/wfh", h.handleWFHAdminPage)
		// The workplace dates people must not miss: the deadline for
		// proposing leave, the day the office closes. The admin adds,
		// edits and removes them at runtime.
		r.Get("/admin/dates", h.handleSignificantDatesPage)
		r.Post("/admin/dates", h.handleSignificantDatesCreate)
		r.Post("/admin/dates/{id}", h.handleSignificantDatesUpdate)
		r.Post("/admin/dates/{id}/delete", h.handleSignificantDatesDelete)
		// The leave approval queue: pending leave requests with the
		// on-site guidance needed to decide them.
		r.Get("/admin/leave/queue", h.handleLeaveProposalQueue)
		r.Post("/leave/proposals/{id}/approve", h.handleLeaveProposalApprove)
		r.Post("/leave/proposals/{id}/deny", h.handleLeaveProposalDeny)
		r.Post("/admin/wfh/{id}/reassign", h.handleWFHAdminReassign)
		r.Post("/admin/wfh/settle", h.handleWFHAdminSettle)
		r.Get("/admin/wfh/purge", h.handleWFHPurge)
		r.Post("/admin/wfh/purge", h.handleWFHPurge)
		// Admin override: set a member's WFH for a day or a range of
		// days, and clear it again. The set replaces the old
		// today-only "mark" action, and the clear replaces both the
		// id-based withdraw and the "unmark" route: one write path
		// instead of three.
		r.Post("/admin/wfh/set", h.handleAdminWFHSet)
		r.Post("/admin/wfh/clear", h.handleAdminWFHClear)
	})
}

// registerDevelopmentRoutes adds development-specific routes.
func (h *Handler) registerDevelopmentRoutes() {
	if h.authManager == nil {
		return
	}

	// Check if this is a fake provider.
	provider, err := h.authManager.GetProvider("fake")
	if err != nil || provider == nil {
		return
	}

	// Override the login view to show development mode message.
	h.router.HandleFunc("/login", h.handleDevelopmentLogin)
}

func (h *Handler) handleDevelopmentLogin(w http.ResponseWriter, r *http.Request) {
	// Check if already logged in.
	if h.isUserLoggedIn(r) {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}

	// Show development mode login page.
	h.renderDevelopmentLogin(w, r.Context())
}

func (h *Handler) isUserLoggedIn(r *http.Request) bool {
	token, err := h.authManager.GetSessionManager().GetSessionCookie(r)
	if err != nil {
		return false
	}

	_, err = h.authManager.GetSessionManager().ValidateSession(r.Context(), token)
	return err == nil
}

func (h *Handler) renderDevelopmentLogin(w http.ResponseWriter, ctx context.Context) {
	w.Header().Set("Content-Type", "text/html")
	users, err := h.authManager.GetDevelopmentUsers(ctx)
	if err != nil {
		users = nil
	}
	// Use shared HTML from auth package to eliminate duplication.
	_, _ = w.Write([]byte(auth.GetDevelopmentLoginHTMLWithUsers(users)))
}

// Router returns the underlying chi router.
func (h *Handler) Router() *chi.Mux {
	return h.router
}

// Calendar feed rate limit. Each request walks ~90 days of presence
// data (a materialiser pass and a seat-cap picker pass per date), and
// the routes are public, so an unbounded poller is both a cheap way to
// burn the single SQLite writer and a way to keep the whole team's
// calendars from refreshing. The numbers are generous for real
// clients: Google and Outlook poll each feed about hourly and
// occasionally retry in a burst.
const (
	calendarFeedRateBurst     = 30
	calendarFeedRatePerSecond = 1.0
)

// browserErrorRateBurst is the bucket capacity for the browser error
// endpoint, and browserErrorRatePerSecond its refill. A page with a
// broken script reports a handful of failures; the endpoint is public,
// so one client must not be able to fill the tracker.
const (
	browserErrorRateBurst     = 10
	browserErrorRatePerSecond = 10.0 / 60.0
)

// feedRateLimit rate limits a calendar feed request on the handler's
// bucket.
//
// The bucket is read per request: the routes are registered when the
// handler is built, and the server installs its own bucket after
// that — the web feeds and the API feed must share one allowance per
// subscription token.
func (h *Handler) feedRateLimit(keyFunc func(*http.Request) string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ratelimit.MiddlewareWithKey(h.feedLimiter, keyFunc, next).ServeHTTP(w, r)
		})
	}
}

// feedTokenFromPath returns the subscription token segment of a
// calendar feed path ("/calendar/<token>/..."), or the whole path when
// it does not have the expected shape — so an unrecognized URL still
// gets a bucket of its own instead of sharing one.
func feedTokenFromPath(path string) string {
	trimmed := strings.TrimPrefix(path, "/calendar/")
	if trimmed == path {
		return path
	}
	token, _, _ := strings.Cut(trimmed, "/")
	return token
}
