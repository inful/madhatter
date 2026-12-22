package web

import (
	"context"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/calendar"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/envutil"
	"github.com/inful/madhatter/internal/significantdates"
)

// PublicOrigin returns the origin the absolute URLs handed to the
// client are built from.
//
// The operator tells the app which origin the team visits
// (NOTIFY_PUBLIC_BASE_URL -- the same origin the notification links
// use). Unset means "the origin the client used", which is what the
// app answers with otherwise.
//
// The subscription URLs carry the member's feed token, so the origin
// they name is worth being sure about: a host the client chose would
// point that token at another origin.
func PublicOrigin(r *http.Request) string {
	if configured := strings.TrimSuffix(envutil.String("NOTIFY_PUBLIC_BASE_URL", ""), "/"); configured != "" {
		return configured
	}
	return BaseURLFromRequest(r)
}

// setSubscriptionURLs populates the calendar/meetings URL template data for a given token.
func setSubscriptionURLs(r *http.Request, token string, data map[string]any) {
	base := PublicOrigin(r)
	data["Token"] = token
	data["CalendarURL"] = base + "/calendar/" + token + "/ics"
	data["TeamCalendarURL"] = base + "/calendar/" + token + "/team.ics"
	data["MeetingsCalendarURL"] = base + "/calendar/" + token + "/meetings.ics"
	data["CalendarWebcalURL"] = webcalSubscriptionURL(base, "/calendar/"+token+"/ics")
	data["TeamCalendarWebcalURL"] = webcalSubscriptionURL(base, "/calendar/"+token+"/team.ics")
	data["MeetingsCalendarWebcalURL"] = webcalSubscriptionURL(base, "/calendar/"+token+"/meetings.ics")
	data["CalendarOutlookURL"] = outlookSubscriptionURL(base, "/calendar/"+token+"/ics", "HAT Days")
	data["TeamCalendarOutlookURL"] = outlookSubscriptionURL(base, "/calendar/"+token+"/team.ics", "HAT Days (Rest of Team)")
	data["MeetingsCalendarOutlookURL"] = outlookSubscriptionURL(base, "/calendar/"+token+"/meetings.ics", "Shuffles")
	data["CalendarGoogleURL"] = googleSubscriptionURL(base, "/calendar/"+token+"/ics")
	data["TeamCalendarGoogleURL"] = googleSubscriptionURL(base, "/calendar/"+token+"/team.ics")
	data["MeetingsCalendarGoogleURL"] = googleSubscriptionURL(base, "/calendar/"+token+"/meetings.ics")
}

// handleCalendarAdminPost handles the admin-only POST to create a subscription for another member.
func (h *Handler) handleCalendarAdminPost(w http.ResponseWriter, r *http.Request, data map[string]any) {
	if err := r.ParseForm(); err != nil {
		httpError(w, r, http.StatusBadRequest, "Invalid request.", err)
		return
	}

	token, err := h.db.CreateCalendarSubscription(r.Context(), r.PostForm.Get("member_id"))
	if err != nil {
		// A member id that is not on file is the admin's mistake, not a
		// server fault: they picked a member who has left.
		if errors.Is(err, database.ErrMemberNotFound) {
			httpError(w, r, http.StatusBadRequest, "That team member is not on file.", err)
			return
		}
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	setSubscriptionURLs(r, token, data)
	data["AdminCreated"] = true

	members, err := h.db.GetActiveTeamMembers(r.Context())
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	data["Members"] = members

	if err := h.tmpl.ExecuteTemplate(w, "calendar.html", data); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
	}
}

// loadUserSubscription resolves the logged-in user's team member record and populates
// subscription URL data, auto-creating a subscription if none exists.
func (h *Handler) loadUserSubscription(r *http.Request, email string, data map[string]any) {
	member, err := h.db.GetMemberByEmail(r.Context(), email)
	if err != nil {
		return
	}

	subs, err := h.db.GetSubscriptionsByMemberID(r.Context(), member.ID)
	if err != nil || len(subs) == 0 {
		token, createErr := h.db.CreateCalendarSubscription(r.Context(), member.ID)
		if createErr == nil {
			setSubscriptionURLs(r, token, data)
		}

		return
	}

	setSubscriptionURLs(r, subs[0].Token, data)
}

