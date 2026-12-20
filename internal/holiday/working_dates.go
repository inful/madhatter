package holiday

import (
	"fmt"
	"log/slog"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	// monthDayLayout is the layout of a recurring working date: the day
	// and the month, without a year.
	monthDayLayout = "01-02"

	// monthDayDashes and exactDateDashes tell the two entry forms
	// apart: MM-DD has one dash, YYYY-MM-DD has two.
	monthDayDashes  = 1
	exactDateDashes = 2
)

// WorkingDates is the set of dates the operator has declared to be
// working days even though a holiday feed lists them as holidays.
//
// An MM-DD entry applies to that day in every year; a YYYY-MM-DD entry
// applies to that date only.
type WorkingDates struct {
	months map[time.Month]map[int]bool // MM-DD entries: every year.
	exact  map[string]bool             // YYYY-MM-DD entries: that date only.
}

// WorkingDatesFromEnv reads the working dates from the
// HOLIDAY_WORKING_DATES environment variable.
func WorkingDatesFromEnv() WorkingDates {
	return ParseWorkingDates(os.Getenv("HOLIDAY_WORKING_DATES"))
}

// ParseWorkingDates parses a comma-separated list of working dates. An
// entry is either MM-DD (that day in every year) or YYYY-MM-DD (that
// date only). An entry that does not parse is logged and skipped: a
// typo must not stop the app from booting.
func ParseWorkingDates(raw string) WorkingDates {
	w := WorkingDates{
		months: make(map[time.Month]map[int]bool),
		exact:  make(map[string]bool),
	}

	for entry := range strings.SplitSeq(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		switch strings.Count(entry, "-") {
		case monthDayDashes:
			w.addMonthDay(entry)
		case exactDateDashes:
			w.addExact(entry)
		default:
			slog.Warn("ignoring invalid holiday working date", "entry", entry)
		}
	}

	return w
}

// addMonthDay adds an MM-DD entry, or skips it with a log line when it
// does not name a real day. The month and the day may be written with
// or without a leading zero.
func (w *WorkingDates) addMonthDay(entry string) {
	t, err := time.Parse(monthDayLayout, padMonthDay(entry))
	if err != nil {
		slog.Warn("ignoring invalid holiday working date", "entry", entry, "error", err)
		return
	}
	days, ok := w.months[t.Month()]
	if !ok {
		days = make(map[int]bool)
		w.months[t.Month()] = days
	}
	days[t.Day()] = true
}

// padMonthDay zero-pads the month and the day of an MM-DD entry, so
// "1-2" parses as "01-02". An entry that is not two numbers is
// returned unchanged, so the parser reports the real problem.
func padMonthDay(entry string) string {
	month, day, ok := strings.Cut(entry, "-")
	if !ok {
		return entry
	}
	m, err := strconv.Atoi(month)
	if err != nil {
		return entry
	}
	d, err := strconv.Atoi(day)
	if err != nil {
		return entry
	}
	return fmt.Sprintf("%02d-%02d", m, d)
}

// addExact adds a YYYY-MM-DD entry, or skips it with a log line when it
// does not name a real date.
func (w *WorkingDates) addExact(entry string) {
	if _, err := time.Parse(time.DateOnly, entry); err != nil {
		slog.Warn("ignoring invalid holiday working date", "entry", entry, "error", err)
		return
	}
	w.exact[entry] = true
}

// Contains reports whether the date is one of the working dates: the
// date itself, or the same day in any year.
func (w WorkingDates) Contains(date time.Time) bool {
	if w.exact[date.Format(time.DateOnly)] {
		return true
	}
	return w.months[date.Month()][date.Day()]
}

// containsDate reports whether the given YYYY-MM-DD date is one of the
// working dates. A date that does not parse is not one of them.
func (w WorkingDates) containsDate(dateStr string) bool {
	t, err := time.Parse(time.DateOnly, dateStr)
	if err != nil {
		return false
	}
	return w.Contains(t)
}

// Len returns the number of entries in the set.
func (w WorkingDates) Len() int {
	total := len(w.exact)
	for _, days := range w.months {
		total += len(days)
	}
	return total
}

// String returns the entries as a comma-separated list, for the
// startup log.
func (w WorkingDates) String() string {
	recurring := make([]string, 0, len(w.months))
	for month, days := range w.months {
		for day := range days {
			recurring = append(recurring, fmt.Sprintf("%02d-%02d", int(month), day))
		}
	}
	sort.Strings(recurring)

	exact := make([]string, 0, len(w.exact))
	for date := range w.exact {
		exact = append(exact, date)
	}
	sort.Strings(exact)

	return strings.Join(append(recurring, exact...), ", ")
}
