// Package significantdates holds the workplace dates people must not
// miss: the deadline for proposing leave for a given period, the day
// the office closes for maintenance, the day a conference starts.
//
// A date is visible from its lead time before it falls due and
// disappears once it has passed. A yearly date re-occurs on the same
// month-day every year, so the leave deadline for the January period
// is entered once rather than once per year.
//
// The app's day is the UTC day (see the internal/dates package), so
// every comparison here is made on UTC dates, not instants: a
// deadline stays visible through the end of its due day.
package significantdates

import (
	"context"
	"sort"
	"time"

	"github.com/inful/madhatter/internal/calendar"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/envutil"
)

// The recurrence values an item may carry.
const (
	// RecurrenceNone is a date that happens once.
	RecurrenceNone = "none"
	// RecurrenceYearly is a date that happens on the same month-day
	// every year.
	RecurrenceYearly = "yearly"
)

const (
	// defaultAheadDays is how many days before a date it becomes
	// visible when the operator has not said otherwise.
	defaultAheadDays = 7

	// dateFormat is the string form every date in this package uses.
	dateFormat = "2006-01-02"

	// yearlySearchYears bounds the scan for a yearly item's next
	// occurrence. The Gregorian calendar puts at most eight years
	// between two leap days (2096 -> 2104), so eight years of
	// look-ahead always finds one.
	yearlySearchYears = 8
)

// SignificantDate is one stored item.
//
// It is the storage shape the database package owns: the dates are
// strings so the web layer can carry them straight from the form.
type SignificantDate = database.SignificantDate

// Occurrence is a concrete date an item falls on. It carries the item
// it came from, with Date replaced by the occurrence's own date —
// a yearly item's stored date is its first occurrence, not the one
// that is due now.
type Occurrence struct {
	SignificantDate
	Date string // the occurrence's own date
}

// Service owns the significant dates: it reads them, works out when
// they are visible, and stores the changes an admin makes.
type Service struct {
	db        *database.DB
	aheadDays int
}

// LoadConfigFromEnv returns the operator's default lead time: how
// many days before a date it becomes visible. An item's own lead time
// overrides it.
func LoadConfigFromEnv() int {
	return max(0, envutil.Int("SIGNIFICANT_DATES_AHEAD_DAYS", defaultAheadDays))
}

// NewService builds the service over the given database. aheadDays
// is the default lead time for the items that do not carry their own.
func NewService(db *database.DB, aheadDays int) *Service {
	return &Service{db: db, aheadDays: max(0, aheadDays)}
}

// List returns every stored item: the admin page shows them all,
// including the ones whose date has passed — those must stay
// findable and editable.
func (s *Service) List(ctx context.Context) ([]SignificantDate, error) {
	return s.db.ListSignificantDates(ctx)
}

// Visible returns the occurrences that are due soon: today is on or
// after occurrence − lead and on or before the occurrence. They come
// soonest first.
//
// This is the single query the dashboard, the leave-proposal form and
// the leave requests list share.
func (s *Service) Visible(ctx context.Context, now time.Time) ([]Occurrence, error) {
	items, err := s.List(ctx)
	if err != nil {
		return nil, err
	}

	today := utcDay(now)
	out := make([]Occurrence, 0, len(items))
	for i := range items {
		occ, ok := nextOccurrence(items[i], today)
		if !ok {
			continue
		}
		// The occurrence is never before today (that is what
		// nextOccurrence returns), so the window's upper edge is
		// already satisfied.
		if today.Before(occ.AddDate(0, 0, -s.leadDays(items[i]))) {
			continue
		}
		out = append(out, occurrenceFor(items[i], occ))
	}
	sortOccurrences(out)
	return out, nil
}

// OccurrencesInRange returns every occurrence between the two dates,
// lead window or not: the calendar feed asks for its own window, so a
// deadline three weeks out belongs in it even when the banner has
// not appeared yet.
func (s *Service) OccurrencesInRange(ctx context.Context, from, to time.Time) ([]Occurrence, error) {
	items, err := s.List(ctx)
	if err != nil {
		return nil, err
	}

	fromDay := utcDay(from)
	toDay := utcDay(to)
	out := make([]Occurrence, 0, len(items))
	for i := range items {
		for _, occ := range occurrencesIn(items[i], fromDay, toDay) {
			out = append(out, occurrenceFor(items[i], occ))
		}
	}
	sortOccurrences(out)
	return out, nil
}

// Create stores a new item. The actor is the admin who made it: it
// is recorded as the item's creator and never taken from the form.
func (s *Service) Create(ctx context.Context, d SignificantDate, actorUserID string) (SignificantDate, error) {
	d.CreatedBy = actorOrNil(actorUserID, d.CreatedBy)
	return s.db.CreateSignificantDate(ctx, d)
}