func (h *Handler) handleCalendar(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	isAdmin := false
	data := map[string]any{
		"Template": "calendar",
	}

	user, loggedIn := auth.GetUserFromContext(ctx)
	if loggedIn {
		data["User"] = user
		isAdmin = auth.IsAdminSession(user)
		data["IsAdmin"] = isAdmin
	}

	if r.Method == http.MethodPost {
		if !isAdmin {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}

		h.handleCalendarAdminPost(w, r, data)
		return
	}

	if loggedIn {
		h.loadUserSubscription(r, user.Email, data)
	}

	if isAdmin {
		members, err := h.db.GetActiveTeamMembers(ctx)
		if err != nil {
			httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
			return
		}

		data["Members"] = members
	}

	// The page carries the member's feed token, in the subscription
	// URLs. A cache that stored it would hand the token to the next
	// reader.
	w.Header().Set("Cache-Control", "no-store")

	if err := h.tmpl.ExecuteTemplate(w, "calendar.html", data); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
	}
}

func webcalSubscriptionURL(baseURL string, path string) template.URL {
	webcalBaseURL := webcalBaseURLFromOrigin(baseURL)
	webcalBase, err := url.Parse(webcalBaseURL)
	if err != nil || webcalBase.Scheme != "webcal" || webcalBase.Host == "" || webcalBase.User != nil {
		// Fall back to the normal base URL rather than emitting a broken link.
		fallbackBase, err := url.Parse(baseURL)
		if err != nil {
			return ""
		}
		fallbackBase.Path = path
		fallbackBase.RawQuery = ""
		fallbackBase.Fragment = ""

		//nolint:gosec // Constructed from validated/derived base URL and internal path.
		return template.URL(fallbackBase.String())
	}

	webcalBase.Path = path
	webcalBase.RawQuery = ""
	webcalBase.Fragment = ""

	//nolint:gosec // Constructed from validated scheme+host and internal path.
	return template.URL(webcalBase.String())
}

func outlookSubscriptionURL(baseURL string, path string, calendarName string) template.URL {
	base, err := url.Parse(baseURL)
	if err != nil || base.Host == "" || base.User != nil {
		return ""
	}

	base.Scheme = schemeHTTPS
	base.Path = path
	base.RawQuery = ""
	base.Fragment = ""

	// Use the addfromweb endpoint to trigger a calendar subscription rather than
	// event creation. The deeplink/compose?rru=addsubscription format is no longer
	// reliable and may open the event composer instead.
	outlookURL, err := url.Parse("https://outlook.office.com/calendar/0/addfromweb")
	if err != nil {
		return ""
	}

	query := outlookURL.Query()
	query.Set("url", base.String())
	query.Set("name", calendarName)
	outlookURL.RawQuery = query.Encode()

	//nolint:gosec // Constructed from trusted URL parts and encoded query values.
	return template.URL(outlookURL.String())
}

func googleSubscriptionURL(baseURL string, path string) template.URL {
	// Google Calendar's render?cid= endpoint accepts a webcal:// or https:// URL and
	// opens the "Add calendar" dialog with it prefilled. The /r/settings/addbyurl
	// page does not support prefilling via query parameter.
	webcalURL := webcalSubscriptionURL(baseURL, path)
	if webcalURL == "" {
		return ""
	}

	googleURL, err := url.Parse("https://calendar.google.com/calendar/render")
	if err != nil {
		return ""
	}

	query := googleURL.Query()
	query.Set("cid", string(webcalURL))
	googleURL.RawQuery = query.Encode()

	//nolint:gosec // Constructed from trusted URL parts and encoded query values.
	return template.URL(googleURL.String())
}

func (h *Handler) handleCalendarICS(w http.ResponseWriter, r *http.Request) {
	// Get token from URL.
	token := chi.URLParam(r, "token")
	if token == "" {
		http.Error(w, "Token required", http.StatusBadRequest)
		return
	}

	opts := h.buildSupportCalendarOptions(r.Context(), defaultCalendarLookaheadDays)

	// Generate ICS content using new calendar library.
	icsContent, err := calendar.GenerateICalForTokenWithOptions(
		r.Context(),
		h.db,
		token,
		defaultCalendarLookaheadDays,
		opts,
	)
	if err != nil {
		httpError(w, r, http.StatusNotFound, "Not found.", err)
		return
	}

	// Record that this subscription was used for the rota calendar.
	_ = h.db.TouchRotaSubscription(r.Context(), token)

	// Set headers for calendar download.
	w.Header().Set("Content-Type", "text/calendar")
	w.Header().Set("Content-Disposition", "attachment; filename=\"support-rota.ics\"")
	w.Header().Set("Cache-Control", "no-cache")

	// Write ICS content.
	_, _ = w.Write([]byte(icsContent)) // #nosec G705 -- ICS content is generated server-side and served as text/calendar.
}

