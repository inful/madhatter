package calendar

import (
	"context"
	"fmt"
	"hash/fnv"
	"html/template"
	"strings"
	texttemplate "text/template"
	"time"
	"unicode"

	ics "github.com/arran4/golang-ical"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/dates"
	"github.com/inful/madhatter/internal/rota"
)

// titleCase converts a string to title case without using deprecated strings.Title.
func titleCase(s string) string {
	if s == "" {
		return s
	}

	// Split by spaces and capitalise each word
	words := strings.Fields(s)
	for i, word := range words {
		if len(word) > 0 {
			// Convert first rune to upper case, rest to lower
			runes := []rune(word)
			runes[0] = unicode.ToUpper(runes[0])
			for j := 1; j < len(runes); j++ {
				runes[j] = unicode.ToLower(runes[j])
			}
			words[i] = string(runes)
		}
	}
	return strings.Join(words, " ")
}

// sanitizeICalText strips characters that could be used to
// forge a new ICS line when the input is concatenated into a
// SUMMARY / DESCRIPTION field. The two threats are:
//
//   - CRLF injection: a member name like "Alice\r\nSUMMARY:
//     forged" would otherwise produce two ICS lines. Calendar
//     clients that don't strictly validate the ICS grammar
//     could render the forged line as a separate event.
//   - NUL byte truncation: some legacy calendar clients stop
//     rendering at the first NUL byte, which lets a payload
//     hide trailing content.
//
// The fix has two parts. Line-break characters (\r, \n, \t)
// are replaced with single spaces so the multi-line input
// becomes a single-line string. NUL is removed entirely (not
// replaced with a space) since it carries no displayable
// content and would otherwise visually merge surrounding
// characters. The result is then collapsed to remove
// double-spaces left by the replacement.
//
// Security review finding #7: this is the defense-in-depth
// side of the form-layer control-character check in
// web/team_handlers.go. Even if a CRLF reaches the generator
// (via direct DB write, future API, etc.), it cannot produce
// a new ICS line.
func sanitizeICalText(s string) string {
	if s == "" {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case '\r', '\n', '\t':
			b.WriteByte(' ')
		case '\x00':
			// Drop the byte entirely; merging two
			// displayable characters around a NUL would
			// change the visual content.
		default:
			b.WriteRune(r)
		}
	}
	out := b.String()
	for {
		collapsed := strings.ReplaceAll(out, "  ", " ")
		if collapsed == out {
			return collapsed
		}
		out = collapsed
	}
}

// ICalGenerator handles iCalendar (.ics) file generation using golang-ical library.
type ICalGenerator struct {
	calendar *ics.Calendar

	supportDayLinks []MeetingLink
	withAlarm       bool

	supportAssignmentTextTemplate *texttemplate.Template
	supportAssignmentHTMLTemplate *template.Template
	leaveTextTemplate             *texttemplate.Template
	leaveHTMLTemplate             *template.Template
	holidayTextTemplate           *texttemplate.Template
	holidayHTMLTemplate           *template.Template
	wfhTextTemplate               *texttemplate.Template
	wfhHTMLTemplate               *template.Template
	birthdayTextTemplate          *texttemplate.Template
	birthdayHTMLTemplate          *template.Template
}

type SupportCalendarOptions struct {
	SupportDayLinks []MeetingLink
	WithAlarm       bool

	// ShuffleSeed drives the per-day stable randomisation in the
	// snapshot. Empty = built-in default.
	ShuffleSeed string

	// HolidayLookup, when non-nil, supplies the holiday name for a
	// given date in the snapshot. nil is allowed (every date is
	// non-holiday).
	HolidayLookup HolidayLookup

	// Template overrides. Empty values fall back to built-in defaults
	// that reproduce today's hard-coded output exactly.
	SupportAssignmentTemplateTextPath string
	SupportAssignmentTemplateHTMLPath string
	LeaveTemplateTextPath             string
	LeaveTemplateHTMLPath             string
	HolidayTemplateTextPath           string
	HolidayTemplateHTMLPath           string
	WFHTemplateTextPath               string
	WFHTemplateHTMLPath               string
	BirthdayTemplateTextPath          string
	BirthdayTemplateHTMLPath          string

	// Birthdays carries the calendar-side birthday probe
	// (#60 follow-up): every active member whose birthdate is
	// set. The Handler populates this by calling
	// db.GetActiveMembersWithBirthdates; the generator walks
	// the slice once per feed and emits one recurring VEVENT
	// per member (RRULE:FREQ=YEARLY). Empty slice = no birthday
	// events, so the operator can disable the feature by
	// refusing to populate this field (e.g. on
	// CALENDAR_BIRTHDAYS_ENABLED=false).
	Birthdays []database.CalendarBirthday

	// LeaveRecords carries the leave the generator renders as leave
	// VEVENTs. The public generator functions fill it from the
	// database; the web layer leaves it empty.
	LeaveRecords []database.LeaveRecord

	// Holidays carries the holidays in the feed's window. Each one
	// becomes an "Office Closed" VEVENT. The generator functions fill
	// it from the HolidayLookup; the web layer leaves it empty.
	Holidays []CalendarHoliday

	// SignificantDates carries the significant dates that fall inside
	// the feed's window. Each one becomes an all-day VEVENT. The
	// handler that fills this slice asks the significant-dates
	// service for the occurrences in its own window, so the
	// generator's window and the handler's never disagree.
	SignificantDates []CalendarSignificantDate
}

// CalendarSignificantDate is one significant date inside a feed's
// window: the title and description the operator wrote, and the day
// it falls on.
//
// ID is the configured item's id. It reaches the event's UID, so two
// items with the same text on the same day are two events and not
// one — a calendar client keeps one event per UID.
type CalendarSignificantDate struct {
	ID          string
	Title       string
	Description string
	Date        string // "2006-01-02"
}

// CalendarHoliday is one holiday in a feed's window: the name the
// operator's holiday feed gave it and the day it falls on.
type CalendarHoliday struct {
	Date string // "2006-01-02"
	Name string
}

// NewICalGeneratorWithMetadata creates a new iCalendar generator with custom metadata.
func NewICalGeneratorWithMetadata(name, description string) *ICalGenerator {
	cal := ics.NewCalendar()
	cal.SetName(name)
	cal.SetDescription(description)
	cal.SetProductId("-//SupportRota//EN")
	cal.SetVersion("2.0")
	cal.SetCalscale("GREGORIAN")
	cal.SetMethod(ics.MethodPublish)
	cal.SetRefreshInterval("PT1H")
	cal.SetXPublishedTTL("PT1H")

	return &ICalGenerator{calendar: cal}
}

// NewICalGenerator creates a new iCalendar generator.
func NewICalGenerator() *ICalGenerator {
	return NewICalGeneratorWithMetadata(
		"Support Rota Calendar",
		"Automated support rota assignments",
	)
}

func (g *ICalGenerator) WithSupportDayLinks(links []MeetingLink) *ICalGenerator {
	g.supportDayLinks = links
	return g
}

// WithAlarm enables a 1-day advance display notification on each assignment event.
func (g *ICalGenerator) WithAlarm() *ICalGenerator {
	g.withAlarm = true
	return g
}

// WithSupportAssignmentTemplate loads the operator's text and HTML
// templates for the support-assignment event kind. Both arguments may
// be empty, in which case the built-in defaults are used.
func (g *ICalGenerator) WithSupportAssignmentTemplate(textPath, htmlPath string) (*ICalGenerator, error) {
	tmpl, err := loadSupportAssignmentText(textPath)
	if err != nil {
		return nil, err
	}
	g.supportAssignmentTextTemplate = tmpl

	htmlTmpl, err := loadSupportAssignmentHTML(htmlPath)
	if err != nil {
		return nil, err
	}
	g.supportAssignmentHTMLTemplate = htmlTmpl
	return g, nil
}

// WithLeaveTemplate loads the operator's text and HTML templates for
// the leave-event kind.
func (g *ICalGenerator) WithLeaveTemplate(textPath, htmlPath string) (*ICalGenerator, error) {
	tmpl, err := loadLeaveText(textPath)
	if err != nil {
		return nil, err
	}
	g.leaveTextTemplate = tmpl

	htmlTmpl, err := loadLeaveHTML(htmlPath)
	if err != nil {
		return nil, err
	}
	g.leaveHTMLTemplate = htmlTmpl
	return g, nil
}