// Update rewrites a stored item. The actor is the admin who made the
// change: it becomes the item's creator, so the row keeps pointing
// at a real user.
func (s *Service) Update(ctx context.Context, d SignificantDate, actorUserID string) error {
	d.CreatedBy = actorOrNil(actorUserID, d.CreatedBy)
	return s.db.UpdateSignificantDate(ctx, d)
}

// Delete removes an item.
func (s *Service) Delete(ctx context.Context, id string) error {
	return s.db.DeleteSignificantDate(ctx, id)
}

// CalendarDates converts the occurrences into the calendar layer's
// shape, so a feed can carry them.
func CalendarDates(occurrences []Occurrence) []calendar.CalendarSignificantDate {
	out := make([]calendar.CalendarSignificantDate, 0, len(occurrences))
	for i := range occurrences {
		out = append(out, calendar.CalendarSignificantDate{
			ID:          occurrences[i].ID,
			Title:       occurrences[i].Title,
			Description: occurrences[i].Description,
			Date:        occurrences[i].Date,
		})
	}
	return out
}

// leadDays returns the item's own lead time, or the service default
// when the item carries none.
func (s *Service) leadDays(d SignificantDate) int {
	if d.LeadDays != nil {
		return *d.LeadDays
	}
	return s.aheadDays
}

// actorOrNil returns the actor's id as the item's creator. An empty
// actor leaves the column as it was.
func actorOrNil(actorUserID string, current *string) *string {
	if actorUserID == "" {
		return current
	}
	return &actorUserID
}

// occurrenceFor pairs an item with one of its occurrences.
func occurrenceFor(d SignificantDate, occ time.Time) Occurrence {
	return Occurrence{SignificantDate: d, Date: occ.Format(dateFormat)}
}

// sortOccurrences orders the occurrences soonest first.
func sortOccurrences(occurrences []Occurrence) {
	sort.SliceStable(occurrences, func(i, j int) bool {
		return occurrences[i].Date < occurrences[j].Date
	})
}

// utcDay truncates an instant to the UTC day it falls on. The app's
// day is the UTC day, so a deadline stays visible through the end of
// its due day rather than until midnight on it.
func utcDay(t time.Time) time.Time {
	utc := t.UTC()
	return time.Date(utc.Year(), utc.Month(), utc.Day(), 0, 0, 0, 0, time.UTC)
}

// nextOccurrence returns the item's first occurrence on or after the
// given day, and whether there is one.
//
// A one-shot item occurs on its own date. A yearly item occurs on the
// same month-day every year; the stored year is its first occurrence,
// so the scan starts there. 29 February has no occurrence in a year
// that is not a leap year, and that year is skipped.
func nextOccurrence(d SignificantDate, from time.Time) (time.Time, bool) {
	stored, err := time.Parse(dateFormat, d.Date)
	if err != nil {
		return time.Time{}, false
	}
	if d.Recurrence != RecurrenceYearly {
		if stored.Before(from) {
			return time.Time{}, false
		}
		return stored, true
	}

	startYear := max(stored.Year(), from.Year())
	for year := startYear; year <= startYear+yearlySearchYears; year++ {
		candidate := time.Date(year, stored.Month(), stored.Day(), 0, 0, 0, 0, time.UTC)
		if !sameMonthDay(candidate, stored) {
			continue
		}
		if !candidate.Before(from) {
			return candidate, true
		}
	}
	return time.Time{}, false
}

// occurrencesIn returns every occurrence of the item between the two
// days, inclusive.
func occurrencesIn(d SignificantDate, from, to time.Time) []time.Time {
	stored, err := time.Parse(dateFormat, d.Date)
	if err != nil {
		return nil
	}
	if d.Recurrence != RecurrenceYearly {
		if stored.Before(from) || stored.After(to) {
			return nil
		}
		return []time.Time{stored}
	}

	var out []time.Time
	for year := max(stored.Year(), from.Year()); year <= to.Year(); year++ {
		candidate := time.Date(year, stored.Month(), stored.Day(), 0, 0, 0, 0, time.UTC)
		if !sameMonthDay(candidate, stored) {
			continue
		}
		if candidate.Before(from) || candidate.After(to) {
			continue
		}
		out = append(out, candidate)
	}
	return out
}

// sameMonthDay reports whether the date carries the month and day it
// was asked for. time.Date normalises 29 February in a non-leap year
// to 1 March, so the normalised date's month or day differs.
func sameMonthDay(t, want time.Time) bool {
	return t.Month() == want.Month() && t.Day() == want.Day()
}