// buildSupportCalendarOptions assembles the SupportCalendarOptions from
// the operator's environment variables and the wired-in holiday
// lookup. The same options are reused by the team-calendar
// handler so behavior is consistent.
//
// The WFH service is deliberately NOT wired in as the calendar's
// materializer, picker or co-presence writer: a feed download is a
// GET, and the calendar takes the read-only presence snapshot. The WFH
// scheduler owns materialization and assignment.
//
// The Birthday probe (db.GetActiveMembersWithBirthdates) is fetched
// once per request unless CALENDAR_BIRTHDAYS_ENABLED is set to
// \"false\". Operators who want a leaner feed (no birthday VEVENTs)
// can flip the gate; an empty Birthdays slice is the same code
// path as the gate being disabled — the generator emits no
// birthday VEVENTs.
//
// lookaheadDays is the window of the feed these options are built
// for: the significant dates are asked for in this feed's own window,
// so the generator's window and the handler's never disagree.
func (h *Handler) buildSupportCalendarOptions(ctx context.Context, lookaheadDays int) calendar.SupportCalendarOptions {
	opts := calendar.SupportCalendarOptions{
		SupportDayLinks:                   calendar.ParseMeetingLinks(os.Getenv("SUPPORT_DAY_LINKS")),
		WithAlarm:                         true,
		ShuffleSeed:                       os.Getenv("SUPPORT_DAY_SHUFFLE_SEED"),
		HolidayLookup:                     h.holidayLookup,
		SupportAssignmentTemplateTextPath: os.Getenv("SUPPORT_ASSIGNMENT_TEMPLATE_TEXT_PATH"),
		SupportAssignmentTemplateHTMLPath: os.Getenv("SUPPORT_ASSIGNMENT_TEMPLATE_HTML_PATH"),
		LeaveTemplateTextPath:             os.Getenv("LEAVE_TEMPLATE_TEXT_PATH"),
		LeaveTemplateHTMLPath:             os.Getenv("LEAVE_TEMPLATE_HTML_PATH"),
		HolidayTemplateTextPath:           os.Getenv("HOLIDAY_TEMPLATE_TEXT_PATH"),
		HolidayTemplateHTMLPath:           os.Getenv("HOLIDAY_TEMPLATE_HTML_PATH"),
		BirthdayTemplateTextPath:          os.Getenv("BIRTHDAY_TEMPLATE_TEXT_PATH"),
		BirthdayTemplateHTMLPath:          os.Getenv("BIRTHDAY_TEMPLATE_HTML_PATH"),
	}
	if envutil.Bool("CALENDAR_BIRTHDAYS_ENABLED", true) {
		if bdays, bErr := h.db.GetActiveMembersWithBirthdates(ctx); bErr != nil {
			// Birthday probe is best-effort — log and continue
			// with no birthdays. The feed still renders
			// HAT/leave/WFH/holiday events; only the birthday
			// VEVENTs are dropped. (This mirrors the dashboard
			// birthday probe's soft-fail policy.)
			slog.WarnContext(ctx, "birthday probe failed; calendar feed will omit birthday events", "error", bErr)
		} else {
			opts.Birthdays = bdays
		}
	}
	h.addSignificantDatesToOptions(ctx, &opts, lookaheadDays)
	return opts
}

// addSignificantDatesToOptions fills the options with the
// significant dates inside the feed's window: the deadlines and other
// workplace dates people must not miss.
//
// A calendar is a forward-looking surface, so an occurrence belongs in
// it whether or not its banner has appeared yet — which is why the
// feed asks for its own window rather than for the visible ones.
// The probe is best-effort: a failure drops the significant-date
// VEVENTs and nothing else.
func (h *Handler) addSignificantDatesToOptions(ctx context.Context, opts *calendar.SupportCalendarOptions, lookaheadDays int) {
	if h.significantDates == nil {
		return
	}
	now := time.Now().UTC()
	occurrences, err := h.significantDates.OccurrencesInRange(ctx, now, now.AddDate(0, 0, lookaheadDays))
	if err != nil {
		slog.WarnContext(ctx, "significant dates probe failed; calendar feed will omit significant dates", "error", err)
		return
	}
	opts.SignificantDates = significantdates.CalendarDates(occurrences)
}

