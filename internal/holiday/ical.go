package holiday

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	ics "github.com/arran4/golang-ical"
)

const (
	httpTimeout     = 30 * time.Second
	maxSplitParts   = 2
	minDateLength   = 8
	maxRedirects    = 10               // Maximum number of redirects to prevent loops and attacks
	maxResponseSize = 10 * 1024 * 1024 // 10MB maximum response size to prevent DoS
)

// ICalFetcher handles fetching and parsing iCal feeds from remote URLs.
type ICalFetcher struct {
	client *http.Client
}

// NewICalFetcher creates a new iCal fetcher with a default HTTP client.
// unwrapFeedError strips the feed URL from a client's error.
//
// The client wraps every failure in a *url.Error, which repeats the
// URL -- and the URL can carry a credential. The inner error says the
// same thing without it.
func unwrapFeedError(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Err != nil {
		return urlErr.Err
	}
	return err
}

func NewICalFetcher() *ICalFetcher {
	return &ICalFetcher{
		client: &http.Client{
			Timeout: httpTimeout,
			// Follow redirects with a reasonable limit to prevent loops and attacks
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= maxRedirects {
					return http.ErrUseLastResponse
				}
				return nil
			},
		},
	}
}

// FetchAndParse fetches an iCal feed from a URL and parses it into holidays.
func (f *ICalFetcher) FetchAndParse(ctx context.Context, url string) ([]Holiday, error) {
	// Create HTTP request with context
	// The feed URL can carry a credential (a token in the path or the
	// query), and the error reaches three places: the operator's log,
	// the error tracker (a third-party system) and the public
	// /api/v1/holidays/status endpoint. The error therefore does not
	// name the URL; the operator's log line below does.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		slog.Error("could not build the holiday feed request", "url", url, "error", err)
		return nil, fmt.Errorf("failed to create the holiday feed request: %w", err)
	}

	// Fetch the iCal content
	resp, err := f.client.Do(req)
	if err != nil {
		slog.Error("could not fetch the holiday feed", "url", url, "error", err)
		return nil, fmt.Errorf("failed to fetch the holiday feed: %w", unwrapFeedError(err))
	}

	// Ensure body is closed and limit reading to prevent DoS
	limitedReader := io.LimitReader(resp.Body, maxResponseSize)
	body, readErr := io.ReadAll(limitedReader)
	closeErr := resp.Body.Close()

	// Handle close error
	if closeErr != nil {
		return nil, fmt.Errorf("failed to close response body: %w", closeErr)
	}

	// Handle read error
	if readErr != nil {
		return nil, fmt.Errorf("failed to read response body: %w", readErr)
	}

	// Check if response was truncated due to size limit
	if len(body) >= int(maxResponseSize) {
		return nil, fmt.Errorf("response size exceeds maximum allowed %d bytes", maxResponseSize)
	}

	if resp.StatusCode != http.StatusOK {
		// The feed URL can carry a credential, and this error reaches
		// the public /api/v1/holidays/status endpoint — so it names
		// the status code and nothing else. The operator's log line
		// carries the URL.
		slog.Error("the holiday feed answered with an error status",
			"url", url, "status", resp.StatusCode)
		return nil, fmt.Errorf("unexpected status code %d from the holiday feed", resp.StatusCode)
	}

	// Parse the iCal content
	return ParseICalContent(string(body))
}

// ParseICalContent parses iCal content and extracts holidays.
func ParseICalContent(content string) ([]Holiday, error) {
	// Trim any leading/trailing whitespace
	content = strings.TrimSpace(content)

	if content == "" {
		return nil, errors.New("empty content")
	}

	// A calendar that starts and never ends was cut off. The fallback
	// parser below would happily return the events it did find, and
	// the caller REPLACES the feed's set with them: a truncated feed
	// would silently drop every holiday it did not carry.
	if strings.Contains(content, "BEGIN:VCALENDAR") && !strings.Contains(content, "END:VCALENDAR") {
		return nil, errors.New("the calendar is truncated: it has no END:VCALENDAR")
	}

	// Try the standard library parser first
	reader := bytes.NewReader([]byte(content))
	cal, err := ics.ParseCalendar(reader)
	if err != nil {
		// If standard parser fails, try fallback parser
		return parseICalContentFallback(content)
	}

	events := cal.Events()
	holidays := make([]Holiday, 0, len(events))

	// A valid calendar with no events: the provider lists no
	// holidays. That is an empty set, not a failure — treating it as
	// a failure kept the stale set alive and reported the same
	// "error" every minute.
	if len(events) == 0 {
		return holidays, nil
	}

	for _, event := range events {
		eventHolidays, err := extractHolidaysFromEvent(event)
		if err != nil {
			// Skip invalid events but log for debugging
			continue
		}
		holidays = append(holidays, eventHolidays...)
	}

	// If no holidays were extracted, try the fallback.
	if len(holidays) == 0 {
		return parseICalContentFallback(content)
	}

	return holidays, nil
}

