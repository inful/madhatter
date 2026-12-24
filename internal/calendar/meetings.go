package calendar

import (
	"bytes"
	"context"
	"fmt"
	"html/template"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	texttemplate "text/template"
	"time"

	ics "github.com/arran4/golang-ical"
	"github.com/inful/madhatter/internal/database"
)

const (
	meetingDateLayout       = "2006-01-02"
	meetingStartHour        = 9
	meetingStartMinute      = 30
	morningMeetingMinutes   = 15
	projectMeetingMinutes   = 30
	defaultMeetingsTimezone = "Europe/Oslo"

	morningMeetingSummary = "Morning Shuffle"
	projectMeetingSummary = "Project shuffle"

	// Keep the shuffle seed stable even if display names change.
	morningMeetingSeedKey = "Morning meeting"
	projectMeetingSeedKey = "Project meeting"
)

type MeetingsOptions struct {
	Timezone string
	TeamsURL string

	// Links are additional resources rendered into meeting descriptions.
	// If meeting-specific links are set, they take precedence.
	Links []MeetingLink

	// MorningLinks are used for Tue–Fri "Morning Shuffle" events.
	MorningLinks []MeetingLink
	// ProjectLinks are used for Mon "Project shuffle" events.
	ProjectLinks []MeetingLink

	// TemplateTextPath and TemplateHTMLPath allow overriding meeting description templates at deployment.
	// If empty, built-in defaults are used.
	TemplateTextPath string
	TemplateHTMLPath string

	// SeedSalt lets you stabilize shuffles across deployments.
	// If empty, a default salt is used.
	SeedSalt string
}

// meetingsSource is what the meetings generator reads from: the
// database and the roster.
//
// The roster is the same for every day of a feed, so it is loaded
// once and carried here. It was loaded once per day before, and a
// feed covers ninety days: the public feed asked the database for
// the team once for every day it rendered.
type meetingsSource struct {
	db      *database.DB
	members []database.TeamMember
}

// newMeetingsSource loads the roster the feed is rendered against.
func newMeetingsSource(ctx context.Context, db *database.DB) (*meetingsSource, error) {
	members, err := db.GetActiveTeamMembers(ctx)
	if err != nil {
		return nil, err
	}
	return &meetingsSource{db: db, members: members}, nil
}

// MeetingLink represents an extra resource link to attach to meeting events.
// If HTML is set, it will be rendered as-is in HTML descriptions.
// If Label+URL are set, the HTML renderer will generate an <a> tag.
type MeetingLink struct {
	Label string
	URL   string
	HTML  template.HTML
}

// ParseMeetingLinks parses a comma-separated list of links.
// Each entry may be either:
// - a raw HTML anchor (e.g. <a href="https://example.com">Runbook</a>)
// - a label+URL pair separated by '|' (e.g. Runbook|https://example.com)
// Whitespace is trimmed. Invalid entries are ignored.
func ParseMeetingLinks(raw string) []MeetingLink {
	parts := strings.Split(raw, ",")
	out := make([]MeetingLink, 0, len(parts))
	for _, p := range parts {
		item := strings.TrimSpace(p)
		if item == "" {
			continue
		}

		// Raw HTML anchor (trusted deployment input).
		if strings.Contains(item, "<") {
			if strings.Contains(strings.ToLower(item), "<a") {
				out = append(out, MeetingLink{HTML: template.HTML(item)}) //nolint:gosec // Trusted deployment input.
			}
			continue
		}

		label, rawURL, ok := strings.Cut(item, "|")
		if !ok {
			continue
		}
		label = strings.TrimSpace(label)
		rawURL = strings.TrimSpace(rawURL)
		if label == "" {
			continue
		}
		if safe := safeHTTPURL(rawURL); safe != "" {
			out = append(out, MeetingLink{Label: label, URL: safe})
		}
	}
	return out
}

type meetingDescriptionData struct {
	MeetingName string
	TeamsURL    string
	Links       []meetingLinkTemplateData
	Present     []string
	Away        []string
	Support     string
	Shuffle     []string
	Agenda      []string
}

type meetingLinkTemplateData struct {
	Label string
	URL   string
	HTML  template.HTML
	Text  string
}