// WithHolidayTemplate loads the operator's text and HTML templates for
// the holiday-event kind.
func (g *ICalGenerator) WithHolidayTemplate(textPath, htmlPath string) (*ICalGenerator, error) {
	tmpl, err := loadHolidayText(textPath)
	if err != nil {
		return nil, err
	}
	g.holidayTextTemplate = tmpl

	htmlTmpl, err := loadHolidayHTML(htmlPath)
	if err != nil {
		return nil, err
	}
	g.holidayHTMLTemplate = htmlTmpl
	return g, nil
}

// WithWFHTemplate loads the operator's text and HTML templates for
// the WFH-event kind. WFH events are per-member: a member's own
// WFH days render as all-day VEVENTs on the per-member calendar
// feed so the subscriber sees "WFH: Alice" on the day instead of
// having to consult the dashboard. Admin-marked WFH rows render
// with the same shape, distinguished by the "marked by admin"
// banner in the alt-desc.
func (g *ICalGenerator) WithWFHTemplate(textPath, htmlPath string) (*ICalGenerator, error) {
	tmpl, err := loadWFHText(textPath)
	if err != nil {
		return nil, err
	}
	g.wfhTextTemplate = tmpl

	htmlTmpl, err := loadWFHHTML(htmlPath)
	if err != nil {
		return nil, err
	}
	g.wfhHTMLTemplate = htmlTmpl
	return g, nil
}

// WithBirthdayTemplate loads the operator's text and HTML templates
// for the birthday event kind. Mirrors WithWFHTemplate so operators
// have a familiar override shape — empty string falls back to the
// built-in defaults that reproduce the standard "🎂 X's birthday"
// SUMMARY with a small alt-desc.
func (g *ICalGenerator) WithBirthdayTemplate(textPath, htmlPath string) (*ICalGenerator, error) {
	tmpl, err := loadBirthdayText(textPath)
	if err != nil {
		return nil, err
	}
	g.birthdayTextTemplate = tmpl

	htmlTmpl, err := loadBirthdayHTML(htmlPath)
	if err != nil {
		return nil, err
	}
	g.birthdayHTMLTemplate = htmlTmpl
	return g, nil
}

// resolvedSupportAssignmentTextTemplate returns the configured template
// or the built-in default.
func (g *ICalGenerator) resolvedSupportAssignmentTextTemplate() *texttemplate.Template {
	if g.supportAssignmentTextTemplate == nil {
		return defaultSupportAssignmentTextTemplate
	}
	return g.supportAssignmentTextTemplate
}

// resolvedSupportAssignmentHTMLTemplate returns the configured HTML
// template or the built-in default.
func (g *ICalGenerator) resolvedSupportAssignmentHTMLTemplate() *template.Template {
	if g.supportAssignmentHTMLTemplate == nil {
		return defaultSupportAssignmentHTMLTemplate
	}
	return g.supportAssignmentHTMLTemplate
}

// resolvedLeaveTextTemplate returns the configured text template or
// the built-in default.
func (g *ICalGenerator) resolvedLeaveTextTemplate() *texttemplate.Template {
	if g.leaveTextTemplate == nil {
		return defaultLeaveTextTemplate
	}
	return g.leaveTextTemplate
}

// resolvedLeaveHTMLTemplate returns the configured HTML template or
// the built-in default.
func (g *ICalGenerator) resolvedLeaveHTMLTemplate() *template.Template {
	if g.leaveHTMLTemplate == nil {
		return defaultLeaveHTMLTemplate
	}
	return g.leaveHTMLTemplate
}

// resolvedHolidayTextTemplate returns the configured text template or
// the built-in default.
func (g *ICalGenerator) resolvedHolidayTextTemplate() *texttemplate.Template {
	if g.holidayTextTemplate == nil {
		return defaultHolidayTextTemplate
	}
	return g.holidayTextTemplate
}

// resolvedHolidayHTMLTemplate returns the configured HTML template or
// the built-in default.
func (g *ICalGenerator) resolvedHolidayHTMLTemplate() *template.Template {
	if g.holidayHTMLTemplate == nil {
		return defaultHolidayHTMLTemplate
	}
	return g.holidayHTMLTemplate
}

// resolvedWFHTextTemplate returns the configured WFH text template
// or the built-in default.
func (g *ICalGenerator) resolvedWFHTextTemplate() *texttemplate.Template {
	if g.wfhTextTemplate == nil {
		return defaultWFHTextTemplate
	}
	return g.wfhTextTemplate
}

// resolvedWFHHTMLTemplate returns the configured WFH HTML template
// or the built-in default.
func (g *ICalGenerator) resolvedWFHHTMLTemplate() *template.Template {
	if g.wfhHTMLTemplate == nil {
		return defaultWFHHTMLTemplate
	}
	return g.wfhHTMLTemplate
}

// resolvedBirthdayTextTemplate returns the configured birthday text
// template or the built-in default.
func (g *ICalGenerator) resolvedBirthdayTextTemplate() *texttemplate.Template {
	if g.birthdayTextTemplate == nil {
		return defaultBirthdayTextTemplate
	}
	return g.birthdayTextTemplate
}

// resolvedBirthdayHTMLTemplate returns the configured birthday HTML
// template or the built-in default.
func (g *ICalGenerator) resolvedBirthdayHTMLTemplate() *template.Template {
	if g.birthdayHTMLTemplate == nil {
		return defaultBirthdayHTMLTemplate
	}
	return g.birthdayHTMLTemplate
}

// AddAssignment adds a rota assignment as a calendar event using the
// built-in templates. Callers that have a per-day snapshot should
// prefer AddAssignmentWithSnapshot, which exposes the snapshot fields
// to the templates.
//
// This method remains for callers (and tests) that don't have a
// snapshot. It uses a zero-value snapshot so template authors who
// reference snapshot fields see empty lists / empty strings.
func (g *ICalGenerator) AddAssignment(assignment database.RotaAssignment, memberName string) error {
	return g.AddAssignmentWithSnapshot(assignment, memberName, &presenceSnapshot{Date: assignment.Date})
}

// assignmentLabels returns the event summary and the base text for a
// rota assignment. The member name is sanitized to strip any control
// characters that would otherwise inject a new ICS line — see
// sanitizeICalText for the threat model.
func assignmentLabels(assignment database.RotaAssignment, memberName string, uncovered bool) (string, string) {
	summary := fmt.Sprintf("HAT day (%s)", sanitizeICalText(memberName))
	baseText := "Support duty"
	if assignment.IsCover {
		summary += " (COVER)"
		baseText += " (cover)"
		if assignment.OriginalAssignmentID != nil {
			baseText += " for leave"
		}
	}
	if uncovered {
		summary = "HAT day (nobody — no cover found)"
		baseText = "Support duty (nobody covering — no cover was found)"
	}
	return summary, baseText
}

// setEventTimestamps stamps an event with the two values a calendar
// client keys on.
//
// DTSTAMP is required by RFC 5545 (§3.6.1: "The following are
// REQUIRED, but MUST NOT occur more than once" — dtstamp and uid;
// §3.8.7.2 says the property "MUST be included in the VEVENT"), so a
// strict importer rejects an event without it.
//
// Both values are the event's own day, not the moment the feed was
// fetched: a client that keys on LAST-MODIFIED re-imports (and
// re-notifies) every event whose timestamp moved, so a feed that
// reported the fetch time made every client rebuild the whole rota
// on every poll.
func setEventTimestamps(event *ics.VEvent, day time.Time) {
	stamp := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC)
	event.SetModifiedAt(stamp)
	event.SetDtStampTime(stamp)
}

