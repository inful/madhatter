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

	// Try the standard library parser first
	reader := bytes.NewReader([]byte(content))
	cal, err := ics.ParseCalendar(reader)
	if err != nil {
		// If standard parser fails, try fallback parser
		return parseICalContentFallback(content)
	}

	events := cal.Events()
	holidays := make([]Holiday, 0, len(events))

	for _, event := range events {
		holiday, err := extractHolidayFromEvent(event)
		if err != nil {
			// Skip invalid events but log for debugging
			continue
		}
		holidays = append(holidays, holiday)
	}

	// If no events found, try fallback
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

// extractHolidayFromEvent extracts a holiday from an iCal event.
func extractHolidayFromEvent(event *ics.VEvent) (Holiday, error) {
	// Get event summary (holiday name)
	summary := event.GetProperty(ics.ComponentPropertySummary)
	if summary == nil || summary.Value == "" {
		return Holiday{}, errors.New("event has no summary")
	}

	name := summary.Value

	// Get event date - try DTSTART first, then DTSTART;VALUE=DATE
	var dateStr string

	dtStart := event.GetProperty(ics.ComponentPropertyDtStart)
	if dtStart != nil {
		// Parse the date
		dateStr = dtStart.Value
	}

	// If DTSTART is not available or invalid, try to get from other properties
	if dateStr == "" {
		return Holiday{}, errors.New("event has no start date")
	}

	// Parse the date to ensure it's valid and convert to YYYY-MM-DD format
	parsedDate, err := parseICalDate(dateStr)
	if err != nil {
		return Holiday{}, fmt.Errorf("invalid date format %s: %w", dateStr, err)
	}

	// Validate the date
	if err := ValidateHolidayDate(parsedDate); err != nil {
		return Holiday{}, fmt.Errorf("invalid holiday date: %w", err)
	}

	return Holiday{
		Date: parsedDate,
		Name: sanitizeHolidayName(name),
	}, nil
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