var (
	defaultMeetingDescriptionTextTemplate = texttemplate.Must(texttemplate.New("meetingText").Parse(
		`{{.MeetingName}}{{if .Links}}

Links:
{{- range .Links}}
- {{.Text}}{{end}}{{end}}

Present:{{if .Shuffle}}
{{- range .Shuffle}}
- {{.}}{{end}}{{else}}
- (no attendees){{end}}{{if .Away}}

Away:
{{- range .Away}}
- {{.}}{{end}}{{end}}

Agenda:
{{- range .Agenda}}
- {{.}}{{end}}
`,
	))

	defaultMeetingDescriptionHTMLTemplate = template.Must(template.New("meetingHTML").Parse(
		`<h3>{{.MeetingName}}</h3>{{if .TeamsURL}}<p><a href="{{.TeamsURL}}">Join Teams meeting</a></p>{{end}}` +
			`{{if .Links}}<h4>Links</h4>{{range .Links}}{{if .HTML}}<p>{{.HTML}}</p>{{else}}<p><a href="{{.URL}}">{{.Label}}</a></p>{{end}}{{end}}{{end}}` +
			`<h4>Present</h4>{{if .Shuffle}}{{range .Shuffle}}<p>&#8226; {{.}}</p>{{end}}{{else}}<p>(no attendees)</p>{{end}}` +
			`{{if .Away}}<h4>Away</h4>{{range .Away}}<p>&#8226; {{.}}</p>{{end}}{{end}}` +
			`<h4>Agenda</h4>{{range .Agenda}}<p>&#8226; {{.}}</p>{{end}}`,
	))

	meetingTextTemplateCache sync.Map // map[string]*texttemplate.Template
	meetingHTMLTemplateCache sync.Map // map[string]*template.Template
)

func loadMeetingTextTemplate(path string) (*texttemplate.Template, error) {
	if strings.TrimSpace(path) == "" {
		return defaultMeetingDescriptionTextTemplate, nil
	}
	if cached, ok := meetingTextTemplateCache.Load(path); ok {
		return cached.(*texttemplate.Template), nil
	}
	contents, err := os.ReadFile(path) //nolint:gosec // Template path is deployment-configured; reading it is intended.
	if err != nil {
		return nil, fmt.Errorf("read meeting text template: %w", err)
	}
	tmpl, err := texttemplate.New("meetingTextOverride").Parse(string(contents))
	if err != nil {
		return nil, fmt.Errorf("parse meeting text template: %w", err)
	}
	meetingTextTemplateCache.Store(path, tmpl)
	return tmpl, nil
}

func loadMeetingHTMLTemplate(path string) (*template.Template, error) {
	if strings.TrimSpace(path) == "" {
		return defaultMeetingDescriptionHTMLTemplate, nil
	}
	if cached, ok := meetingHTMLTemplateCache.Load(path); ok {
		return cached.(*template.Template), nil
	}
	contents, err := os.ReadFile(path) //nolint:gosec // Template path is deployment-configured; reading it is intended.
	if err != nil {
		return nil, fmt.Errorf("read meeting html template: %w", err)
	}
	tmpl, err := template.New("meetingHTMLOverride").Parse(string(contents))
	if err != nil {
		return nil, fmt.Errorf("parse meeting html template: %w", err)
	}
	meetingHTMLTemplateCache.Store(path, tmpl)
	return tmpl, nil
}

func (o MeetingsOptions) normalized() MeetingsOptions {
	out := o
	if out.Timezone == "" {
		out.Timezone = defaultMeetingsTimezone
	}
	if out.SeedSalt == "" {
		out.SeedSalt = "support-rota-meetings"
	}
	return out
}

// GenerateMeetingsICalForToken generates an iCalendar containing the team's meetings.
// The token is used purely as authorization (must exist) and does not currently personalize content.
func GenerateMeetingsICalForToken(
	ctx context.Context,
	db *database.DB,
	token string,
	lookaheadDays int,
	opts MeetingsOptions,
	isBusinessDay func(time.Time) bool,
) (string, error) {
	return GenerateMeetingsICalForTokenFrom(ctx, db, token, time.Now(), lookaheadDays, opts, isBusinessDay)
}