// AddAssignmentWithSnapshot adds a rota assignment as a calendar event
// and renders the description via the configured support-assignment
// templates. The snapshot is embedded in the template data so
// operators can reference per-day fields (on-site count, HAT name,
// stable order, etc.) from their templates.
func (g *ICalGenerator) AddAssignmentWithSnapshot(assignment database.RotaAssignment, memberName string, snap *presenceSnapshot) error {
	event := g.calendar.AddEvent(fmt.Sprintf("%s@supportrota", assignment.ID))

	// Parse the assignment date
	eventDate, err := time.Parse("2006-01-02", assignment.Date)
	if err != nil {
		return fmt.Errorf("invalid date format %s: %w", assignment.Date, err)
	}

	// Set event as all-day.
	// DTEND is exclusive in iCalendar, so end is the next day.
	startDate := time.Date(eventDate.Year(), eventDate.Month(), eventDate.Day(), 0, 0, 0, 0, time.UTC)
	event.SetAllDayStartAt(startDate)
	event.SetAllDayEndAt(startDate.Add(dates.HoursPerDay * time.Hour))

	// The rota names a member who is on leave and no cover was found:
	// nobody is covering the day. Say so rather than presenting the
	// absent member as on duty.
	uncovered := snap != nil && snap.HATUncovered && !assignment.IsCover

	// Set summary. The memberName is sanitized to strip any
	// control characters that would otherwise inject a new
	// ICS line — see sanitizeICalText for the threat model.
	summary, baseText := assignmentLabels(assignment, memberName, uncovered)
	event.SetSummary(summary)

	// Build the template data. The base text and link list are
	// computed the same way as before; the snapshot's embedded fields
	// give templates access to per-day presence.
	if snap == nil {
		snap = &presenceSnapshot{Date: assignment.Date}
	}
	data := supportAssignmentData{
		presenceSnapshot: *snap,
		Summary:          summary,
		BaseText:         baseText,
		IsCover:          assignment.IsCover,
		IsCoverForLeave:  assignment.IsCover && assignment.OriginalAssignmentID != nil,
		Date:             assignment.Date,
		Links:            buildMeetingLinkTemplateData(g.supportDayLinks),
	}

	textDescription, err := renderTemplate(g.resolvedSupportAssignmentTextTemplate(), "supportText", data)
	if err != nil {
		return fmt.Errorf("render support text: %w", err)
	}
	event.SetDescription(textDescription)

	htmlDescription, err := renderHTMLTemplate(g.resolvedSupportAssignmentHTMLTemplate(), "supportHTML", data)
	if err != nil {
		return fmt.Errorf("render support HTML: %w", err)
	}
	setAltDescHTML(event, htmlDescription)

	// Do not mark as busy.
	event.SetTimeTransparency(ics.TransparencyTransparent)

	// Set status
	event.SetStatus(ics.ObjectStatusConfirmed)

	// Set sequence number (for future updates)
	event.SetSequence(0)

	// Set the timestamps a client keys on.
	setEventTimestamps(event, startDate)

	// Add a 1-day advance reminder for personal calendars.
	if g.withAlarm {
		alarm := event.AddAlarm()
		alarm.SetAction(ics.ActionDisplay)
		alarm.SetTrigger("-P1D")
		alarm.SetDescription(summary)
	}

	return nil
}

// AddLeaveEventWithSnapshot renders a leave event with the configured
// leave templates. The snapshot is embedded in the template data so
// operators can reference per-day fields.
//
// leaveID is the leave record's id: it keys the event's UID, because
// the member name and the start date are not unique (the leave edit
// path lets a second leave land on the same start date, and two
// events with the same UID are one event to a calendar client).
func (g *ICalGenerator) AddLeaveEventWithSnapshot(leaveID, memberName, leaveType string, startDate, endDate time.Time, snap *presenceSnapshot) error {
	event := g.calendar.AddEvent(fmt.Sprintf("leave-%s@supportrota", leaveID))

	// The name reaches the summary, the description and the template
	// payload — the ICS library escapes LF but not CR, so a CR in a
	// name would forge a new property line. Sanitize once, use it
	// everywhere.
	safeName := sanitizeICalText(memberName)

	// Set event times (all day event)
	event.SetAllDayStartAt(startDate)
	event.SetAllDayEndAt(endDate.Add(dates.HoursPerDay * time.Hour)) // End date is exclusive in iCalendar
	setEventTimestamps(event, startDate)

	leaveTypeLabel := titleCase(sanitizeICalText(leaveType))
	summary := fmt.Sprintf("%s - %s", safeName, leaveTypeLabel)
	baseText := fmt.Sprintf("%s leave for %s", leaveTypeLabel, safeName)
	if leaveTypeLabel == "Leave" {
		// The generic leave type — the one the database stores —
		// would read "Leave leave for Alice". The plain form says
		// the same thing without the stutter.
		baseText = fmt.Sprintf("%s is on leave", safeName)
	}
	event.SetSummary(summary)

	if snap == nil {
		snap = &presenceSnapshot{Date: startDate.Format("2006-01-02")}
	}
	data := leaveData{
		presenceSnapshot: *snap,
		Summary:          summary,
		BaseText:         baseText,
		MemberName:       safeName,
		LeaveType:        leaveTypeLabel,
		StartDate:        startDate.Format("2006-01-02"),
		EndDate:          endDate.Format("2006-01-02"),
	}

	textDescription, err := renderTemplate(g.resolvedLeaveTextTemplate(), "leaveText", data)
	if err != nil {
		return fmt.Errorf("render leave text: %w", err)
	}
	event.SetDescription(textDescription)

	htmlDescription, err := renderHTMLTemplate(g.resolvedLeaveHTMLTemplate(), "leaveHTML", data)
	if err != nil {
		return fmt.Errorf("render leave HTML: %w", err)
	}
	setAltDescHTML(event, htmlDescription)

	// Set status to tentative for leave
	event.SetStatus(ics.ObjectStatusTentative)

	// Set transparency to opaque (time is busy)
	event.SetTimeTransparency(ics.TransparencyOpaque)

	return nil
}

// AddWFHEventWithSnapshot adds a per-member WFH all-day event to the calendar
// using the built-in templates. The event is what makes a member's
// own WFH days visible in the per-member calendar feed: each
// upcoming approved (or recurring) WFH row renders as a
// `<member> - WFH` VEVENT on that day. Admin-marked WFH rows
// render the same shape, distinguished by a "marked by admin"
// line in the alt-desc so subscribers can tell the two apart.
// The origin parameter captures how the row was created
// (ad_hoc | recurring | assigned | swap) so the calendar can
// render a distinct suffix for system-assigned or swap-target
// rows — the same chip distinction the dashboard uses.
//
// Callers that have a per-day snapshot should prefer
// AddWFHEventWithSnapshot so the operator's HTML template can
// reference the same on-site/leave/WFH lists that the leave and
// HAT-assignment events use.
// AddWFHEventWithSnapshot renders a per-member WFH event with the
// configured WFH templates. The snapshot is embedded in the
// template data so operators can reference per-day fields
// (OnSite, OnLeave, WFH, etc.) just like the leave and HAT events.
func (g *ICalGenerator) AddWFHEventWithSnapshot(memberName string, date time.Time, origin string, adminMarked bool, snap *presenceSnapshot) error {
	// The name reaches the UID, the summary and the description, and
	// the ICS library escapes LF but not CR — so a CR in a name would
	// emit a forged SUMMARY line. Sanitize once, use it everywhere.
	safeName := sanitizeICalText(memberName)
	event := g.calendar.AddEvent(fmt.Sprintf("wfh-%s-%d", strings.ToLower(safeName), date.Unix()))

	// All-day event spanning the single WFH day. End date is
	// exclusive in iCalendar, so add 24h.
	event.SetAllDayStartAt(date)
	event.SetAllDayEndAt(date.Add(dates.HoursPerDay * time.Hour))
	setEventTimestamps(event, date)

	summary := fmt.Sprintf("%s - WFH", safeName)
	baseText := fmt.Sprintf("%s is working from home", safeName)
	if adminMarked {
		// Append a clear "marked by admin" note so the calendar
		// subscriber can tell a self-requested day from a
		// correction. The dashboard uses the same is-link color,
		// but a calendar client doesn't render color, so the
		// language is the only signal here.
		baseText += " (marked by admin)"
	}
	// Origin branch (Step 18 of plans/assigned-wfh-plan.md):
	// appended after the admin-marked banner so a row that is
	// both assigned and admin-marked shows both signals. The
	// ad_hoc / recurring / empty origins get no suffix —
	// "is working from home" already covers the default case.
	// Bare strings match the WFHOrigin usage everywhere else in
	// the codebase (no constants are defined in the database
	// package; the picker writes the literal value at insert).
	switch origin {
	case "assigned":
		baseText += " (assigned)"
	case "swap":
		baseText += " (swap)"
	}
	event.SetSummary(summary)

	if snap == nil {
		snap = &presenceSnapshot{Date: date.Format("2006-01-02")}
	}
	data := wfhData{
		presenceSnapshot: *snap,
		Summary:          summary,
		BaseText:         baseText,
		MemberName:       safeName,
		Date:             date.Format("2006-01-02"),
		AdminMarked:      adminMarked,
		Origin:           origin,
	}

	textDescription, err := renderTemplate(g.resolvedWFHTextTemplate(), "wfhText", data)
	if err != nil {
		return fmt.Errorf("render wfh text: %w", err)
	}
	event.SetDescription(textDescription)

	htmlDescription, err := renderHTMLTemplate(g.resolvedWFHHTMLTemplate(), "wfhHTML", data)
	if err != nil {
		return fmt.Errorf("render wfh html: %w", err)
	}
	setAltDescHTML(event, htmlDescription)

	// WFH is tentative from the calendar's perspective — the
	// member could still withdraw — but the time is opaque (busy)
	// so other meetings don't get scheduled on top of it.
	event.SetStatus(ics.ObjectStatusTentative)
	event.SetTimeTransparency(ics.TransparencyOpaque)

	return nil
}

