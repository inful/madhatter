package database

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/inful/madhatter/internal/database/sqlc"
)

// The recurrence values a significant date may carry. A one-shot date
// happens once; a yearly date happens on the same month-day every
// year. The DB CHECK constraint (migration 000036) is the last line;
// the handlers refuse an unknown value before it gets there.
const (
	SignificantDateRecurrenceNone   = "none"
	SignificantDateRecurrenceYearly = "yearly"
)

// significantDateFormat is the string form the significant_dates
// date column uses.
const significantDateFormat = "2006-01-02"

// SignificantDate is one stored significant date: a workplace date
// people must not miss. Dates are strings ("2006-01-02") so the web
// layer can carry them straight from the form; the wrapper converts
// from sqlc's time.Time.
type SignificantDate struct {
	ID          string
	Title       string
	Description string
	Date        string // "2006-01-02"
	Recurrence  string // "none" or "yearly"
	// LeadDays is nil when the item uses the global default.
	LeadDays  *int
	CreatedBy *string
	CreatedAt time.Time
}

// ListSignificantDates returns every significant date, ordered by the
// date it falls on. The admin page lists them all — including the
// ones whose date has passed, which must stay findable and editable.
func (db *DB) ListSignificantDates(ctx context.Context) ([]SignificantDate, error) {
	rows, err := db.queries.ListSignificantDates(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]SignificantDate, 0, len(rows))
	for i := range rows {
		out = append(out, significantDateFromSQLC(rows[i]))
	}
	return out, nil
}

// CreateSignificantDate stores a new significant date and returns it
// with the id and the creation time it was given.
func (db *DB) CreateSignificantDate(ctx context.Context, d SignificantDate) (SignificantDate, error) {
	date, err := time.Parse(significantDateFormat, d.Date)
	if err != nil {
		return SignificantDate{}, errors.New("date must be YYYY-MM-DD")
	}
	if d.Recurrence == "" {
		d.Recurrence = SignificantDateRecurrenceNone
	}

	id := uuid.New().String()
	createdAt := time.Now().UTC()
	params := sqlc.CreateSignificantDateParams{
		ID:          id,
		Title:       d.Title,
		Description: d.Description,
		Date:        date,
		Recurrence:  d.Recurrence,
		LeadDays:    nullableInt(d.LeadDays),
		CreatedBy:   nullableStringPtr(d.CreatedBy),
		CreatedAt:   createdAt,
	}
	if err := db.queries.CreateSignificantDate(ctx, params); err != nil {
		return SignificantDate{}, err
	}

	d.ID = id
	d.CreatedAt = createdAt
	return d, nil
}

// UpdateSignificantDate rewrites a stored significant date. The
// creator column follows the last admin who edited the item, so the
// row keeps pointing at a real user.
func (db *DB) UpdateSignificantDate(ctx context.Context, d SignificantDate) error {
	if d.ID == "" {
		return errors.New("id cannot be empty")
	}
	date, err := time.Parse(significantDateFormat, d.Date)
	if err != nil {
		return errors.New("date must be YYYY-MM-DD")
	}
	if d.Recurrence == "" {
		d.Recurrence = SignificantDateRecurrenceNone
	}

	return db.queries.UpdateSignificantDate(ctx, sqlc.UpdateSignificantDateParams{
		Title:       d.Title,
		Description: d.Description,
		Date:        date,
		Recurrence:  d.Recurrence,
		LeadDays:    nullableInt(d.LeadDays),
		CreatedBy:   nullableStringPtr(d.CreatedBy),
		ID:          d.ID,
	})
}

// DeleteSignificantDate removes a significant date.
func (db *DB) DeleteSignificantDate(ctx context.Context, id string) error {
	if id == "" {
		return errors.New("id cannot be empty")
	}
	return db.queries.DeleteSignificantDate(ctx, id)
}

// significantDateFromSQLC converts one sqlc row into the application
// shape.
func significantDateFromSQLC(row sqlc.SignificantDate) SignificantDate {
	return SignificantDate{
		ID:          row.ID,
		Title:       row.Title,
		Description: row.Description,
		Date:        row.Date.Format(significantDateFormat),
		Recurrence:  row.Recurrence,
		LeadDays:    intFromNull(row.LeadDays),
		CreatedBy:   stringFromNull(row.CreatedBy),
		CreatedAt:   row.CreatedAt.UTC(),
	}
}

// nullableInt wraps an optional number as a nullable column value. A
// nil pointer is stored as NULL, which is how the item says "use the
// global default".
func nullableInt(v *int) sql.NullInt64 {
	if v == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: int64(*v), Valid: true}
}

// intFromNull converts a nullable column back into an optional number.
func intFromNull(v sql.NullInt64) *int {
	if !v.Valid {
		return nil
	}
	n := int(v.Int64)
	return &n
}

// nullableStringPtr wraps an optional string as a nullable column
// value.
func nullableStringPtr(v *string) sql.NullString {
	if v == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: *v, Valid: true}
}

// stringFromNull converts a nullable column back into an optional
// string.
func stringFromNull(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	s := v.String
	return &s
}