func GenerateMeetingsICalForTokenFrom(
	ctx context.Context,
	db *database.DB,
	token string,
	from time.Time,
	lookaheadDays int,
	opts MeetingsOptions,
	isBusinessDay func(time.Time) bool,
) (string, error) {
	// Validate token exists (re-use calendar subscription tokens).
	if _, err := db.GetMemberByToken(ctx, token); err != nil {
		return "", fmt.Errorf("invalid token: %w", err)
	}

	opts = opts.normalized()
	loc, err := time.LoadLocation(opts.Timezone)
	if err != nil {
		loc = time.UTC
	}

	src, err := newMeetingsSource(ctx, db)
	if err != nil {
		return "", err
	}

	generator := NewICalGeneratorWithMetadata(
		"Support Meetings Calendar",
		"Daily morning meeting (Tue-Fri) and project meeting (Mon)",
	)
	generator.AddTimezoneSupport(opts.Timezone)

	// The window starts on the day the meetings are on: the display
	// timezone's date, not the server's and not UTC. The meetings are
	// timed events in that timezone, so their days are its days.
	//
	// The rota feed's window is the UTC day instead, because the
	// rota's rows are all-day events dated in UTC. The two feeds
	// therefore cover different days for the two hours between the
	// day boundaries -- by design, since each feed's content is
	// dated in the timezone that feed renders.
	start := from.In(loc)
	end := start.AddDate(0, 0, lookaheadDays)

	for d := start; d.Before(end); d = d.AddDate(0, 0, 1) {
		if isBusinessDay != nil && !isBusinessDay(d) {
			continue
		}

		if err := addMeetingForDay(ctx, src, generator, d, loc, opts); err != nil {
			return "", err
		}
	}

	return generator.Serialize()
}

func addMeetingForDay(ctx context.Context, src *meetingsSource, g *ICalGenerator, day time.Time, loc *time.Location, opts MeetingsOptions) error {
	switch day.Weekday() {
	case time.Monday:
		return addProjectMeetingEvent(ctx, src, g, day, loc, opts)
	case time.Tuesday, time.Wednesday, time.Thursday, time.Friday:
		return addMorningMeetingEvent(ctx, src, g, day, loc, opts)
	case time.Saturday, time.Sunday:
		return nil
	}

	return nil
}

func addMorningMeetingEvent(ctx context.Context, src *meetingsSource, g *ICalGenerator, day time.Time, loc *time.Location, opts MeetingsOptions) error {
	dateStr := day.In(loc).Format(meetingDateLayout)
	uid := fmt.Sprintf("meeting-morning-%s@supportrota", strings.ReplaceAll(dateStr, "-", ""))

	event := g.calendar.AddEvent(uid)
	startAt := time.Date(day.Year(), day.Month(), day.Day(), meetingStartHour, meetingStartMinute, 0, 0, loc)
	endAt := startAt.Add(morningMeetingMinutes * time.Minute)

	setTimedEventWithTZID(event, startAt, endAt, opts.Timezone)
	event.SetSummary(morningMeetingSummary)
	event.SetStatus(ics.ObjectStatusConfirmed)
	event.SetSequence(0)
	event.SetModifiedAt(time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC))

	if opts.TeamsURL != "" {
		event.SetLocation(opts.TeamsURL)
		event.SetURL(opts.TeamsURL)
	}

	rendered, err := renderMorningMeeting(ctx, src, day, loc, opts)
	if err != nil {
		return err
	}
	event.SetDescription(rendered.Text)
	setAltDescHTML(event, string(rendered.HTML))
	return nil
}

func addProjectMeetingEvent(ctx context.Context, src *meetingsSource, g *ICalGenerator, day time.Time, loc *time.Location, opts MeetingsOptions) error {
	dateStr := day.In(loc).Format(meetingDateLayout)
	uid := fmt.Sprintf("meeting-project-%s@supportrota", strings.ReplaceAll(dateStr, "-", ""))

	event := g.calendar.AddEvent(uid)
	startAt := time.Date(day.Year(), day.Month(), day.Day(), meetingStartHour, meetingStartMinute, 0, 0, loc)
	endAt := startAt.Add(projectMeetingMinutes * time.Minute)

	setTimedEventWithTZID(event, startAt, endAt, opts.Timezone)
	event.SetSummary(projectMeetingSummary)
	event.SetStatus(ics.ObjectStatusConfirmed)
	event.SetSequence(0)
	event.SetModifiedAt(time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC))

	if opts.TeamsURL != "" {
		event.SetLocation(opts.TeamsURL)
		event.SetURL(opts.TeamsURL)
	}

	rendered, err := renderProjectMeeting(ctx, src, day, loc, opts)
	if err != nil {
		return err
	}
	event.SetDescription(rendered.Text)
	setAltDescHTML(event, string(rendered.HTML))
	return nil
}