// AddBirthday adds a per-member birthday event to the calendar. The
// event is an all-day VEVENT with RRULE:FREQ=YEARLY so the calendar
// client renders it every year without an annual refresh or a
// server-side annual migration. The SUMMARY carries the cake emoji
// + the member's name; the alt-desc adds a small operator-
// overridable note about who's celebrating.
//
// The event's UID is built from the member's ID, not their name: a
// name is not a key, and two members can carry the same one. With the
// name in the UID, two colleagues with the same display name and a
// birthdate produced the same UID — and a calendar client keeps one
// event per UID, so one of the two birthdays silently disappeared
// from every subscriber's calendar.
//
// Privacy: the year of birth is dropped before reaching the
// calendar. The caller (AddBirthdayEventsFromMembers) reads the
// birthdate from database.CalendarBirthday but only the MM-DD
// reaches the .ics output — the year is preserved for admin
// auditing but never lands in the feed.
//
// The DTSTART uses the current calendar year (the year of the
// subscription window) for the MM-DD anchor. Combined with
// FREQ=YEARLY, this means: a subscriber downloading a calendar
// feed on 2026-12-15 sees the member's 2026-12-20 birthday
// immediately, and the same VEVENT surfaces on 2027-12-20
// without any server-side work.
//
// SECURITY: the member name is run through sanitizeICalText
// (security review #7) before reaching SUMMARY. CRLF or NUL in
// the name cannot forge a new ICS line. The control-character
// check at the form layer catches the obvious cases; this is
// the defense-in-depth at the calendar layer.
func (g *ICalGenerator) AddBirthday(memberID, memberName string, birthDate time.Time) error {
	// Build the canonical MM-DD anchor in the subscription
	// window's year. Today (or the feed's "now") is the right
	// year to use: a calendar client subscribes once and the
	// RRULE carries the date forward. The MM-DD is the only
	// value that matters — the year of birth never reaches the
	// calendar, and the year of subscription is implicit in
	// DTSTART.
	now := time.Now().UTC()
	anchor := time.Date(now.Year(), birthDate.Month(), birthDate.Day(), 0, 0, 0, 0, time.UTC)
	// A 29 February birthday has no 29 February in three years out of
	// four, and Go's time.Date would move it to 1 March. The database
	// collapses it to 28 February, so the dashboard and the feed
	// agreed; now they do again.
	if birthDate.Month() == time.February && birthDate.Day() == 29 && !dates.IsLeapYear(now.Year()) {
		anchor = time.Date(now.Year(), time.February, 28, 0, 0, 0, 0, time.UTC)
	}

	event := g.calendar.AddEvent(fmt.Sprintf(
		"birthday-%s-%02d-%02d",
		sanitizeICalText(memberID),
		birthDate.Month(),
		birthDate.Day(),
	))

	// All-day event on the anchor day. End date is exclusive in
	// iCalendar, so add 24h.
	event.SetAllDayStartAt(anchor)
	event.SetAllDayEndAt(anchor.Add(dates.HoursPerDay * time.Hour))
	setEventTimestamps(event, anchor)

	// RRULE:FREQ=YEARLY so the calendar client renders the
	// event every year. The DTSTART sets the anchor MM-DD.
	event.AddRrule("FREQ=YEARLY")

	sanitizedName := sanitizeICalText(memberName)
	summary := fmt.Sprintf("🎂 %s's birthday", sanitizedName)
	baseText := fmt.Sprintf("%s is celebrating a birthday", sanitizedName)
	event.SetSummary(summary)

	data := birthdayData{
		Summary:    summary,
		BaseText:   baseText,
		MemberName: sanitizedName,
		MonthDay:   birthDate.Format("01-02"),
		Date:       birthDate.Format("January 2"),
	}

	textDescription, err := renderTemplate(g.resolvedBirthdayTextTemplate(), "birthdayText", data)
	if err != nil {
		return fmt.Errorf("render birthday text: %w", err)
	}
	event.SetDescription(textDescription)

	htmlDescription, err := renderHTMLTemplate(g.resolvedBirthdayHTMLTemplate(), "birthdayHTML", data)
	if err != nil {
		return fmt.Errorf("render birthday html: %w", err)
	}
	setAltDescHTML(event, htmlDescription)

	// Birthdays are confirmed / opaque — there's no "tentative"
	// state for a calendar the user opted into.
	event.SetStatus(ics.ObjectStatusConfirmed)
	event.SetTimeTransparency(ics.TransparencyOpaque)

	return nil
}

// AddBirthdayEventsFromMembers emits one birthday VEVENT per
// member in birthdays, calling AddBirthday for each. Returns the
// first error encountered. Members with a zero-value
// BirthdayMonthDay or a zero-value Birthdate are skipped —
// the caller's probe (database.GetActiveMembersWithBirthdates)
// is responsible for filtering, but the defensive guard here
// keeps a future caller from accidentally rendering blank
// entries.
func AddBirthdayEventsFromMembers(g *ICalGenerator, birthdays []database.CalendarBirthday) error {
	for i := range birthdays {
		b := birthdays[i]
		if b.Birthdate.IsZero() || b.Name == "" || b.ID == "" {
			continue
		}
		if err := g.AddBirthday(b.ID, b.Name, b.Birthdate); err != nil {
			return fmt.Errorf("add birthday for %s: %w", b.Name, err)
		}
	}
	return nil
}

// AddHolidayWithSnapshot renders a holiday event with the configured
// holiday templates. The snapshot is embedded in the template data so
// operators can reference per-day fields.
func (g *ICalGenerator) AddHolidayWithSnapshot(name string, date time.Time, snap *presenceSnapshot) error {
	event := g.calendar.AddEvent(fmt.Sprintf("holiday-%d", date.Unix()))

	// Set event as all day
	event.SetAllDayStartAt(date)
	event.SetAllDayEndAt(date.Add(dates.HoursPerDay * time.Hour))
	setEventTimestamps(event, date)

	// The holiday name comes from an external iCal feed, which may be
	// fetched over http — the same CR-injection risk as a member name.
	safeName := sanitizeICalText(name)
	summary := fmt.Sprintf("Office Closed - %s", safeName)
	baseText := "Support rota is not scheduled on this day"
	event.SetSummary(summary)

	if snap == nil {
		snap = &presenceSnapshot{Date: date.Format("2006-01-02")}
	}
	data := holidayData{
		presenceSnapshot: *snap,
		Summary:          summary,
		BaseText:         baseText,
		Name:             safeName,
		Date:             date.Format("2006-01-02"),
	}

	textDescription, err := renderTemplate(g.resolvedHolidayTextTemplate(), "holidayText", data)
	if err != nil {
		return fmt.Errorf("render holiday text: %w", err)
	}
	event.SetDescription(textDescription)

	htmlDescription, err := renderHTMLTemplate(g.resolvedHolidayHTMLTemplate(), "holidayHTML", data)
	if err != nil {
		return fmt.Errorf("render holiday HTML: %w", err)
	}
	setAltDescHTML(event, htmlDescription)

	// Set status to canceled
	event.SetStatus(ics.ObjectStatusCancelled)

	// Set transparency to transparent (time is free)
	event.SetTimeTransparency(ics.TransparencyTransparent)

	return nil
}

