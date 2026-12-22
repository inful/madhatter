package api

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"
	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/calendar"
	"github.com/inful/madhatter/internal/envutil"
	"github.com/inful/madhatter/internal/significantdates"
	"github.com/inful/madhatter/internal/web"
)

type SubscribeCalendarInput struct {
	Body struct {
		MemberID string `json:"member_id"`
	}
}

type SubscribeCalendarOutput struct {
	Body struct {
		Token       string `json:"token"`
		CalendarURL string `json:"calendar_url"`
		Message     string `json:"message"`
	}
}

// handleSubscribeCalendar creates a calendar subscription for the
// caller.
//
// The subscription is a feed token for a member's rota, and the feed
// itself is public: a token is a read key. So the member is the
// session's own for everyone but an admin — the same
// create-with-owner rule the web form and the leave endpoint
// follow. A non-admin that posts somebody else's member id gets a
// subscription for their own member instead.
func (s *Server) handleSubscribeCalendar(ctx context.Context, input *SubscribeCalendarInput) (*SubscribeCalendarOutput, error) {
	// Check authentication
	if s.authMiddleware == nil {
		return nil, huma.Error503ServiceUnavailable("Authentication not available")
	}

	// Get user from context using middleware's context key
	user, ok := auth.GetUserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("Authentication required")
	}

	memberID := input.Body.MemberID
	if !auth.IsAdminSession(user) {
		self, err := s.resolveAPIMemberID(ctx)
		if err != nil {
			return nil, err
		}
		memberID = self
	}

	// The member's existing feed is reused: every subscription row is
	// a live, publicly-readable URL whose token is the only auth, and
	// the rows are only reaped by the admin-triggered cleanup — 90
	// days later. Minting a new one per call left a member with a
	// feed URL per call. The web path reuses it too.
	token := ""
	subs, err := s.db.GetSubscriptionsByMemberID(ctx, memberID)
	if err != nil {
		return nil, internalError(ctx, "Failed to read the calendar subscriptions", err)
	}
	if len(subs) > 0 {
		token = subs[0].Token
	} else {
		token, err = s.db.CreateCalendarSubscription(ctx, memberID)
		if err != nil {
			return nil, internalError(ctx, "Failed to create calendar subscription", err)
		}
	}

	resp := &SubscribeCalendarOutput{}
	resp.Body.Token = token
	// The URL must point at the server the client talked to — a
	// hardcoded localhost resolves nowhere for every deployment that
	// is not on the developer's laptop.
	resp.Body.CalendarURL = apiBaseURL(ctx) + "/api/v1/calendar/" + token + "/ics"
	resp.Body.Message = "Calendar subscription created"
	return resp, nil
}

// handleCalendarICS serves the rota feed for a subscription token.
//
// The body comes from the shared generator
// (calendar.GenerateICalForTokenWithOptions), the same one the web
// feed uses. The API used to hand-roll its own ICS body, and two
// things went wrong with it: it never suppressed the covered
// originals, so a member's feed announced "HAT day (Alice)" on a day
// Bob covered for her, and it concatenated the member's name into the
// SUMMARY line without sanitizing it.
func (s *Server) handleCalendarICS(w http.ResponseWriter, r *http.Request) {
	token := chi.URLParam(r, "token")
	if token == "" {
		http.Error(w, "Token required", http.StatusBadRequest)
		return
	}

	icsContent, err := calendar.GenerateICalForTokenWithOptions(
		r.Context(),
		s.db,
		token,
		calendarDaysLookahead,
		s.buildSupportCalendarOptions(r.Context(), calendarDaysLookahead),
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "Invalid token", http.StatusNotFound)
			return
		}
		plainError(r.Context(), w, http.StatusInternalServerError, "Failed to generate the calendar feed.", err)
		return
	}

	// Record the use. Without it a subscription that is only ever
	// read through the API looks unused and is collected by the
	// stale-subscription cleanup.
	_ = s.db.TouchRotaSubscription(r.Context(), token)

	w.Header().Set("Content-Type", "text/calendar")
	w.Header().Set("Content-Disposition", "attachment; filename=\"support-rota.ics\"")
	w.Header().Set("Cache-Control", "no-cache")
	if _, err := w.Write([]byte(icsContent)); err != nil { // #nosec G705 -- ICS content is generated server-side and served as text/calendar.
		// The response has started, so there is no body left to
		// refuse with: the cause goes to the log.
		slog.ErrorContext(r.Context(), "failed to write the calendar feed", "error", err)
		return
	}
}