// buildMeetingDescriptionHTML renders the HTML template with the
// day's data.
func buildMeetingDescriptionHTML(data meetingDescriptionData, opts MeetingsOptions) (string, error) {
	var b bytes.Buffer
	tmpl, err := loadMeetingHTMLTemplate(opts.TemplateHTMLPath)
	if err != nil {
		return "", err
	}
	if err := tmpl.Execute(&b, data); err != nil {
		return "", err
	}
	return b.String(), nil
}

func memberNames(members []database.TeamMember) []string {
	out := make([]string, 0, len(members))
	for _, m := range members {
		out = append(out, m.Name)
	}
	return out
}

func safeHTTPURL(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	if u.Host == "" {
		return ""
	}
	return raw
}

func supportLine(supportName string, supportIsCover bool) string {
	if supportName == "" {
		return "Unassigned"
	}
	line := supportName
	if supportIsCover {
		line += " (COVER)"
	}
	return line
}

func shuffleOrderLines(order []database.TeamMember, supportName string) []string {
	out := make([]string, 0, len(order))
	for _, m := range order {
		name := m.Name
		if supportName != "" && strings.EqualFold(m.Name, supportName) {
			name += " (HAT)"
		}
		out = append(out, name)
	}
	return out
}

func agendaLines(includeJazzHands bool) []string {
	agenda := []string{"Shuffle: what you're doing today."}
	if includeJazzHands {
		agenda = append(agenda, "JazzHands: say anything.")
	}
	return agenda
}

// buildMeetingDescription renders the text template with the day's
// data.
func buildMeetingDescription(data meetingDescriptionData, opts MeetingsOptions) (string, error) {
	var b bytes.Buffer
	tmpl, err := loadMeetingTextTemplate(opts.TemplateTextPath)
	if err != nil {
		return "", err
	}
	if err := tmpl.Execute(&b, data); err != nil {
		return "", err
	}
	return b.String(), nil
}

func buildMeetingDescriptionData(
	ctx context.Context,
	src *meetingsSource,
	dateStr string,
	meetingName string,
	meetingSeedKey string,
	includeJazzHands bool,
	opts MeetingsOptions,
) (meetingDescriptionData, error) {
	present, away, err := getPresenceForDate(ctx, src, dateStr)
	if err != nil {
		return meetingDescriptionData{}, err
	}

	supportName, _, supportIsCover, err := getSupportForDate(ctx, src.db, dateStr)
	if err != nil {
		return meetingDescriptionData{}, err
	}

	seedKey := normalizeSeedKey(meetingSeedKey, meetingName)
	order := shuffledOrder(present, opts.SeedSalt+"|"+dateStr+"|"+seedKey)
	linkData := buildMeetingLinkTemplateData(selectMeetingLinks(meetingSeedKey, opts))

	return meetingDescriptionData{
		MeetingName: meetingName,
		TeamsURL:    safeHTTPURL(opts.TeamsURL),
		Links:       linkData,
		Present:     memberNames(present),
		Away:        memberNames(away),
		Support:     supportLine(supportName, supportIsCover),
		Shuffle:     shuffleOrderLines(order, supportName),
		Agenda:      agendaLines(includeJazzHands),
	}, nil
}

func normalizeSeedKey(seedKey string, fallback string) string {
	if strings.TrimSpace(seedKey) == "" {
		return fallback
	}
	return seedKey
}

func selectMeetingLinks(meetingSeedKey string, opts MeetingsOptions) []MeetingLink {
	// Default.
	links := opts.Links

	switch meetingSeedKey {
	case morningMeetingSeedKey:
		if len(opts.MorningLinks) > 0 {
			return opts.MorningLinks
		}
	case projectMeetingSeedKey:
		if len(opts.ProjectLinks) > 0 {
			return opts.ProjectLinks
		}
	}

	return links
}

func buildMeetingLinkTemplateData(links []MeetingLink) []meetingLinkTemplateData {
	out := make([]meetingLinkTemplateData, 0, len(links))
	for _, l := range links {
		if strings.TrimSpace(string(l.HTML)) != "" {
			out = append(out, meetingLinkTemplateData{HTML: l.HTML, Text: "(HTML link)"})
			continue
		}
		label := strings.TrimSpace(l.Label)
		linkURL := safeHTTPURL(strings.TrimSpace(l.URL))
		if label == "" || linkURL == "" {
			continue
		}
		out = append(out, meetingLinkTemplateData{Label: label, URL: linkURL, Text: label + ": " + linkURL})
	}
	return out
}

