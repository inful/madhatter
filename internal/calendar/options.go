package calendar

import (
	"context"
	"log/slog"
	"os"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/envutil"
)

// DefaultLookaheadDays is how many days of rota a calendar feed
// carries.
//
// One token, one calendar: the web feed and the API feed ask for the
// same window, so a member who subscribes through the API sees the
// same rota, the same holidays and the same significant dates as the
// member who subscribes through the web.
const DefaultLookaheadDays = 90

// SupportCalendarOptionsFromEnv assembles the feed's options from the
// operator's environment variables, the database and the lookups the
// feed needs.
//
// The web feed and the API feed both call it, so the two feeds for the
// same token are the same calendar: the same templates, the same
// alarms, the same holidays and the same per-day presence snapshot.
// A new template variable goes here, once — the two copies this
// replaced had to be changed together, and they did not always.
//
// The significant dates are passed in already converted: the
// significant-dates package imports this one, so this one cannot
// import it back.
//
// The birthday probe is best-effort: a failure drops the birthday
// VEVENTs and nothing else.
func SupportCalendarOptionsFromEnv(
	ctx context.Context,
	db *database.DB,
	holidayLookup HolidayLookup,
	significantDates []CalendarSignificantDate,
) SupportCalendarOptions {
	opts := SupportCalendarOptions{
		SupportDayLinks:                   ParseMeetingLinks(os.Getenv("SUPPORT_DAY_LINKS")),
		WithAlarm:                         true,
		ShuffleSeed:                       os.Getenv("SUPPORT_DAY_SHUFFLE_SEED"),
		HolidayLookup:                     holidayLookup,
		SupportAssignmentTemplateTextPath: os.Getenv("SUPPORT_ASSIGNMENT_TEMPLATE_TEXT_PATH"),
		SupportAssignmentTemplateHTMLPath: os.Getenv("SUPPORT_ASSIGNMENT_TEMPLATE_HTML_PATH"),
		LeaveTemplateTextPath:             os.Getenv("LEAVE_TEMPLATE_TEXT_PATH"),
		LeaveTemplateHTMLPath:             os.Getenv("LEAVE_TEMPLATE_HTML_PATH"),
		HolidayTemplateTextPath:           os.Getenv("HOLIDAY_TEMPLATE_TEXT_PATH"),
		HolidayTemplateHTMLPath:           os.Getenv("HOLIDAY_TEMPLATE_HTML_PATH"),
		BirthdayTemplateTextPath:          os.Getenv("BIRTHDAY_TEMPLATE_TEXT_PATH"),
		BirthdayTemplateHTMLPath:          os.Getenv("BIRTHDAY_TEMPLATE_HTML_PATH"),
		SignificantDates:                  significantDates,
	}
	if envutil.Bool("CALENDAR_BIRTHDAYS_ENABLED", true) {
		if bdays, bErr := db.GetActiveMembersWithBirthdates(ctx); bErr != nil {
			slog.WarnContext(ctx, "birthday probe failed; calendar feed will omit birthday events", "error", bErr)
		} else {
			opts.Birthdays = bdays
		}
	}
	return opts
}