// significantDateKey returns a short, stable key for a significant
// date: two dates that fall on the same day must not share a UID (a
// calendar client keeps one event per UID), and the key must not
// depend on where the event sits in the feed.
func significantDateKey(title, description string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(title))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(description))
	return fmt.Sprintf("%08x", h.Sum32())
}

// AddSignificantDate adds a significant date — a workplace date
// people must not miss, like the deadline for proposing leave — as an
// all-day VEVENT.
//
// The title and the description are operator-authored, so there is no
// template override for this event kind: the generator renders the
// text itself. Both strings are sanitized like every other string
// that reaches the feed, so a CRLF in the operator's text cannot
// forge a new ICS line.
//
// The event is confirmed but transparent: the day is real, and it
// does not make the day busy.
func (g *ICalGenerator) AddSignificantDate(id, title, description string, date time.Time) error {
	// The UID names the item, the date and the event's own content,
	// not its position in the feed: the position changed every time
	// the window slid, and a client that keys on the UID saw a delete
	// and a re-add of every significant date — a duplicate event and a
	// duplicate notification.
	//
	// The item's id is in there: two items with the same title and
	// description on the same day are two dates the operator must not
	// miss, and without the id they shared a UID — a calendar client
	// keeps one event per UID, so one of them was lost from the feed.
	event := g.calendar.AddEvent(fmt.Sprintf("significant-%s-%d-%s",
		sanitizeICalText(id), date.Unix(), significantDateKey(title, description)))

	// All-day event on the day the date falls on. End date is
	// exclusive in iCalendar, so add 24h.
	event.SetAllDayStartAt(date)
	event.SetAllDayEndAt(date.Add(dates.HoursPerDay * time.Hour))
	setEventTimestamps(event, date)

	event.SetSummary(sanitizeICalText(title))
	event.SetDescription(sanitizeICalText(description))

	event.SetStatus(ics.ObjectStatusConfirmed)
	event.SetTimeTransparency(ics.TransparencyTransparent)

	return nil
}

// addSignificantDateEvents renders the significant dates of the feed's
// window as all-day VEVENTs. An empty slice = no-op, which is the
// same code path the operator takes when the feature is off.
func addSignificantDateEvents(g *ICalGenerator, dates []CalendarSignificantDate) error {
	for i := range dates {
		date, err := time.Parse("2006-01-02", dates[i].Date)
		if err != nil {
			return fmt.Errorf("parse significant date %q: %w", dates[i].Date, err)
		}
		if err := g.AddSignificantDate(dates[i].ID, dates[i].Title, dates[i].Description, date); err != nil {
			return fmt.Errorf("failed to add significant date: %w", err)
		}
	}
	return nil
}

// Serialize returns the iCalendar content as a string.
func (g *ICalGenerator) Serialize() (string, error) {
	return g.calendar.Serialize(), nil
}

// GenerateICalFromAssignmentsWithOptions creates a complete iCalendar file from rota assignments.
func GenerateICalFromAssignmentsWithOptions(assignments []database.RotaAssignment, memberName string, opts SupportCalendarOptions) (string, error) {
	generator, err := newSupportGenerator(opts)
	if err != nil {
		return "", err
	}

	for _, assignment := range assignments {
		if err := generator.AddAssignment(assignment, memberName); err != nil {
			return "", fmt.Errorf("failed to add assignment: %w", err)
		}
	}

	return generator.Serialize()
}

// newSupportGenerator builds an ICalGenerator preconfigured with the
// support-assignment template paths and any other options. Used by
// every public generator function in this file.
func newSupportGenerator(opts SupportCalendarOptions) (*ICalGenerator, error) {
	generator := NewICalGenerator().
		WithSupportDayLinks(opts.SupportDayLinks)
	if opts.WithAlarm {
		generator = generator.WithAlarm()
	}
	generator, err := generator.WithSupportAssignmentTemplate(opts.SupportAssignmentTemplateTextPath, opts.SupportAssignmentTemplateHTMLPath)
	if err != nil {
		return nil, err
	}
	generator, err = generator.WithLeaveTemplate(opts.LeaveTemplateTextPath, opts.LeaveTemplateHTMLPath)
	if err != nil {
		return nil, err
	}
	generator, err = generator.WithHolidayTemplate(opts.HolidayTemplateTextPath, opts.HolidayTemplateHTMLPath)
	if err != nil {
		return nil, err
	}
	generator, err = generator.WithWFHTemplate(opts.WFHTemplateTextPath, opts.WFHTemplateHTMLPath)
	if err != nil {
		return nil, err
	}
	generator, err = generator.WithBirthdayTemplate(opts.BirthdayTemplateTextPath, opts.BirthdayTemplateHTMLPath)
	if err != nil {
		return nil, err
	}
	return generator, nil
}

func GenerateICalFromAssignments(assignments []database.RotaAssignment, memberName string) (string, error) {
	return GenerateICalFromAssignmentsWithOptions(assignments, memberName, SupportCalendarOptions{})
}

func GenerateICalForTokenWithOptions(ctx context.Context, db *database.DB, token string, lookaheadDays int, opts SupportCalendarOptions) (string, error) {
	// Resolve the member + their upcoming data in one call so the
	// orchestrator stays below the cyclop limit. loadCalendarData
	// returns the member, the upcoming assignments, the set of
	// covered-original IDs in the same window (used by the
	// suppressCoveredOriginals filter), and the upcoming WFH
	// days; any of those failing is fatal for the whole feed.
	member, assignments, coveredOriginals, wfhDays, err := loadCalendarData(ctx, db, token, lookaheadDays)
	if err != nil {
		return "", err
	}

	generator, err := newSupportGenerator(opts)
	if err != nil {
		return "", err
	}

	snapshotFor := buildSnapshotFor(ctx, db, opts, lookaheadDays)

	// Drop covered originals so the subscriber doesn't see "HAT day
	// (Alice)" on a day Bob covered for her. The cover row itself
	// is filtered out by loadCalendarData's member_id scope (Bob's
	// row has member_id = Bob, not Alice), so Alice's feed ends up
	// empty for the covered day — which is correct: she's not on
	// duty, and the team calendar will surface Bob's cover on the
	// "others" feed. Issue #54.
	assignments = suppressCoveredOriginals(assignments, coveredOriginals)

	if addErr := addMemberEventStreams(generator, member.Name, assignments, snapshotFor); addErr != nil {
		return "", addErr
	}

	// WFH events ride along on the per-member feed via the same
	// snapshot lookup. Extracted as a separate step so the
	// orchestrator's cyclop count stays under the cap.
	if addErr := addUpcomingWFHEvents(ctx, generator, wfhDays, member.Name, snapshotFor); addErr != nil {
		return "", addErr
	}

	// The member's own leave in the window: the subscriber sees they
	// are away without having to check the dashboard.
	if addErr := addMemberLeaveEvents(ctx, generator, db, member, lookaheadDays, snapshotFor); addErr != nil {
		return "", addErr
	}

	// The holidays in the window. The rota skips them, so without
	// this the member's feed is simply empty on a public holiday.
	if addErr := addHolidaysInWindow(generator, lookaheadDays, opts.HolidayLookup, snapshotFor); addErr != nil {
		return "", addErr
	}

	// Birthday events (#60 follow-up): one recurring VEVENT per
	// active member whose birthdate is set. Extracted into a
	// helper so the orchestrator stays under the cyclop cap.
	if addErr := addBirthdayEventsIfPresent(generator, opts.Birthdays); addErr != nil {
		return "", addErr
	}

	// The significant dates inside the feed's window: the deadlines
	// and other workplace dates people must not miss. The handler
	// filled the slice with the occurrences in this feed's own
	// window.
	if addErr := addSignificantDateEvents(generator, opts.SignificantDates); addErr != nil {
		return "", addErr
	}

	icalContent, err := generator.Serialize()
	if err != nil {
		return "", fmt.Errorf("failed to generate iCalendar: %w", err)
	}

	return icalContent, nil
}