func setTimedEventWithTZID(event *ics.VEvent, startAt, endAt time.Time, timezone string) {
	if timezone == "" {
		// Fall back to the library's default behavior.
		event.SetStartAt(startAt)
		event.SetEndAt(endAt)
		return
	}

	// Use TZID so clients render the time in the given zone (including DST).
	// We intentionally do not append 'Z' (UTC) here.
	event.AddProperty(ics.ComponentPropertyDtStart, startAt.Format("20060102T150405"), ics.WithTZID(timezone))
	event.AddProperty(ics.ComponentPropertyDtEnd, endAt.Format("20060102T150405"), ics.WithTZID(timezone))
}

// getPresenceForDate returns the people at the meeting and the people
// who are not.
//
// The split is the one the rota feed uses: on site, on leave and
// working from home. A colleague working from home is at the meeting
// — the meeting is a call — so they are with the people who are
// there, and only the people on leave are away.
func getPresenceForDate(ctx context.Context, src *meetingsSource, dateStr string) ([]database.TeamMember, []database.TeamMember, error) {
	leaveRecords, err := src.db.GetLeaveByDate(ctx, dateStr)
	if err != nil {
		return nil, nil, err
	}

	wfhRequests, err := src.db.GetWFHRequestsByDateAndStatus(ctx, dateStr, database.WFHStatusApproved)
	if err != nil {
		return nil, nil, err
	}

	onSite, onLeave, wfh := splitActiveByFlags(src.members, leaveRecords, wfhRequests, dateStr)

	present := make([]database.TeamMember, 0, len(onSite)+len(wfh))
	away := make([]database.TeamMember, 0, len(onLeave))
	for _, m := range onSite {
		present = append(present, database.TeamMember{ID: m.ID, Name: m.Name, Email: m.Email})
	}
	for _, m := range wfh {
		present = append(present, database.TeamMember{ID: m.ID, Name: m.Name, Email: m.Email})
	}
	for _, m := range onLeave {
		away = append(away, database.TeamMember{ID: m.ID, Name: m.Name, Email: m.Email})
	}

	sort.Slice(present, func(i, j int) bool { return present[i].Name < present[j].Name })
	sort.Slice(away, func(i, j int) bool { return away[i].Name < away[j].Name })

	return present, away, nil
}

// getSupportForDate returns the on-call member for the given date.
// The "support" naming matches the meetings-snapshot call site;
// semantically it is identical to getHATForDate in presence.go
// (the day's assignment is either the original HAT or a cover),
// so this is a thin alias to keep the call site readable.
func getSupportForDate(ctx context.Context, db *database.DB, dateStr string) (string, string, bool, error) {
	return getHATForDate(ctx, db, dateStr)
}

func shuffledOrder(present []database.TeamMember, seedKey string) []database.TeamMember {
	return stableShuffle(present, seedKey)
}

// DayMeetings is the rendered output for a single date's meetings.
// Used by the web layer to display meetings on the dashboard.
type DayMeetings struct {
	Date     string
	Meetings []MeetingRender
}

// MeetingRender is one meeting's rendered text and HTML for a date.
// Both fields are produced by the operator's meetings templates; the
// text is suitable for preformatted blocks, the HTML for
// passthrough rendering in a host html/template page.
type MeetingRender struct {
	Name      string
	StartTime string
	EndTime   string
	Text      string
	HTML      template.HTML
	TeamsURL  string
}

// GenerateMeetingsForDate returns the rendered meetings for a single
// date. The date is parsed in the configured timezone; weekends and
// non-business days return an empty result. Used by the web layer to
// show a per-day view of the meetings calendar.
func GenerateMeetingsForDate(
	ctx context.Context,
	db *database.DB,
	dateStr string,
	opts MeetingsOptions,
	isBusinessDay func(time.Time) bool,
) (*DayMeetings, error) {
	opts = opts.normalized()
	loc, err := time.LoadLocation(opts.Timezone)
	if err != nil {
		loc = time.UTC
	}

	day, err := time.ParseInLocation(meetingDateLayout, dateStr, loc)
	if err != nil {
		return nil, fmt.Errorf("parse date %q: %w", dateStr, err)
	}

	if isBusinessDay != nil && !isBusinessDay(day) {
		return &DayMeetings{Date: dateStr, Meetings: nil}, nil
	}

	src, err := newMeetingsSource(ctx, db)
	if err != nil {
		return nil, err
	}

	meetings, err := renderWeekdayMeetings(ctx, src, day, loc, opts)
	if err != nil {
		return nil, err
	}

	return &DayMeetings{Date: dateStr, Meetings: meetings}, nil
}