// parseICalContentFallback provides a fallback parser for malformed iCal content.
func parseICalContentFallback(content string) ([]Holiday, error) {
	var holidays []Holiday
	var currentEvent map[string]string
	inEvent := false

	lines := strings.SplitSeq(content, "\n")
	for line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		switch {
		case isCalendarBoundary(line):
			continue
		case line == "BEGIN:VEVENT":
			inEvent = true
			currentEvent = make(map[string]string)
		case line == "END:VEVENT":
			inEvent = false
			if holiday, err := parseEventFallback(currentEvent); err == nil {
				holidays = append(holidays, holiday)
			}
		case inEvent && strings.Contains(line, ":"):
			parseEventLine(currentEvent, line)
		}
	}

	if len(holidays) == 0 {
		return nil, errors.New("no valid holidays found in content")
	}

	return holidays, nil
}

// isCalendarBoundary checks if a line is a calendar boundary marker.
func isCalendarBoundary(line string) bool {
	return strings.HasPrefix(line, "BEGIN:VCALENDAR") ||
		strings.HasPrefix(line, "VERSION:") ||
		strings.HasPrefix(line, "PRODID:")
}

// parseEventLine parses a key:value line and adds it to the event map.
func parseEventLine(event map[string]string, line string) {
	parts := strings.SplitN(line, ":", maxSplitParts)
	if len(parts) == maxSplitParts {
		key := strings.TrimSpace(parts[0])
		value := strings.TrimSpace(parts[1])
		event[key] = value
	}
}

// parseEventFallback parses an event from a simple key-value map.
func parseEventFallback(event map[string]string) (Holiday, error) {
	// Get summary (holiday name)
	summary, ok := event["SUMMARY"]
	if !ok || summary == "" {
		return Holiday{}, errors.New("no summary")
	}

	// Get DTSTART
	dtStart, ok := event["DTSTART"]
	if !ok || dtStart == "" {
		// Try with VALUE=DATE suffix
		dtStart, ok = event["DTSTART;VALUE=DATE"]
		if !ok || dtStart == "" {
			return Holiday{}, errors.New("no start date")
		}
	}

	// Parse the date
	parsedDate, err := parseICalDate(dtStart)
	if err != nil {
		return Holiday{}, fmt.Errorf("invalid date: %w", err)
	}

	// Validate the date
	if err := ValidateHolidayDate(parsedDate); err != nil {
		return Holiday{}, fmt.Errorf("invalid holiday date: %w", err)
	}

	return Holiday{
		Date: parsedDate,
		Name: sanitizeHolidayName(summary),
	}, nil
}

// extractHolidaysFromEvent extracts the holidays an iCal event
// stands for.
//
// An event can be more than one holiday: a provider that closes the
// office from the 24th to the 27th writes one event with a DTSTART
// and a DTEND, and a yearly holiday — New Year's Day — is written
// once with a recurrence rule.
//
// DTEND is the day AFTER the last day (iCalendar's dates are
// exclusive), so the days are DTSTART..DTEND-1.
func extractHolidaysFromEvent(event *ics.VEvent) ([]Holiday, error) {
	// Get event summary (holiday name)
	summary := event.GetProperty(ics.ComponentPropertySummary)
	if summary == nil || summary.Value == "" {
		return nil, errors.New("event has no summary")
	}

	name := sanitizeHolidayName(summary.Value)

	start, err := eventStartDate(event)
	if err != nil {
		return nil, err
	}

	// The last day of the event: the same day, unless it has a DTEND.
	end := eventLastDay(event, start)

	// A yearly holiday: the same month-day every year. The rota looks
	// a year ahead, so the set has to carry next year's dates too —
	// otherwise New Year's Day is a holiday this year and not the
	// next.
	if isYearlyEvent(event) {
		return yearlyHolidays(start, end, name), nil
	}

	holidays := make([]Holiday, 0, 1)
	for day := start; !day.After(end); day = day.AddDate(0, 0, 1) {
		holiday, err := holidayOnDay(day.Format("2006-01-02"), name)
		if err != nil {
			continue
		}
		holidays = append(holidays, holiday)
	}
	return holidays, nil
}

// eventStartDate reads the event's first day.
func eventStartDate(event *ics.VEvent) (time.Time, error) {
	dtStart := event.GetProperty(ics.ComponentPropertyDtStart)
	if dtStart == nil || dtStart.Value == "" {
		return time.Time{}, errors.New("event has no start date")
	}
	date, err := parseICalDate(dtStart.Value)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid date format %s: %w", dtStart.Value, err)
	}
	start, err := time.Parse("2006-01-02", date)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid holiday date %s: %w", date, err)
	}
	return start, nil
}

// eventLastDay reads the event's last day.
//
// DTEND is the day AFTER the last day (iCalendar's dates are
// exclusive), so a DTEND of the 28th closes the 27th.
func eventLastDay(event *ics.VEvent, start time.Time) time.Time {
	dtEnd := event.GetProperty(ics.ComponentPropertyDtEnd)
	if dtEnd == nil || dtEnd.Value == "" {
		return start
	}
	date, err := parseICalDate(dtEnd.Value)
	if err != nil {
		return start
	}
	last, err := time.Parse("2006-01-02", date)
	if err != nil || !last.After(start) {
		return start
	}
	return last.AddDate(0, 0, -1)
}

