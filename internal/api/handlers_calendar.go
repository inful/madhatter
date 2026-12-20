package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"
	"github.com/inful/madhatter/internal/auth"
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

	token, err := s.db.CreateCalendarSubscription(ctx, memberID)
	if err != nil {
		return nil, huma.Error500InternalServerError("Failed to create calendar subscription", err)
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

func (s *Server) handleCalendarICS(w http.ResponseWriter, r *http.Request) {
	token := chi.URLParam(r, "token")

	member, err := s.db.GetMemberByToken(r.Context(), token)
	if err != nil {
		http.Error(w, "Invalid token", http.StatusNotFound)
		return
	}

	// Get upcoming assignments
	assignments, err := s.db.GetUpcomingAssignments(r.Context(), member.ID, calendarDaysLookahead)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// Generate ICS content
	ics := "BEGIN:VCALENDAR\r\n"
	ics += "VERSION:2.0\r\n"
	ics += "PRODID:-//Support Rota//EN\r\n"
	ics += "CALSCALE:GREGORIAN\r\n"

	var icsSb strings.Builder
	for _, a := range assignments {
		eventDate, _ := time.Parse("2006-01-02", a.Date)
		endDate := eventDate.AddDate(0, 0, 1)
		icsSb.WriteString("BEGIN:VEVENT\r\n")
		icsSb.WriteString("UID:" + a.ID + "@supportrota\r\n")
		icsSb.WriteString("DTSTAMP:" + time.Now().Format("20060102T150405Z") + "\r\n")
		icsSb.WriteString("DTSTART;VALUE=DATE:" + eventDate.Format("20060102") + "\r\n")
		icsSb.WriteString("DTEND;VALUE=DATE:" + endDate.Format("20060102") + "\r\n")
		summary := "HAT day (" + member.Name + ")"
		if a.IsCover {
			summary += " (COVER)"
		}
		icsSb.WriteString("SUMMARY:" + summary + "\r\n")
		icsSb.WriteString("TRANSP:TRANSPARENT\r\n")
		if a.IsCover {
			icsSb.WriteString("DESCRIPTION:Support duty (cover)\r\n")
		} else {
			icsSb.WriteString("DESCRIPTION:Support duty\r\n")
		}
		icsSb.WriteString("END:VEVENT\r\n")
	}
	ics += icsSb.String()

	ics += "END:VCALENDAR\r\n"

	// Record the use. Without it a subscription that is only ever
	// read through the API looks unused and is collected by the
	// stale-subscription cleanup.
	_ = s.db.TouchRotaSubscription(r.Context(), token)

	w.Header().Set("Content-Type", "text/calendar")
	w.Header().Set("Content-Disposition", "attachment; filename=\"support-rota-"+member.Name+".ics\"")
	if _, err := w.Write([]byte(ics)); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
}