// buildSnapshotFor returns a per-day snapshot lookup for the
// generator's duration window. Extracted so the per-member
// orchestrator stays under the cyclop cap. Always succeeds —
// failures surface lazily on the first snapshot lookup.
//
// The snapshot is the READ-ONLY one. A feed download is a GET, and it
// used to materialize the recurring WFH rows and run the seat-cap
// picker for every date in the window before rendering it — twice the
// queries per date, 64 picker runs per request with the default
// 90-day window, and work that grew with the subscriber count for
// ever. The WFH scheduler owns materialization and assignment; the
// feed reads what is there.
func buildSnapshotFor(ctx context.Context, db *database.DB, opts SupportCalendarOptions, lookaheadDays int) func(string) (*presenceSnapshot, error) {
	builder := newPresenceBuilder(db, opts.HolidayLookup, opts.ShuffleSeed)
	snapshotByDate := make(map[string]*presenceSnapshot, lookaheadDays)
	return func(dateStr string) (*presenceSnapshot, error) {
		if s, ok := snapshotByDate[dateStr]; ok {
			return s, nil
		}
		s, sErr := builder.SnapshotFor(ctx, dateStr)
		if sErr != nil {
			return nil, sErr
		}
		snapshotByDate[dateStr] = s
		return s, nil
	}
}

// addMemberEventStreams walks a member's assignments and emits
// the matching calendar events. Extracted from
// GenerateICalForTokenWithOptions so that orchestrator stays
// under the cyclop cap. The WFH events ride along via
// addUpcomingWFHEvents so the per-day snapshot lookup is shared
// across both event kinds.
func addMemberEventStreams(generator *ICalGenerator, memberName string, assignments []database.RotaAssignment, snapshotFor func(string) (*presenceSnapshot, error)) error {
	for _, assignment := range assignments {
		snap, sErr := snapshotFor(assignment.Date)
		if sErr != nil {
			return fmt.Errorf("build snapshot for %s: %w", assignment.Date, sErr)
		}
		if addErr := generator.AddAssignmentWithSnapshot(assignment, memberName, snap); addErr != nil {
			return fmt.Errorf("failed to add assignment: %w", addErr)
		}
	}
	return nil
}

// addBirthdayEventsIfPresent emits one birthday VEVENT per member
// in birthdays. Empty slice = no-op, which is the same code path
// the operator gate (CALENDAR_BIRTHDAYS_ENABLED=false) takes —
// the Handler just doesn't populate the slice.
func addBirthdayEventsIfPresent(g *ICalGenerator, birthdays []database.CalendarBirthday) error {
	if len(birthdays) == 0 {
		return nil
	}
	return AddBirthdayEventsFromMembers(g, birthdays)
}

// loadCalendarData resolves a subscription token to the
// corresponding member, then loads the member's upcoming HAT
// assignments, the set of original-assignment IDs that have a cover
// in the same window (for issue #54), and the member's approved WFH
// days. The three queries are independent so combining them under
// one helper keeps the public orchestrator's cyclop count down
// without tangling error handling.
//
// The coveredOriginals map is shared so the personal-feed and
// others-feed paths both suppress the same set of originals; it's
// empty when the query returns no rows (no covers in the window),
// and the filter helper short-circuits on that case.
func loadCalendarData(ctx context.Context, db *database.DB, token string, lookaheadDays int) (*database.TeamMember, []database.RotaAssignment, map[string]struct{}, []database.WFHRequest, error) {
	member, err := db.GetMemberByToken(ctx, token)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("invalid token: %w", err)
	}

	assignments, err := db.GetUpcomingAssignments(ctx, member.ID, lookaheadDays)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("failed to get assignments: %w", err)
	}

	startDate := time.Now().UTC().Format("2006-01-02")
	endDate := time.Now().UTC().AddDate(0, 0, lookaheadDays).Format("2006-01-02")
	coveredOriginals, err := db.GetCoveredOriginalIDsInRange(ctx, startDate, endDate)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("failed to get covered originals: %w", err)
	}

	wfhDays, err := db.GetUpcomingWFHForMember(ctx, member.ID, lookaheadDays)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("failed to get wfh days: %w", err)
	}

	return member, assignments, coveredOriginals, wfhDays, nil
}

// suppressCoveredOriginals returns the subset of assignments whose
// role is still "active" on the calendar — that is, originals that
// have NOT been replaced by a cover, plus the cover rows themselves.
//
// The rota_assignments table keeps the original row in place when a
// cover row is inserted (the cover row's original_assignment_id
// points at it); the engine treats the original as still owed (e.g.
// for daily reconciliation). The calendar feed, however, should
// reflect who is ACTUALLY on duty: the cover, not the original. The
// dashboard gets this for free via its per-day presence snapshot
// (the matrix picks the cover row when both exist), but the
// calendar generators walk assignments directly and would otherwise
// render both. Filtering here at the calendar layer keeps the SQL
// contract unchanged for every other caller.
//
// coveredOriginals is the explicit set of original-assignment IDs
// that have a cover somewhere in the date range — the caller pre-
// loads it via database.GetCoveredOriginalIDsInRange because the
// assignments slice itself may be scoped to a single member (e.g.
// the per-member feed) and the cover row won't be in there. Issue
// #54.
//
// As an extra defense-in-depth, suppressCoveredOriginals also drops
// any original whose ID appears in the slice's own cover rows —
// that's the "both rows in the same slice" case the others feed
// hits when the cover and original are both present and visible to
// the filter.
func suppressCoveredOriginals(assignments []database.RotaAssignment, coveredOriginals map[string]struct{}) []database.RotaAssignment {
	if len(assignments) == 0 {
		return assignments
	}

	coveredOriginals = unionWithSliceCovers(assignments, coveredOriginals)
	if len(coveredOriginals) == 0 {
		return assignments
	}

	kept := make([]database.RotaAssignment, 0, len(assignments))
	for i := range assignments {
		if !assignments[i].IsCover {
			if _, isCovered := coveredOriginals[assignments[i].ID]; isCovered {
				// Original that has been replaced by a cover;
				// skip — the cover row will render instead.
				continue
			}
		}
		kept = append(kept, assignments[i])
	}
	return kept
}

// unionWithSliceCovers returns coveredOriginals augmented with any
// original IDs that appear as the original_assignment_id of a
// cover row in the slice itself. The caller (a calendar generator)
// passes the pre-loaded set from database.GetCoveredOriginalIDsInRange
// — covers outside the slice but in the same window. The slice may
// also contain cover rows (the "others" feed case); this helper
// captures those so the suppression is consistent regardless of
// which feed is rendering.
//
// Extracted from suppressCoveredOriginals to keep the orchestrator
// under the cyclomatic-complexity cap.
func unionWithSliceCovers(assignments []database.RotaAssignment, coveredOriginals map[string]struct{}) map[string]struct{} {
	for i := range assignments {
		if !assignments[i].IsCover || assignments[i].OriginalAssignmentID == nil {
			continue
		}
		if coveredOriginals == nil {
			coveredOriginals = make(map[string]struct{}, len(assignments))
		}
		coveredOriginals[*assignments[i].OriginalAssignmentID] = struct{}{}
	}
	return coveredOriginals
}

