package holiday

import (
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/inful/madhatter/internal/dates"
)

const (
	yearsAhead = 2
)

// Holiday represents a holiday event.
type Holiday struct {
	Date string `json:"date"` // YYYY-MM-DD format
	Name string `json:"name"`
}

// Store manages holidays in memory with thread-safe operations.
//
// The holidays are kept per feed. A feed that fails to fetch keeps
// the holidays it delivered last time: replacing the whole set with
// whatever came back would drop the national feed's holidays from
// the rota because the company feed answered with a 500.
type Store struct {
	mu       sync.RWMutex
	feeds    map[string]map[string]Holiday // feed URL -> date -> holiday
	holidays map[string]Holiday            // the feeds merged
	working  WorkingDates                  // dates the operator calls working days
}

// NewStore creates a new holiday store.
func NewStore() *Store {
	return &Store{
		feeds:    make(map[string]map[string]Holiday),
		holidays: make(map[string]Holiday),
	}
}

// UpdateFeed replaces the holidays of one feed. The other feeds keep
// theirs, so a feed that fails to fetch (and is therefore not
// updated) leaves the set it delivered last time in place.
func (s *Store) UpdateFeed(url string, holidays []Holiday) {
	s.mu.Lock()
	defer s.mu.Unlock()

	feed := make(map[string]Holiday, len(holidays))
	for _, h := range holidays {
		feed[h.Date] = h
	}
	s.feeds[url] = feed
	s.rebuildLocked()
}

// RetainFeeds drops the feeds that are no longer configured, so a
// URL removed from HOLIDAY_URLS stops contributing holidays.
func (s *Store) RetainFeeds(urls []string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	keep := make(map[string]bool, len(urls))
	for _, url := range urls {
		keep[url] = true
	}

	for url := range s.feeds {
		if !keep[url] {
			delete(s.feeds, url)
		}
	}
	s.rebuildLocked()
}

// SetWorkingDates sets the dates the operator has declared to be
// working days even though a feed lists them as holidays, and rebuilds
// the merged view. The merged set never holds a working day, so every
// reader of it is correct at once.
func (s *Store) SetWorkingDates(working WorkingDates) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.working = working
	s.rebuildLocked()
}

// rebuildLocked recomputes the merged view from the feeds. The feed
// URLs are walked in a fixed order, so a date two feeds both claim
// always resolves to the same holiday. A date the operator declared a
// working day is dropped: the office is open, so the day must not
// read as a holiday.
func (s *Store) rebuildLocked() {
	urls := make([]string, 0, len(s.feeds))
	for url := range s.feeds {
		urls = append(urls, url)
	}
	sort.Strings(urls)

	merged := make(map[string]Holiday)
	for _, url := range urls {
		for date, holiday := range s.feeds[url] {
			if s.working.containsDate(date) {
				continue
			}
			merged[date] = holiday
		}
	}
	s.holidays = merged
}

// IsHoliday checks if a given date is a holiday.
func (s *Store) IsHoliday(dateStr string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	_, exists := s.holidays[dateStr]
	return exists
}

// GetHoliday returns the holiday for a specific date, if it exists.
func (s *Store) GetHoliday(dateStr string) (Holiday, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	h, exists := s.holidays[dateStr]
	return h, exists
}

// GetUpcomingHolidays returns holidays within the specified number of days from today.
func (s *Store) GetUpcomingHolidays(daysAhead int) []Holiday {
	s.mu.RLock()
	defer s.mu.RUnlock()

	// The app's day is the UTC day: the holiday dates are stored as
	// plain dates against UTC midnights, and the rota, the WFH
	// service and the database's own date('now') all work in UTC.
	//
	// The window starts at TODAY's UTC midnight, not at the current
	// instant: a holiday's date is midnight UTC, which is before any
	// "now" on that day, so comparing against the instant dropped the
	// holiday the team is currently on — the API answered "Found 0
	// upcoming holidays" on Christmas Day.
	today := time.Now().UTC().Truncate(dates.HoursPerDay * time.Hour)
	endDate := today.AddDate(0, 0, daysAhead)

	var result []Holiday
	for _, h := range s.holidays {
		hDate, err := time.Parse("2006-01-02", h.Date)
		if err != nil {
			continue
		}
		if !hDate.Before(today) && hDate.Before(endDate) {
			result = append(result, h)
		}
	}

	// Sort by date using efficient sort
	sort.Slice(result, func(i, j int) bool {
		return result[i].Date < result[j].Date
	})

	return result
}

// GetAllHolidays returns all holidays in the store.
func (s *Store) GetAllHolidays() []Holiday {
	s.mu.RLock()
	defer s.mu.RUnlock()

	result := make([]Holiday, 0, len(s.holidays))
	for _, h := range s.holidays {
		result = append(result, h)
	}
	return result
}

// Clear removes all holidays from the store.
func (s *Store) Clear() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.feeds = make(map[string]map[string]Holiday)
	s.holidays = make(map[string]Holiday)
}

// GetCount returns the number of holidays in the store.
func (s *Store) GetCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return len(s.holidays)
}

// ValidateHolidayDate checks if a date string is valid and within the supported range.
func ValidateHolidayDate(dateStr string) error {
	date, err := time.Parse("2006-01-02", dateStr)
	if err != nil {
		return fmt.Errorf("invalid date format: %s, expected YYYY-MM-DD", dateStr)
	}

	// Check if date is not too far in the past (more than 1 year ago)
	// UTC: the holiday dates are UTC dates, and the app's day is the
	// UTC day.
	oneYearAgo := time.Now().UTC().AddDate(-1, 0, 0)
	if date.Before(oneYearAgo) {
		return fmt.Errorf("date %s is more than 1 year in the past", dateStr)
	}

	// Check if date is not too far in the future (more than 2 years ahead)
	twoYearsAhead := time.Now().UTC().AddDate(yearsAhead, 0, 0)
	if date.After(twoYearsAhead) {
		return fmt.Errorf("date %s is more than 2 years in the future", dateStr)
	}

	return nil
}