// buildMeetingsOptions assembles the MeetingsOptions from the
// operator's environment variables. Used by both the .ics feed
// handler and the per-day HTML view.
func (h *Handler) buildMeetingsOptions() calendar.MeetingsOptions {
	return calendar.MeetingsOptions{
		Timezone:         os.Getenv("MEETINGS_TIMEZONE"),
		TeamsURL:         os.Getenv("MEETINGS_TEAMS_URL"),
		Links:            calendar.ParseMeetingLinks(os.Getenv("MEETINGS_LINKS")),
		MorningLinks:     calendar.ParseMeetingLinks(os.Getenv("MEETINGS_LINKS_MORNING")),
		ProjectLinks:     calendar.ParseMeetingLinks(os.Getenv("MEETINGS_LINKS_PROJECT")),
		TemplateTextPath: os.Getenv("MEETINGS_TEMPLATE_TEXT_PATH"),
		TemplateHTMLPath: os.Getenv("MEETINGS_TEMPLATE_HTML_PATH"),
	}
}

func (h *Handler) handleMeetingsCalendarICS(w http.ResponseWriter, r *http.Request) {
	// Get token from URL.
	token := chi.URLParam(r, "token")
	if token == "" {
		http.Error(w, "Token required", http.StatusBadRequest)
		return
	}

	icsContent, err := calendar.GenerateMeetingsICalForToken(
		r.Context(),
		h.db,
		token,
		defaultCalendarLookaheadDays,
		h.buildMeetingsOptions(),
		h.isBusinessDay,
	)
	if err != nil {
		httpError(w, r, http.StatusNotFound, "Not found.", err)
		return
	}

	// Record that this subscription was used for the meetings calendar.
	_ = h.db.TouchMeetingsSubscription(r.Context(), token)

	// Set headers for calendar download.
	w.Header().Set("Content-Type", "text/calendar")
	w.Header().Set("Content-Disposition", "attachment; filename=\"support-meetings.ics\"")
	w.Header().Set("Cache-Control", "no-cache")

	_, _ = w.Write([]byte(icsContent)) // #nosec G705 -- ICS content is generated server-side and served as text/calendar.
}

// handleMeetingsDayHTML renders a single date's meetings as an HTML
// page. The token is the authorization (must exist in
// calendar_subscriptions). Linked from the dashboard's schedule
// matrix date headers.
func (h *Handler) handleMeetingsDayHTML(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	token := chi.URLParam(r, "token")
	dateStr := chi.URLParam(r, "date")

	if token == "" {
		http.Error(w, "Token required", http.StatusBadRequest)
		return
	}
	if _, err := time.Parse("2006-01-02", dateStr); err != nil {
		http.Error(w, "Invalid date, expected YYYY-MM-DD", http.StatusBadRequest)
		return
	}

	// Touch the meetings subscription so the per-token "last used"
	// timestamp stays current.
	if _, err := h.db.GetMemberByToken(ctx, token); err != nil {
		http.Error(w, "Invalid token", http.StatusNotFound)
		return
	}

	day, err := calendar.GenerateMeetingsForDate(
		ctx,
		h.db,
		dateStr,
		h.buildMeetingsOptions(),
		h.isBusinessDay,
	)
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	data := map[string]any{
		"Template": "calendar_meetings_day",
		"Token":    token,
		"Date":     day.Date,
		"Meetings": day.Meetings,
	}
	if user, ok := auth.GetUserFromContext(ctx); ok {
		data["User"] = user
		data["IsAdmin"] = auth.IsAdminSession(user)
	}

	if err := h.tmpl.ExecuteTemplate(w, "calendar_meetings_day.html", data); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
	}
}

func (h *Handler) handleTeamCalendarICS(w http.ResponseWriter, r *http.Request) {
	token := chi.URLParam(r, "token")
	if token == "" {
		http.Error(w, "Token required", http.StatusBadRequest)
		return
	}

	icsContent, err := calendar.GenerateOthersICalForTokenWithOptions(
		r.Context(),
		h.db,
		token,
		defaultCalendarLookaheadDays,
		h.buildSupportCalendarOptions(r.Context(), defaultCalendarLookaheadDays),
	)
	if err != nil {
		httpError(w, r, http.StatusNotFound, "Not found.", err)
		return
	}

	_ = h.db.TouchRotaSubscription(r.Context(), token)

	w.Header().Set("Content-Type", "text/calendar")
	w.Header().Set("Content-Disposition", "attachment; filename=\"support-rota-others.ics\"")
	w.Header().Set("Cache-Control", "no-cache")

	_, _ = w.Write([]byte(icsContent)) // #nosec G705 -- ICS content is generated server-side and served as text/calendar.
}