// buildSupportCalendarOptions assembles the SupportCalendarOptions for
// the API's feed from the operator's environment variables and the
// wired-in materialiser and holiday lookup.
//
// The web handler assembles the same options (internal/web's
// buildSupportCalendarOptions), so the API's feed and the web's feed
// for the same token are the same calendar: the same templates, the
// same alarms, the same holidays and the same per-day presence
// snapshot.
//
// lookaheadDays is the window of the feed these options are built
// for: the significant dates are asked for in this feed's own window,
// so the generator's window and the handler's never disagree.
func (s *Server) buildSupportCalendarOptions(ctx context.Context, lookaheadDays int) calendar.SupportCalendarOptions {
	opts := calendar.SupportCalendarOptions{
		SupportDayLinks:                   calendar.ParseMeetingLinks(os.Getenv("SUPPORT_DAY_LINKS")),
		WithAlarm:                         true,
		ShuffleSeed:                       os.Getenv("SUPPORT_DAY_SHUFFLE_SEED"),
		SupportAssignmentTemplateTextPath: os.Getenv("SUPPORT_ASSIGNMENT_TEMPLATE_TEXT_PATH"),
		SupportAssignmentTemplateHTMLPath: os.Getenv("SUPPORT_ASSIGNMENT_TEMPLATE_HTML_PATH"),
		LeaveTemplateTextPath:             os.Getenv("LEAVE_TEMPLATE_TEXT_PATH"),
		LeaveTemplateHTMLPath:             os.Getenv("LEAVE_TEMPLATE_HTML_PATH"),
		HolidayTemplateTextPath:           os.Getenv("HOLIDAY_TEMPLATE_TEXT_PATH"),
		HolidayTemplateHTMLPath:           os.Getenv("HOLIDAY_TEMPLATE_HTML_PATH"),
		BirthdayTemplateTextPath:          os.Getenv("BIRTHDAY_TEMPLATE_TEXT_PATH"),
		BirthdayTemplateHTMLPath:          os.Getenv("BIRTHDAY_TEMPLATE_HTML_PATH"),
	}
	if s.holidayService != nil {
		opts.HolidayLookup = web.NewHolidayLookup(s.holidayService)
	}
	// The WFH settlement hooks (the recurring materialiser, the
	// seat-cap picker, the co-presence writer) are deliberately NOT
	// wired here: a feed download is a GET, and the WFH scheduler
	// owns those writes — it runs them every 15 minutes. The feed
	// reads what the scheduler wrote.
	if envutil.Bool("CALENDAR_BIRTHDAYS_ENABLED", true) {
		// The birthday probe is best-effort: a failure drops the
		// birthday VEVENTs and nothing else.
		if bdays, bErr := s.db.GetActiveMembersWithBirthdates(ctx); bErr != nil {
			slog.WarnContext(ctx, "birthday probe failed; calendar feed will omit birthday events", "error", bErr)
		} else {
			opts.Birthdays = bdays
		}
	}
	s.addSignificantDatesToOptions(ctx, &opts, lookaheadDays)
	return opts
}

// addSignificantDatesToOptions fills the options with the
// significant dates inside the feed's window: the deadlines and other
// workplace dates people must not miss.
//
// The probe is best-effort: a failure drops the significant-date
// VEVENTs and nothing else.
func (s *Server) addSignificantDatesToOptions(ctx context.Context, opts *calendar.SupportCalendarOptions, lookaheadDays int) {
	if s.significantDates == nil {
		return
	}
	now := time.Now().UTC()
	occurrences, err := s.significantDates.OccurrencesInRange(ctx, now, now.AddDate(0, 0, lookaheadDays))
	if err != nil {
		slog.WarnContext(ctx, "significant dates probe failed; calendar feed will omit significant dates", "error", err)
		return
	}
	opts.SignificantDates = significantdates.CalendarDates(occurrences)
}