// renderWeekdayMeetings renders the meeting the weekday carries, and
// nothing for a day that carries none.
func renderWeekdayMeetings(ctx context.Context, src *meetingsSource, day time.Time, loc *time.Location, opts MeetingsOptions) ([]MeetingRender, error) {
	switch day.Weekday() {
	case time.Monday:
		m, err := renderProjectMeeting(ctx, src, day, loc, opts)
		if err != nil {
			return nil, err
		}
		return []MeetingRender{m}, nil
	case time.Tuesday, time.Wednesday, time.Thursday, time.Friday:
		m, err := renderMorningMeeting(ctx, src, day, loc, opts)
		if err != nil {
			return nil, err
		}
		return []MeetingRender{m}, nil
	case time.Saturday, time.Sunday:
		// No meetings on weekends. The isBusinessDay check above
		// already returns an empty result for non-business days, so
		// this branch is mostly defensive.
	}
	return nil, nil
}

// renderMorningMeeting produces the rendered text and HTML for a
// morning-shuffle meeting on the given day.
func renderMorningMeeting(ctx context.Context, src *meetingsSource, day time.Time, loc *time.Location, opts MeetingsOptions) (MeetingRender, error) {
	dateStr := day.In(loc).Format(meetingDateLayout)
	startAt := time.Date(day.Year(), day.Month(), day.Day(), meetingStartHour, meetingStartMinute, 0, 0, loc)
	endAt := startAt.Add(morningMeetingMinutes * time.Minute)

	// The day's data is built once: the text and the HTML render
	// from the same snapshot, so the two never disagree about who is
	// there — and the day's presence is read once, not twice.
	data, err := buildMeetingDescriptionData(ctx, src, dateStr, morningMeetingSummary, morningMeetingSeedKey, true, opts)
	if err != nil {
		return MeetingRender{}, err
	}
	text, err := buildMeetingDescription(data, opts)
	if err != nil {
		return MeetingRender{}, err
	}
	html, err := buildMeetingDescriptionHTML(data, opts)
	if err != nil {
		return MeetingRender{}, err
	}

	return MeetingRender{
		Name:      morningMeetingSummary,
		StartTime: startAt.Format("15:04"),
		EndTime:   endAt.Format("15:04"),
		Text:      text,
		HTML:      template.HTML(html), //nolint:gosec // html was produced by html/template and is already escaped.
		TeamsURL:  opts.TeamsURL,
	}, nil
}

// renderProjectMeeting produces the rendered text and HTML for a
// project-shuffle meeting on the given day.
func renderProjectMeeting(ctx context.Context, src *meetingsSource, day time.Time, loc *time.Location, opts MeetingsOptions) (MeetingRender, error) {
	dateStr := day.In(loc).Format(meetingDateLayout)
	startAt := time.Date(day.Year(), day.Month(), day.Day(), meetingStartHour, meetingStartMinute, 0, 0, loc)
	endAt := startAt.Add(projectMeetingMinutes * time.Minute)

	// The day's data is built once: the text and the HTML render
	// from the same snapshot, so the two never disagree about who is
	// there — and the day's presence is read once, not twice.
	data, err := buildMeetingDescriptionData(ctx, src, dateStr, projectMeetingSummary, projectMeetingSeedKey, false, opts)
	if err != nil {
		return MeetingRender{}, err
	}
	text, err := buildMeetingDescription(data, opts)
	if err != nil {
		return MeetingRender{}, err
	}
	html, err := buildMeetingDescriptionHTML(data, opts)
	if err != nil {
		return MeetingRender{}, err
	}

	return MeetingRender{
		Name:      projectMeetingSummary,
		StartTime: startAt.Format("15:04"),
		EndTime:   endAt.Format("15:04"),
		Text:      text,
		HTML:      template.HTML(html), //nolint:gosec // html was produced by html/template and is already escaped.
		TeamsURL:  opts.TeamsURL,
	}, nil
}