// BaseURLFromRequest returns the externally visible origin of the
// request: the scheme and the host the client used, so an absolute
// URL handed back to the client points at the server it talked to.
//
// The X-Forwarded-* and Forwarded headers take precedence because the
// app is deployed behind a reverse proxy that terminates TLS: the
// request the app sees is plain HTTP on an internal host.
//
// It is exported because the API surface builds absolute URLs from the
// same request and used to carry its own copy of this logic. One
// helper, one answer.
func BaseURLFromRequest(r *http.Request) string {
	host := r.Host
	scheme := schemeFromRequestTLS(r)

	// The forwarded host is the proxy's claim about the host the
	// client used. It is read as before: a proxy that sets only
	// X-Forwarded-Host has to keep working.
	//
	// A client that chooses the host gets a URL pointing at its own
	// chosen origin -- self-inflicted, and no worse. The URLs that
	// carry the member's feed token are built from the configured
	// origin instead: see PublicOrigin.
	if forwarded := strings.TrimSpace(r.Header.Get("X-Forwarded-Host")); forwarded != "" {
		host = forwarded
	}

	// Reverse proxies typically forward the original scheme.
	if forwarded := strings.TrimSpace(r.Header.Get("Forwarded")); forwarded != "" {
		forwardedProto, forwardedHost := parseForwardedHeader(forwarded)
		if forwardedProto != "" {
			scheme = forwardedProto
		}
		if forwardedHost != "" {
			host = forwardedHost
		}
	} else if xfProto := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")); xfProto != "" {
		// Example: X-Forwarded-Proto: https
		scheme, _, _ = strings.Cut(xfProto, ",")
		scheme = strings.TrimSpace(scheme)
	}

	if host == "" {
		// Best-effort fallback; should be rare.
		host = "localhost"
	}

	return scheme + "://" + host
}

func webcalBaseURLFromOrigin(baseURL string) string {
	u, err := url.Parse(baseURL)
	if err != nil {
		return "webcal://" + strings.TrimPrefix(strings.TrimPrefix(baseURL, "https://"), "http://")
	}
	if u.Host == "" {
		return "webcal://" + strings.TrimPrefix(strings.TrimPrefix(baseURL, "https://"), "http://")
	}
	return "webcal://" + u.Host
}

func schemeFromRequestTLS(r *http.Request) string {
	if r.TLS != nil {
		return "https"
	}
	return "http"
}

func parseForwardedHeader(headerValue string) (proto string, host string) {
	const maxSplitParts = 2

	// Example: Forwarded: for=1.2.3.4;proto=https;host=example.com
	first, _, _ := strings.Cut(headerValue, ",")
	for part := range strings.SplitSeq(first, ";") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", maxSplitParts)
		if len(kv) != maxSplitParts {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(kv[0]))
		value := strings.Trim(strings.TrimSpace(kv[1]), "\"")
		switch key {
		case "proto":
			if value != "" {
				proto = value
			}
		case "host":
			if value != "" {
				host = value
			}
		}
	}

	return proto, host
}

// defaultStaleSubscriptionDays is the default number of days of inactivity before a
// subscription is considered stale. Admins can override via the cleanup form.
const defaultStaleSubscriptionDays = 90

func (h *Handler) renderCalendarSubscriptionsPage(w http.ResponseWriter, r *http.Request, staleDays int, deleted int64) {
	ctx := r.Context()

	data := map[string]any{
		"Template":         "calendar_subscriptions",
		"DefaultStaleDays": staleDays,
	}

	if deleted > 0 {
		data["Deleted"] = deleted
	}

	if user, ok := auth.GetUserFromContext(ctx); ok {
		data["User"] = user
		data["IsAdmin"] = auth.IsAdminSession(user)
	}

	subs, err := h.db.GetAllSubscriptions(ctx)
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	data["Subscriptions"] = subs

	if err := h.tmpl.ExecuteTemplate(w, "calendar_subscriptions.html", data); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
	}
}

func (h *Handler) handleCalendarSubscriptions(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdminSession(w, r) {
		return
	}

	h.renderCalendarSubscriptionsPage(w, r, defaultStaleSubscriptionDays, 0)
}

func (h *Handler) handleCalendarSubscriptionsCleanup(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if !h.requireAdminSession(w, r) {
		return
	}

	if err := r.ParseForm(); err != nil {
		httpError(w, r, http.StatusBadRequest, "Invalid request.", err)
		return
	}

	days := defaultStaleSubscriptionDays
	if v := strings.TrimSpace(r.PostForm.Get("days")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			days = n
		}
	}

	// UTC: the app's day is the UTC day, and the subscription
	// timestamps are UTC.
	cutoff := time.Now().UTC().AddDate(0, 0, -days)
	deleted, err := h.db.DeleteStaleSubscriptions(ctx, cutoff)
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	h.renderCalendarSubscriptionsPage(w, r, days, deleted)
}