// addUpcomingWFHEvents renders the member's future approved WFH days
// as separate all-day VEVENTs on the per-member calendar feed. Pulled
// out of GenerateICalForTokenWithOptions so the orchestrator stays
// below the cyclop limit. Admin-marked rows are rendered with a
// "(marked by admin)" banner in the alt-desc so subscribers can tell
// a self-requested day from a correction — same color cue the
// dashboard uses, translated into text since calendar clients
// don't render color.
func addUpcomingWFHEvents(ctx context.Context, generator *ICalGenerator, wfhDays []database.WFHRequest, memberName string, snapshotFor func(string) (*presenceSnapshot, error)) error {
	for i := range wfhDays {
		wfhDate, parseErr := time.Parse("2006-01-02", wfhDays[i].Date)
		if parseErr != nil {
			return fmt.Errorf("parse wfh date %q: %w", wfhDays[i].Date, parseErr)
		}
		snap, sErr := snapshotFor(wfhDays[i].Date)
		if sErr != nil {
			return fmt.Errorf("build snapshot for wfh %s: %w", wfhDays[i].Date, sErr)
		}
		if addErr := generator.AddWFHEventWithSnapshot(memberName, wfhDate, wfhDays[i].Origin, wfhDays[i].IsAdminMarked, snap); addErr != nil {
			return fmt.Errorf("failed to add wfh event: %w", addErr)
		}
	}
	_ = ctx // reserved for future use; the snapshotFor closure already captures ctx
	return nil
}

// calendarWindow returns the feed's window as date strings: today
// through today plus the lookahead, in UTC — the same window the
// assignment query uses.
func calendarWindow(lookaheadDays int) (string, string) {
	now := time.Now().UTC()
	return now.Format("2006-01-02"), now.AddDate(0, 0, lookaheadDays).Format("2006-01-02")
}

// rotaHorizonDays is the number of days ahead of today that the rota
// maintains its duty schedule (the engine's own horizon). The leave
// and holiday windows stop there: beyond it the rota knows nothing, so
// a feed that looked further ahead would publish every colleague's
// absence dates — and the leave type in the summary — for months.
const rotaHorizonDays = 14

// leaveWindow returns the window of the leave and holiday events: the
// UTC day through the rota horizon, never longer than the feed's own
// lookahead.
func leaveWindow(lookaheadDays int) (string, string) {
	return calendarWindow(min(lookaheadDays, rotaHorizonDays))
}

// loadLeaveInEffect returns the leave records that are in force and
// overlap the window.
func loadLeaveInEffect(ctx context.Context, db *database.DB, startDate, endDate string) ([]database.LeaveRecord, error) {
	records, err := db.GetLeaveRecordsInRange(ctx, startDate, endDate)
	if err != nil {
		return nil, fmt.Errorf("failed to get leave records: %w", err)
	}
	live := make([]database.LeaveRecord, 0, len(records))
	for i := range records {
		// The engine's own rule (rota.IsLeaveActive): "pending" and
		// "assigned" are the statuses a leave row carries while it is
		// in force. A rejected, cancelled or completed record is not
		// an absence any more.
		if rota.IsLeaveActive(records[i].Status) {
			live = append(live, records[i])
		}
	}
	return live, nil
}

// leaveForMember keeps the leave records that belong to memberID.
func leaveForMember(records []database.LeaveRecord, memberID string) []database.LeaveRecord {
	own := make([]database.LeaveRecord, 0, len(records))
	for i := range records {
		if records[i].MemberID == memberID {
			own = append(own, records[i])
		}
	}
	return own
}

// leaveForOthers keeps the leave records that belong to somebody other
// than memberID — the team feed is about the rest of the team.
func leaveForOthers(records []database.LeaveRecord, memberID string) []database.LeaveRecord {
	others := make([]database.LeaveRecord, 0, len(records))
	for i := range records {
		if records[i].MemberID != memberID {
			others = append(others, records[i])
		}
	}
	return others
}

// holidaysInWindow walks the window day by day and asks the holiday
// lookup which days are holidays. A holiday can fall on a working day
// with no duty assignment at all, so the days come from the window —
// not from the rota.
//
// A holiday on a weekend is skipped: the office was shut anyway, and
// the weekend carries no duty, so an all-day "Office Closed" event
// would only clutter the subscriber's calendar.
func holidaysInWindow(startDate, endDate string, lookup HolidayLookup) ([]CalendarHoliday, error) {
	if lookup == nil {
		return nil, nil
	}
	start, err := time.Parse("2006-01-02", startDate)
	if err != nil {
		return nil, fmt.Errorf("parse window start %q: %w", startDate, err)
	}
	end, err := time.Parse("2006-01-02", endDate)
	if err != nil {
		return nil, fmt.Errorf("parse window end %q: %w", endDate, err)
	}
	var holidays []CalendarHoliday
	for day := start; !day.After(end); day = day.AddDate(0, 0, 1) {
		if dates.IsWeekend(day) {
			continue
		}
		dateStr := day.Format("2006-01-02")
		name, ok := lookup.GetHoliday(dateStr)
		if !ok {
			continue
		}
		holidays = append(holidays, CalendarHoliday{Date: dateStr, Name: name})
	}
	return holidays, nil
}

// addMemberLeaveEvents renders the member's own leave in the window as
// leave VEVENTs. Only their own leave belongs on their feed — the rest
// of the team's leave is on the team feed.
func addMemberLeaveEvents(ctx context.Context, g *ICalGenerator, db *database.DB, member *database.TeamMember, lookaheadDays int, snapshotFor func(string) (*presenceSnapshot, error)) error {
	startDate, endDate := leaveWindow(lookaheadDays)
	records, err := loadLeaveInEffect(ctx, db, startDate, endDate)
	if err != nil {
		return err
	}
	own := leaveForMember(records, member.ID)
	return addLeaveEvents(g, own, map[string]string{member.ID: member.Name}, snapshotFor)
}

// leaveSnapshotDate returns the day whose presence snapshot a leave
// event carries. A leave that started before today is clamped to
// today: the leave query is an overlap query, so a leave that is still
// running comes back with the feed, and building the snapshot of its
// start day would write the co-presence history for that day — from
// today's member list, at whoever polls the feed.
func leaveSnapshotDate(startDate string) string {
	today := dates.Today().Format("2006-01-02")
	if startDate < today {
		return today
	}
	return startDate
}

// addLeaveEvents renders the leave records as leave VEVENTs. The
// snapshot is the one for the leave's start date, so the templates
// see the day the leave begins — or today, for a leave that is
// already running.
func addLeaveEvents(g *ICalGenerator, records []database.LeaveRecord, memberNames map[string]string, snapshotFor func(string) (*presenceSnapshot, error)) error {
	for i := range records {
		record := records[i]
		name, ok := memberNames[record.MemberID]
		if !ok {
			// The member is no longer on the team: the record is
			// history, not an absence the team needs to see.
			continue
		}
		startDate := record.StartDate.Format("2006-01-02")
		snap, err := snapshotFor(leaveSnapshotDate(startDate))
		if err != nil {
			return fmt.Errorf("build snapshot for leave %s: %w", startDate, err)
		}
		if err := g.AddLeaveEventWithSnapshot(record.ID, name, record.LeaveType, record.StartDate, record.EndDate, snap); err != nil {
			return fmt.Errorf("failed to add leave event: %w", err)
		}
	}
	return nil
}

// addHolidaysInWindow renders the holidays of the window as "Office
// Closed" VEVENTs. The member's own feed needs them as much as the
// team feed: the rota skips holidays, so a public holiday has no duty
// row and the subscriber's calendar would otherwise be empty for that
// day.
func addHolidaysInWindow(g *ICalGenerator, lookaheadDays int, lookup HolidayLookup, snapshotFor func(string) (*presenceSnapshot, error)) error {
	startDate, endDate := leaveWindow(lookaheadDays)
	holidays, err := holidaysInWindow(startDate, endDate, lookup)
	if err != nil {
		return err
	}
	return addHolidayEvents(g, holidays, snapshotFor)
}

// addHolidayEvents renders the holidays as "Office Closed" VEVENTs.
// The snapshot is the one for the holiday's own day.
func addHolidayEvents(g *ICalGenerator, holidays []CalendarHoliday, snapshotFor func(string) (*presenceSnapshot, error)) error {
	for i := range holidays {
		holiday := holidays[i]
		date, err := time.Parse("2006-01-02", holiday.Date)
		if err != nil {
			return fmt.Errorf("parse holiday date %q: %w", holiday.Date, err)
		}
		snap, err := snapshotFor(holiday.Date)
		if err != nil {
			return fmt.Errorf("build snapshot for holiday %s: %w", holiday.Date, err)
		}
		if err := g.AddHolidayWithSnapshot(holiday.Name, date, snap); err != nil {
			return fmt.Errorf("failed to add holiday event: %w", err)
		}
	}
	return nil
}