// isYearlyEvent reports whether the event repeats every year.
func isYearlyEvent(event *ics.VEvent) bool {
	rrule := event.GetProperty(ics.ComponentPropertyRrule)
	return rrule != nil && strings.Contains(strings.ToUpper(rrule.Value), "FREQ=YEARLY")
}

// The window the yearly expansion covers: the rota reads a year back
// and looks a year ahead.
const (
	holidayYearsBack  = 1
	holidayYearsAhead = 2
	// holidayYearlyCapacity is how many dates a yearly event carries:
	// the years in the window, with room for the event's own days.
	holidayYearlyCapacity = 4
)

// yearlyHolidays returns the same days in every year the rota reads:
// from a year back to two years ahead.
func yearlyHolidays(start, end time.Time, name string) []Holiday {
	now := time.Now().UTC()
	from := now.AddDate(-holidayYearsBack, 0, 0)
	to := now.AddDate(holidayYearsAhead, 0, 0)

	holidays := make([]Holiday, 0, holidayYearlyCapacity)
	for year := from.Year(); year <= to.Year(); year++ {
		for day := start; !day.After(end); day = day.AddDate(0, 0, 1) {
			candidate := time.Date(year, day.Month(), day.Day(), 0, 0, 0, 0, time.UTC)
			if candidate.Month() != day.Month() || candidate.Day() != day.Day() {
				// 29 February has no occurrence in a year that is
				// not a leap year, and that year is skipped: Go's
				// time.Date would have moved it to 1 March.
				continue
			}
			if candidate.Before(from) || candidate.After(to) {
				continue
			}
			holiday, err := holidayOnDay(candidate.Format("2006-01-02"), name)
			if err != nil {
				continue
			}
			holidays = append(holidays, holiday)
		}
	}
	return holidays
}

// holidayOnDay builds the holiday for one day, after the date rules.
func holidayOnDay(date, name string) (Holiday, error) {
	if err := ValidateHolidayDate(date); err != nil {
		return Holiday{}, fmt.Errorf("invalid holiday date: %w", err)
	}
	return Holiday{Date: date, Name: name}, nil
}

// parseICalDate parses various iCal date formats and returns YYYY-MM-DD.
func parseICalDate(dateStr string) (string, error) {
	// Handle different iCal date formats:
	// 1. YYYYMMDD (all-day event)
	// 2. YYYYMMDDTHHMMSSZ (with time, UTC)
	// 3. YYYYMMDDTHHMMSS (with time, no timezone)
	// 4. YYYY-MM-DD (already in our format)

	// Try simple format first
	if len(dateStr) == 10 && dateStr[4] == '-' && dateStr[7] == '-' {
		return dateStr, nil
	}

	// A value with a time and a zone: the app's day is the UTC day,
	// so the value is converted before the date is taken. A holiday
	// at 00:30 in UTC+1 is 23:30 on the day before in UTC, and the
	// rota schedules on UTC dates — the office was treated as open on
	// the day it was closed.
	//
	// The two layouts are the two ways a zone is written: "Z07:00"
	// takes "Z" and "+01:00", "-0700" takes "+0100" and "-0500".
	for _, layout := range []string{"20060102T150405Z07:00", "20060102T150405-0700"} {
		if t, err := time.Parse(layout, dateStr); err == nil {
			return t.UTC().Format("2006-01-02"), nil
		}
	}

	// Parse YYYYMMDD format
	if len(dateStr) >= minDateLength {
		yearStr := dateStr[0:4]
		monthStr := dateStr[4:6]
		dayStr := dateStr[6:8]

		// Validate it's all digits
		for _, c := range yearStr + monthStr + dayStr {
			if c < '0' || c > '9' {
				return "", errors.New("invalid characters in date")
			}
		}

		return fmt.Sprintf("%s-%s-%s", yearStr, monthStr, dayStr), nil
	}

	return "", fmt.Errorf("unrecognized date format: %s", dateStr)
}

// sanitizeHolidayName cleans up the holiday name for display.
func sanitizeHolidayName(name string) string {
	// Remove extra whitespace
	name = strings.TrimSpace(name)

	// Replace multiple spaces with single space
	name = strings.Join(strings.Fields(name), " ")

	return name
}

// FeedResult is the outcome of one feed in a fetch round: the
// holidays it delivered, or the error that stopped it.
type FeedResult struct {
	URL      string
	Holidays []Holiday
	Err      error
}

// FetchFeeds fetches every URL and reports the outcome per feed.
// The per-feed split is what lets a feed that fails keep the
// holidays it delivered last time: the caller updates the store feed
// by feed, and a feed with an error is simply not updated.
func (f *ICalFetcher) FetchFeeds(ctx context.Context, urls []string) []FeedResult {
	results := make([]FeedResult, 0, len(urls))

	for _, url := range urls {
		url = strings.TrimSpace(url)
		if url == "" {
			continue
		}

		holidays, err := f.FetchAndParse(ctx, url)
		results = append(results, FeedResult{URL: url, Holidays: holidays, Err: err})
	}

	return results
}