// GenerateOthersICalForTokenWithOptions is the operator-configurable
// version that threads support templates and per-day presence into
// every team member's assignment event.
func GenerateOthersICalForTokenWithOptions(ctx context.Context, db *database.DB, token string, lookaheadDays int, opts SupportCalendarOptions) (string, error) {
	member, err := db.GetMemberByToken(ctx, token)
	if err != nil {
		return "", fmt.Errorf("invalid token: %w", err)
	}

	// The duty window: UTC, the same window the member feed uses. In
	// the server's local time the two feeds could start a day apart,
	// and team.ics would drop today's duty while ics kept it.
	startDate, endDate := calendarWindow(lookaheadDays)
	assignments, err := db.GetAssignmentsByDateRange(ctx, startDate, endDate)
	if err != nil {
		return "", fmt.Errorf("failed to get assignments: %w", err)
	}

	// Load the set of original IDs that have a cover in the same
	// window. The filter below uses this to suppress the redundant
	// "HAT day (Alice)" event from the "others" feed on a day Bob
	// covered for her. The pre-loaded set is needed because the
	// in-scope assignment list may not contain the cover row (it's
	// keyed by original_assignment_id only, not by the cover's
	// member_id). Issue #54.
	coveredOriginals, err := db.GetCoveredOriginalIDsInRange(ctx, startDate, endDate)
	if err != nil {
		return "", fmt.Errorf("failed to get covered originals: %w", err)
	}

	memberNames := make(map[string]string)
	members, err := db.GetActiveTeamMembers(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to get team members: %w", err)
	}
	for _, m := range members {
		memberNames[m.ID] = m.Name
	}

	var others []database.RotaAssignment
	for _, assignment := range assignments {
		if assignment.MemberID == member.ID {
			continue
		}
		others = append(others, assignment)
	}

	// Drop covered originals so the "others" feed doesn't double-
	// render the day with both Alice (covered) and Bob (the cover).
	// Only the cover carries the truthful "who is on duty" signal.
	// Issue #54.
	others = suppressCoveredOriginals(others, coveredOriginals)

	// The rest of the team's leave and the holidays in the window.
	// Both ride along on the team feed: the leave tells the team who
	// is away, the holiday tells them the office is shut. The window
	// stops at the rota horizon — beyond it the rota knows nothing,
	// and a leaked token must not publish months of a colleague's
	// absence dates.
	leaveStart, leaveEnd := leaveWindow(lookaheadDays)
	if loadErr := loadTeamLeaveAndHolidays(ctx, db, member.ID, leaveStart, leaveEnd, &opts); loadErr != nil {
		return "", loadErr
	}

	icalContent, err := GenerateTeamCalendarWithOptions(ctx, db, others, memberNames, opts)
	if err != nil {
		return "", fmt.Errorf("failed to generate iCalendar: %w", err)
	}

	return icalContent, nil
}

// loadTeamLeaveAndHolidays fills the options with the leave of the
// rest of the team and the holidays in the window. The subscriber's
// own leave is left out — it is on their own feed.
func loadTeamLeaveAndHolidays(ctx context.Context, db *database.DB, memberID, startDate, endDate string, opts *SupportCalendarOptions) error {
	records, err := loadLeaveInEffect(ctx, db, startDate, endDate)
	if err != nil {
		return err
	}
	holidays, err := holidaysInWindow(startDate, endDate, opts.HolidayLookup)
	if err != nil {
		return err
	}
	opts.LeaveRecords = leaveForOthers(records, memberID)
	opts.Holidays = holidays
	return nil
}

// GenerateTeamCalendarWithOptions generates a calendar with all team
// members' assignments, applying the operator's template overrides
// and the per-day presence snapshot. db may be nil; in that case the
// snapshot is empty (event-adders pass it through to templates
// regardless).
func GenerateTeamCalendarWithOptions(ctx context.Context, db *database.DB, assignments []database.RotaAssignment, members map[string]string, opts SupportCalendarOptions) (string, error) {
	generator, err := newSupportGenerator(opts)
	if err != nil {
		return "", err
	}

	snapshotFor := teamSnapshotFor(ctx, db, opts)

	if err := addTeamAssignments(generator, assignments, members, snapshotFor); err != nil {
		return "", err
	}

	// The rest of the team's leave and the holidays in the window.
	// The team feed carries both, so the team knows who is away and
	// when the office is shut.
	if err := addLeaveEvents(generator, opts.LeaveRecords, members, snapshotFor); err != nil {
		return "", err
	}
	if err := addHolidayEvents(generator, opts.Holidays, snapshotFor); err != nil {
		return "", err
	}

	// Birthday events (#60 follow-up): one recurring VEVENT per
	// active member whose birthdate is set. The opts.Birthdays
	// slice is populated by the Handler (via db.GetActiveMembersWithBirthdates)
	// when the operator has the feature enabled. Empty slice =
	// no birthday events, which is the same code path the
	// operator gate (CALENDAR_BIRTHDAYS_ENABLED=false) takes.
	if addErr := AddBirthdayEventsFromMembers(generator, opts.Birthdays); addErr != nil {
		return "", addErr
	}

	// The significant dates inside the feed's window: the deadlines
	// and other workplace dates people must not miss.
	if addErr := addSignificantDateEvents(generator, opts.SignificantDates); addErr != nil {
		return "", addErr
	}

	return generator.Serialize()
}

// teamSnapshotFor returns the per-day snapshot lookup for the team
// feed. The feed renders every day even when the snapshot cannot be
// built, so a failed snapshot yields an empty one.
//
// Like the member feed, the team feed takes the read-only snapshot: a
// feed download must not materialize WFH rows or run the picker.
func teamSnapshotFor(ctx context.Context, db *database.DB, opts SupportCalendarOptions) func(string) (*presenceSnapshot, error) {
	var builder *presenceBuilder
	if db != nil {
		builder = newPresenceBuilder(db, opts.HolidayLookup, opts.ShuffleSeed)
	}
	snapshotByDate := make(map[string]*presenceSnapshot)
	return func(dateStr string) (*presenceSnapshot, error) {
		if builder == nil {
			return &presenceSnapshot{Date: dateStr}, nil
		}
		if s, ok := snapshotByDate[dateStr]; ok {
			return s, nil
		}
		s, err := builder.SnapshotFor(ctx, dateStr)
		if err != nil {
			// The team feed keeps going without presence data
			// rather than failing the whole download.
			s = &presenceSnapshot{Date: dateStr}
		} else {
			snapshotByDate[dateStr] = s
		}
		return s, nil
	}
}

// addTeamAssignments renders the duty days of the team as VEVENTs.
// The member name falls back to "Unknown" for a member who is no
// longer active.
func addTeamAssignments(g *ICalGenerator, assignments []database.RotaAssignment, members map[string]string, snapshotFor func(string) (*presenceSnapshot, error)) error {
	for _, assignment := range assignments {
		memberName, ok := members[assignment.MemberID]
		if !ok {
			memberName = "Unknown"
		}

		snap, err := snapshotFor(assignment.Date)
		if err != nil {
			return fmt.Errorf("build snapshot for %s: %w", assignment.Date, err)
		}
		if err := g.AddAssignmentWithSnapshot(assignment, memberName, snap); err != nil {
			return fmt.Errorf("failed to add assignment: %w", err)
		}
	}
	return nil
}

// AddTimezoneSupport adds timezone information to the calendar.
func (g *ICalGenerator) AddTimezoneSupport(timezone string) {
	if timezone == "" {
		return
	}

	// Set X-WR-TIMEZONE for client compatibility.
	g.calendar.SetXWRTimezone(timezone)

	// Include a VTIMEZONE block. Many clients can resolve TZID without it,
	// but including it improves interoperability.
	//
	// Note: golang-ical's built-in timezone support is intentionally minimal;
	// clients will generally apply correct DST rules from their tz database
	// as long as events use DTSTART/DTEND with TZID.
	g.calendar.AddTimezone(timezone)
}
