package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/inful/madhatter/internal/dates"
	_ "github.com/ncruces/go-sqlite3/driver"
	_ "github.com/ncruces/go-sqlite3/embed"
)

type DB struct {
	queries *sqlc.Queries
	db      *sql.DB
	// path is the file the database lives in. It is empty for the
	// in-memory database. The restore path needs it: the lock file
	// that tells a running server from a free database sits next to
	// it.
	path string
	// holidayChecker, if set, reports whether a given UTC date (year/month/day
	// at midnight UTC) falls on a holiday. Used by feature layers to reject
	// state that would be meaningless on non-working days.
	holidayChecker func(time.Time) bool
}

// Path returns the file the database lives in. It is empty for the
// in-memory database.
func (db *DB) Path() string {
	return db.path
}

// HolidayChecker is the function signature for checking whether a date is a holiday.
type HolidayChecker func(time.Time) bool

// SetHolidayChecker installs a holiday checker used by features that should
// refuse to operate on holidays (e.g. WFH requests). Pass nil to disable.
func (db *DB) SetHolidayChecker(checker HolidayChecker) {
	db.holidayChecker = checker
}

// IsHoliday reports whether the given date falls on a holiday according to the
// installed checker. Returns false if no checker is installed.
func (db *DB) IsHoliday(date time.Time) bool {
	if db.holidayChecker == nil {
		return false
	}
	return db.holidayChecker(date)
}

// busyTimeoutMs bounds how long a statement waits for another
// writer's lock before failing with "database is locked".
//
// It has to be shorter than the HTTP write timeout (15s,
// internal/api): a colliding write otherwise blocks the request past
// the timeout, so the client gets a dead connection instead of an
// error, and the write is lost. Five seconds is long enough that the
// background jobs (outbox worker, WFH settle) and a request never
// trip it in normal operation.
const busyTimeoutMs = 5000

// dsn returns the driver data source name for a database path.
//
// SQLite only parses query parameters (and therefore `_pragma`) when
// the filename is a URI, so a file path is prefixed with "file:".
//
// The in-memory database is a URI too: "mode=memory" is the URI
// spelling of an in-memory database, and it carries the pragmas like
// every other database. Its name is unique per call, so two
// in-memory databases never share one — a SQLite build with the
// shared cache would otherwise hand every connection in the process
// the same database, and the ~50 test databases would collide.
//
// The per-connection PRAGMAs travel in the DSN, not in an ExecContext
// loop. SQLite's PRAGMAs are per-connection and database/sql opens
// more connections as concurrency demands, so a PRAGMA applied
// through the pool only reached the connection that happened to
// serve it — the audit measured secure_delete=ON on connection 1 and
// secure_delete=OFF on connections 2-6. The driver applies every
// `_pragma` to every connection it opens, which is what these
// settings need:
//
//	busy_timeout(5000) — see busyTimeoutMs.
//	journal_mode(WAL)  — file-level; concurrent readers + writers.
//	foreign_keys(1)    — FK enforcement stays on.
//	secure_delete(1)   — zero freed pages so deleted OAuth tokens,
//	                     sessions and leave records do not survive
//	                     page reuse.
//	temp_store(2)      — MEMORY; keep scratch result sets in RAM
//	                     instead of spilling to /tmp.
//	synchronous(1)     — NORMAL; pairs with WAL.
//
// The order matters: busy_timeout first (the driver's own advice),
// and journal_mode before synchronous, because changing the journal
// mode can reset the durability setting.
func dsn(path string) string {
	if strings.HasPrefix(path, "file:") {
		return path
	}
	pragmas := []string{
		"busy_timeout(" + strconv.Itoa(busyTimeoutMs) + ")",
		"journal_mode(WAL)",
		"foreign_keys(1)",
		"secure_delete(1)",
		"temp_store(2)",
		"synchronous(1)",
	}
	parts := make([]string, 0, len(pragmas))
	for _, p := range pragmas {
		parts = append(parts, "_pragma="+p)
	}
	query := strings.Join(parts, "&")
	if path == ":memory:" {
		return "file:" + uuid.New().String() + "?mode=memory&cache=shared&" + query
	}
	return "file:" + path + "?" + query
}

// privateFileMode is the mode for the files that hold the whole
// database: the live database file, its WAL siblings and the
// snapshots. The database carries session tokens, encrypted OAuth
// tokens and API token hashes, so no other local user may read it.
const privateFileMode = 0o600

// isFileBacked reports whether the database lives in a file of its
// own. The in-memory database has none, and a caller-supplied URI
// ("file:...") names one the package cannot derive a path from.
func isFileBacked(path string) bool {
	return path != ":memory:" && !strings.HasPrefix(path, "file:")
}

// chmodFile is os.Chmod, behind a variable so a test can simulate a
// file the process may not chmod.
var chmodFile = os.Chmod

// tightenPermissions sets the mode of a database file to 0600.
//
// A file the process may not chmod — one owned by another user on a
// shared volume, one unpacked from a root-owned tarball — is a
// warning, not an error: the process can still read and write it,
// and refusing to start would take the rota down over a file mode.
func tightenPermissions(path string) {
	if err := chmodFile(path, privateFileMode); err != nil && !os.IsNotExist(err) {
		slog.Warn("could not tighten the permissions of the database file",
			"path", path, "error", err)
	}
}

// secureDatabaseFile tightens the permissions of the database file
// and its WAL siblings to 0600.
//
// The in-memory database has no file, and a caller-supplied URI
// ("file:...") is left alone: the path cannot be derived from it.
func secureDatabaseFile(path string) {
	if !isFileBacked(path) {
		return
	}
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		tightenPermissions(p)
	}
}

// Open opens the database at path without touching the schema.
//
// Only the server may migrate. A CLI command that advanced the
// schema would break a running server — the old binary does not know
// the new columns, so its queries fail ("no such column: ...") and
// every page 500s until the server is restarted — and two processes
// migrating at the same time leave the schema dirty, with the loser
// exiting 1. The other commands open the database as it is: a pending
// migration is the server's business, and a dirty schema must not
// stop a read-only command.
func Open(path string) (*DB, error) {
	if isFileBacked(path) {
		// SQLite creates the WAL and the shared-memory file itself,
		// with the process umask, and it deletes an empty WAL it
		// finds — so the files it creates cannot be pre-created
		// with a mode. The umask is the only lever, and a process
		// that holds the database holds tokens in it.
		setPrivateUmask()
	}

	sqlDB, err := sql.Open("sqlite3", dsn(path))
	if err != nil {
		return nil, err
	}

	// sql.Open is lazy: the file and its WAL siblings only exist
	// once a connection has actually been opened.
	if err := sqlDB.PingContext(context.Background()); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}

	// The database file is the operator's own: it may have been
	// created with a wider mode. The siblings SQLite creates are
	// private already, through the umask.
	secureDatabaseFile(path)

	return &DB{queries: sqlc.New(sqlDB), db: sqlDB, path: path}, nil
}

func New(path string) (*DB, error) {
	db, err := Open(path)
	if err != nil {
		return nil, err
	}

	// Run database migrations
	if err := RunMigrations(db.db); err != nil {
		return nil, err
	}

	return db, nil
}

func (db *DB) Close() error {
	return db.db.Close()
}

// Ping checks that the database is reachable.
//
// It is what the readiness probe asks: the answer says the file is
// there and the connection works. It does not check the schema — the
// server migrates the schema before it starts listening, so a server
// that answers is a server with the schema it was built for.
func (db *DB) Ping(ctx context.Context) error {
	return db.db.PingContext(ctx)
}

// GetQueries returns the underlying sqlc.Queries instance.
// This is needed for auth components that require direct SQLC access.
func (db *DB) GetQueries() *sqlc.Queries {
	return db.queries
}

// WithTx returns a copy of the database whose statements run inside
// the transaction.
//
// The copy shares the pool (so the hand-written statements that use
// it are unaffected) and binds the generated queries to the
// transaction. A caller that needs a write to be atomic across
// several operations uses this: the operations that go through the
// generated queries are inside the transaction, and the ones that do
// not are reads.
//
// The returned copy is a value: it must not be used after the
// transaction ends.
func (db *DB) WithTx(tx *sql.Tx) *DB {
	return &DB{
		queries:        db.queries.WithTx(tx),
		db:             db.db,
		path:           db.path,
		holidayChecker: db.holidayChecker,
	}
}

// BeginTx starts a new transaction. The caller is responsible for
// committing or rolling back. Exposed for code paths that need to
// span multiple queries atomically (e.g. user-approval cleanup).
func (db *DB) BeginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error) {
	return db.db.BeginTx(ctx, opts)
}

func (db *DB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return db.db.ExecContext(ctx, query, args...)
}

// QueryContext runs a read-only SQL query. Exposed mainly for tests and
// one-off inspection; production code should use the typed sqlc queries.
func (db *DB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return db.db.QueryContext(ctx, query, args...)
}

// CreateBackup creates a consistent SQLite database snapshot and returns its bytes.
func (db *DB) CreateBackup(ctx context.Context) ([]byte, error) {
	backupPath := filepath.Join(os.TempDir(), fmt.Sprintf("madhatter-backup-%d.db", time.Now().UnixNano()))
	defer func() {
		_ = os.Remove(backupPath)
	}()

	if err := db.CreateBackupTo(ctx, backupPath); err != nil {
		return nil, err
	}

	//nolint:gosec // backupPath is generated internally with a fixed prefix under os.TempDir.
	backupBytes, err := os.ReadFile(backupPath)
	if err != nil {
		return nil, err
	}

	return backupBytes, nil
}

// CreateBackupTo writes a consistent SQLite database snapshot to backupPath.
// Unlike CreateBackup (which materializes the snapshot in os.TempDir and
// returns the bytes for HTTP streaming), this writes directly to the
// caller's path — the cheap-and-simple primitive the CLI backup command
// uses. The destination file is overwritten on every call.
//
// The snapshot is written to a temp file next to the target and renamed
// over it. The rename is atomic, so a failed run (a killed process, a
// full disk) leaves the operator's last good backup in place. The old
// behavior removed the target first and wrote the new snapshot into the
// gap: between the two the path held nothing, and a failure took the
// backup with it.
//
// The temp file sits in the target's own directory so the rename stays
// on one filesystem — a rename across filesystems is a copy, which is
// not atomic.
func (db *DB) CreateBackupTo(ctx context.Context, backupPath string) error {
	tempFile, err := os.CreateTemp(filepath.Dir(backupPath), ".madhatter-backup-*.db")
	if err != nil {
		return fmt.Errorf("create the temporary backup file: %w", err)
	}
	tempPath := tempFile.Name()
	// VACUUM INTO refuses to write over an existing file, so the
	// placeholder goes away first.
	_ = tempFile.Close()
	_ = os.Remove(tempPath)
	defer func() { _ = os.Remove(tempPath) }()

	if _, err := db.db.ExecContext(ctx, "VACUUM INTO ?", tempPath); err != nil {
		return err
	}

	// VACUUM INTO creates the snapshot with the process umask, so it
	// would sit there world-readable for the length of the write — and
	// it holds the whole database (sessions, API token hashes).
	if err := os.Chmod(tempPath, privateFileMode); err != nil {
		return fmt.Errorf("tighten permissions on %s: %w", backupPath, err)
	}

	if err := os.Rename(tempPath, backupPath); err != nil {
		return fmt.Errorf("move the snapshot into place: %w", err)
	}
	return nil
}

// ErrMemberNotFound is returned when a team member the caller named
// is not on file.
//
// A sentinel, so the surfaces that show a message can map it: the raw
// error text is not something to put on a page.
var ErrMemberNotFound = errors.New("member not found")

// ErrTeamMemberExists is returned when the email is already on file.
//
// The email is the member's identity: it is what a session is matched
// to, and it is unique. A second member with the same email is a
// mistake the caller can see and correct, not a server fault.
var ErrTeamMemberExists = errors.New("a team member with that email already exists")

// ErrAccountExists is returned when the address is free on the member
// table but another person's login account already holds it.
//
// The two rows move together — the account follows the member — so
// the address cannot be taken. The caller is told which table is in
// the way: no team member has that address, and the admin would hunt
// for one that is not there.
var ErrAccountExists = errors.New("that address belongs to another login account")

func (db *DB) AddTeamMember(ctx context.Context, name, email string, birthdate *time.Time) (string, error) {
	if name == "" || email == "" {
		return "", errors.New("name and email cannot be empty")
	}
	// The check lives here so every write path refuses the same
	// values: the web form and the API validate before they get
	// here, but the OAuth sign-up (which writes the display name the
	// identity provider gives) and the CLI's team add do not.
	if err := RejectControlCharacters("name", name); err != nil {
		return "", err
	}
	if err := ValidateEmailAddress(email); err != nil {
		return "", err
	}

	id := uuid.New().String()
	var bday sql.NullTime
	if birthdate != nil {
		bday = sql.NullTime{Time: *birthdate, Valid: true}
	}
	params := sqlc.AddTeamMemberParams{
		ID:        id,
		Name:      name,
		Email:     email,
		Birthdate: bday,
	}

	_, err := db.queries.AddTeamMember(ctx, params)
	if err != nil && isUniqueConstraintError(err) {
		return "", ErrTeamMemberExists
	}
	return id, err
}

func teamMemberFromSQLC(m sqlc.TeamMember) TeamMember {
	tm := TeamMember{
		ID:                     m.ID,
		Name:                   m.Name,
		Email:                  m.Email,
		IsActive:               m.IsActive.Valid && m.IsActive.Int64 == 1,
		RecurringWFHMonday:     m.RecurringWfhMonday == 1,
		RecurringWFHTuesday:    m.RecurringWfhTuesday == 1,
		RecurringWFHWednesday:  m.RecurringWfhWednesday == 1,
		RecurringWFHThursday:   m.RecurringWfhThursday == 1,
		RecurringWFHFriday:     m.RecurringWfhFriday == 1,
		IsExemptFromAssignment: m.IsExemptFromAssignment == 1,
		CreatedAt:              m.CreatedAt.Time,
	}
	if m.Birthdate.Valid {
		t := m.Birthdate.Time
		tm.Birthdate = &t
	}
	tm.IsPermanentWFH = tm.HasPermanentRecurringWFH()
	return tm
}

// GetAllTeamMembers returns every member, active or not.
//
// The pages that name a member — the leave rows, for one — need the
// name of a colleague who has since been deactivated: the active list
// does not carry them, and the row read "Unknown".
func (db *DB) GetAllTeamMembers(ctx context.Context) ([]TeamMember, error) {
	members, err := db.queries.GetAllTeamMembers(ctx)
	if err != nil {
		return nil, err
	}

	result := make([]TeamMember, len(members))
	for i := range members {
		result[i] = teamMemberFromSQLC(members[i])
	}
	return result, nil
}

func (db *DB) GetActiveTeamMembers(ctx context.Context) ([]TeamMember, error) {
	members, err := db.queries.GetActiveTeamMembers(ctx)
	if err != nil {
		return nil, err
	}

	result := make([]TeamMember, len(members))
	for i := range members {
		result[i] = teamMemberFromSQLC(members[i])
	}
	return result, nil
}

// UpcomingBirthday is the dashboard-side view of a member whose
// birthday lands in the banner's window. The Year field is
// preserved so an admin can audit the data, but the dashboard
// surfaces only the Name + DaysUntil + BirthdayMonthDay triple
// — the year is internal.
type UpcomingBirthday struct {
	MemberID         string
	Name             string
	BirthdayMonthDay string // "MM-DD" — for the dashboard banner copy.
	DaysUntil        int    // 0 = today, 7 = exactly one week out.
	BirthYear        int    // 0 when the stored birthdate has no year (rare; preserved for audits).
}

// CalendarBirthday is the calendar-side view of a member whose
// birthdate is set. Distinct from UpcomingBirthday: the calendar
// emits one recurring VEVENT per member (RRULE:FREQ=YEARLY), so the
// shape needs only Name + Birthdate. DaysUntil / BirthYear are not
// exposed because the calendar handles year-to-year rollover
// via RRULE rather than per-event date arithmetic.
//
// Privacy: the year of birth is preserved here for admin
// auditing (the probe reads it from the DB), but the calendar's
// AddBirthday function deliberately drops it before reaching the
// SUMMARY field — the year never lands in the .ics output.
type CalendarBirthday struct {
	// ID is the member's id. The calendar event's UID is built from
	// it: a name is not a key, and two members can carry the same
	// one. With the name in the UID, two colleagues with the same
	// display name and a birthdate produced the same UID, and a
	// calendar client keeps one event per UID — so one of their
	// birthdays silently vanished from every subscriber's calendar.
	ID        string
	Name      string
	Birthdate time.Time // MM-DD is preserved via time.Month() and time.Day()
}

// GetUpcomingBirthdays returns the active members whose MM-DD
// falls in [today, today + windowDays], sorted by DaysUntil
// ascending (today first), then by name for tie-breaking.
//
// The year-wrap case (Dec 28 + 7 days → includes early January)
// is handled by walking the window with time.AddDate rather than
// relying on SQL arithmetic. The query is the cheapest possible
// read of "active members with a birthdate"; the window filter
// runs in Go where the wrap is legible and unit-testable.
func (db *DB) GetUpcomingBirthdays(ctx context.Context, today time.Time, windowDays int) ([]UpcomingBirthday, error) {
	rows, err := db.queries.GetUpcomingBirthdays(ctx)
	if err != nil {
		return nil, err
	}

	// Build the window as a set of MM-DD strings. A member
	// matches when their stored birthdate's MM-DD appears in
	// the set. mMDD() centralizes the canonical "MM-DD" form
	// so a Feb 29 leap-year birthdate matches the same Feb 28
	// window slot in a non-leap year (see leapDayMMDD below).
	//
	// The loop runs 0..windowDays inclusive — "next 7 days"
	// means [today, today+7], 8 calendar days. The dashboard
	// banner copy uses this inclusive endpoint so a birthday
	// exactly a week out still surfaces.
	mmddToOffset := make(map[string]int, windowDays+1)
	for offset := 0; offset <= windowDays; offset++ {
		d := today.AddDate(0, 0, offset)
		mmddToOffset[mMDD(d)] = offset
	}

	result := make([]UpcomingBirthday, 0, len(rows))
	for _, r := range rows {
		if !r.Birthdate.Valid {
			continue // defensive — query already filters IS NOT NULL
		}
		bdayMM := leapDayMMDD(r.Birthdate.Time, today.UTC().Year())
		offset, ok := mmddToOffset[bdayMM]
		if !ok {
			continue
		}
		bd := UpcomingBirthday{
			MemberID:         r.ID,
			Name:             r.Name,
			BirthdayMonthDay: bdayMM,
			DaysUntil:        offset,
		}
		if r.Birthdate.Time.Year() > 1 {
			bd.BirthYear = r.Birthdate.Time.Year()
		}
		result = append(result, bd)
	}

	sort.Slice(result, func(i, j int) bool {
		if result[i].DaysUntil != result[j].DaysUntil {
			return result[i].DaysUntil < result[j].DaysUntil
		}
		return result[i].Name < result[j].Name
	})
	return result, nil
}

// mMDD returns the canonical "MM-DD" form of t in t's location.
// Pulled out so the dashboard probe and any future caller agree
// on the wire format. The leading-zero is mandatory so the
// window set is a stable map key (lexicographic order matches
// chronological order).
func mMDD(t time.Time) string {
	return t.Format("01-02")
}

// GetActiveMembersWithBirthdates returns every active member
// whose birthdate is set. The calendar's per-member and
// team-wide feeds use this to emit one recurring VEVENT per
// member (#60 follow-up). RRULE:FREQ=YEARLY handles year-to-
// year rollover on the calendar client, so the probe does NOT
// need a window or year — it's a single query for "every active
// member with a birthdate on file".
//
// The query has no parameters; callers don't filter the
// result further — they emit one event per returned member.
func (db *DB) GetActiveMembersWithBirthdates(ctx context.Context) ([]CalendarBirthday, error) {
	rows, err := db.queries.GetActiveMembersWithBirthdates(ctx)
	if err != nil {
		return nil, fmt.Errorf("get active members with birthdates: %w", err)
	}

	result := make([]CalendarBirthday, 0, len(rows))
	for _, r := range rows {
		if !r.Birthdate.Valid {
			continue // defensive — query already filters IS NOT NULL
		}
		result = append(result, CalendarBirthday{
			ID:        r.ID,
			Name:      r.Name,
			Birthdate: r.Birthdate.Time,
		})
	}
	return result, nil
}

// leapDayMMDD maps a stored birthdate to its canonical MM-DD
// key. A Feb 29 birthdate collapses to Feb 28 in non-leap
// years — the only way the same person can celebrate a real
// birthday in a non-leap year, since Feb 29 doesn't exist.
// The set is computed from today's calendar (which knows
// whether THIS year is leap), so a member born on Feb 29 will
// show up in the banner on Feb 28 in 2027, 2029, etc.
// leapDayMMDD returns the "MM-DD" form of a birthdate, moving a
// February 29 birthday to February 28 in a year that has no
// February 29.
//
// The birthday is shown on the day it falls in the CURRENT year: the
// 29th in a leap year, the 28th in the three years out of four that
// are not. Without the collapse a February-29 birthday matched no
// window slot at all in a non-leap year, so the banner never appeared.
//
// year is the year of the window the birthday is looked for in.
func leapDayMMDD(birthdate time.Time, year int) string {
	if birthdate.Month() == time.February && birthdate.Day() == 29 && !dates.IsLeapYear(year) {
		return "02-28"
	}
	return birthdate.Format("01-02")
}

func (db *DB) GetMemberByEmail(ctx context.Context, email string) (*TeamMember, error) {
	member, err := db.queries.GetMemberByEmail(ctx, email)
	if err != nil {
		return nil, err
	}

	tm := teamMemberFromSQLC(member)
	return &tm, nil
}

// UpdateTeamMember updates a member's name, address and birthdate.
//
// The address is the only link between the login account and the
// member row, and a session resolves the member through the
// account's address: an admin who corrected a member's address moved
// the member row alone before, so the account kept the old address
// and every later session resolved to no member at all.
//
// Both writes are one transaction: the two rows agree afterwards, or
// neither of them moved.
func (db *DB) UpdateTeamMember(ctx context.Context, id, name, email string, birthdate *time.Time) error {
	if id == "" || name == "" || email == "" {
		return errors.New("id, name and email cannot be empty")
	}
	// The same rule as the create path: a name with a control
	// character is refused wherever it comes from.
	if err := RejectControlCharacters("name", name); err != nil {
		return err
	}
	if err := ValidateEmailAddress(email); err != nil {
		return err
	}

	var bday sql.NullTime
	if birthdate != nil {
		bday = sql.NullTime{Time: *birthdate, Valid: true}
	}
	params := sqlc.UpdateTeamMemberParams{
		ID:        id,
		Name:      name,
		Email:     email,
		Birthdate: bday,
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	if err := db.updateTeamMemberTx(ctx, tx, params); err != nil {
		return err
	}

	return tx.Commit()
}

// updateTeamMemberTx writes the member row and moves the login
// account that carried the old address with it, inside the caller's
// transaction.
//
// The two rows are one decision: an account left on an address the
// member no longer has resolves to no member at all, so the member
// row and the account row move together or not at all.
func (db *DB) updateTeamMemberTx(ctx context.Context, tx *sql.Tx, params sqlc.UpdateTeamMemberParams) error {
	q := db.queries.WithTx(tx)

	// The address the member had before this edit: the account that
	// carries it moves to the new one.
	oldAddress := ""
	member, err := q.GetMemberByID(ctx, params.ID)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		// No member row: the update below writes nothing, as it did
		// before this method learned about accounts.
	} else {
		oldAddress = member.Email
	}

	if err := q.UpdateTeamMember(ctx, params); err != nil {
		if isUniqueConstraintError(err) {
			return ErrTeamMemberExists
		}
		return err
	}

	if oldAddress == "" || oldAddress == params.Email {
		return nil
	}
	if err := moveAccountToAddress(ctx, q, oldAddress, params.Email); err != nil {
		if isUniqueConstraintError(err) {
			// The address is free on the member table but another
			// person's LOGIN account holds it. The member move is
			// refused — the two rows move together or not at all —
			// and the caller is told which table is in the way.
			return ErrAccountExists
		}
		return err
	}
	return nil
}

func (db *DB) DeleteTeamMember(ctx context.Context, id string) error {
	if id == "" {
		return errors.New("id cannot be empty")
	}

	return db.queries.DeleteTeamMember(ctx, id)
}

// SetTeamMemberPermanentWFH makes the member permanently WFH: all five
// weekdays are recurring WFH days.
//
// The permanent-WFH flag is not stored -- it is what "all five
// weekdays are recurring WFH days" means, and the model reads it from
// the days. This is the one-call way to say it, and it writes the
// days the flag is read from, so the two cannot drift.
func (db *DB) SetTeamMemberPermanentWFH(ctx context.Context, id string) error {
	return db.SetTeamMemberRecurringWFHDays(ctx, id, RecurringWFHDays{
		Monday:    true,
		Tuesday:   true,
		Wednesday: true,
		Thursday:  true,
		Friday:    true,
	})
}

// SetTeamMemberExemptFromAssignment toggles whether the seat-cap
// picker considers this member as a candidate for involuntary
// Assigned WFH. Default is false (the picker considers the
// member). Used by the team-member-edit admin form (step 17 of
// plans/assigned-wfh-plan.md) and read by the picker in step 6.
//
// Separate from is_permanent_wfh: a permanent-WFH member is also
// excluded from the picker pool, but for a different reason (they
// don't normally come on-site at all). An exempt member still
// shows up on-site on most days but the admin wants to keep them
// out of the rotation — they can still volunteer via a swap.
func (db *DB) SetTeamMemberExemptFromAssignment(ctx context.Context, id string, exempt bool) error {
	if id == "" {
		return errors.New("id cannot be empty")
	}
	return db.queries.SetTeamMemberExemptFromAssignment(ctx, sqlc.SetTeamMemberExemptFromAssignmentParams{
		IsExemptFromAssignment: boolToInt(exempt),
		ID:                     id,
	})
}

func boolToInt(v bool) int64 {
	if v {
		return 1
	}
	return 0
}

func (db *DB) SetTeamMemberRecurringWFHDays(ctx context.Context, id string, days RecurringWFHDays) error {
	if id == "" {
		return errors.New("id cannot be empty")
	}

	toInt := func(v bool) int64 {
		if v {
			return 1
		}
		return 0
	}

	return db.queries.SetTeamMemberRecurringWFHDays(ctx, sqlc.SetTeamMemberRecurringWFHDaysParams{
		RecurringWfhMonday:    toInt(days.Monday),
		RecurringWfhTuesday:   toInt(days.Tuesday),
		RecurringWfhWednesday: toInt(days.Wednesday),
		RecurringWfhThursday:  toInt(days.Thursday),
		RecurringWfhFriday:    toInt(days.Friday),
		ID:                    id,
	})
}

func (db *DB) GetMemberByID(ctx context.Context, id string) (*TeamMember, error) {
	member, err := db.queries.GetMemberByID(ctx, id)
	if err != nil {
		return nil, err
	}

	tm := teamMemberFromSQLC(member)
	return &tm, nil
}

func (db *DB) CreateCalendarSubscription(ctx context.Context, memberID string) (string, error) {
	// Verify member exists
	_, err := db.queries.GetMemberByID(ctx, memberID)
	if err != nil {
		return "", ErrMemberNotFound
	}

	token := uuid.New().String()
	id := uuid.New().String()

	params := sqlc.CreateCalendarSubscriptionParams{
		ID:       id,
		MemberID: memberID,
		Token:    token,
	}

	_, err = db.queries.CreateCalendarSubscription(ctx, params)
	return token, err
}

// GetOrCreateCalendarSubscription returns the member's feed token,
// creating the subscription when the member has none.
//
// A subscription row is a live, publicly-readable URL whose token is
// the only auth, and the daily cleanup reaps the rows nobody polls
// after 90 days. Minting a new one per call left a member with a feed
// URL per call — and every earlier token stayed live.
//
// Every surface that hands out a feed URL goes through here: the web
// page, the API and the CLI.
func (db *DB) GetOrCreateCalendarSubscription(ctx context.Context, memberID string) (string, error) {
	subs, err := db.GetSubscriptionsByMemberID(ctx, memberID)
	if err != nil {
		return "", err
	}
	if len(subs) > 0 {
		return subs[0].Token, nil
	}
	return db.CreateCalendarSubscription(ctx, memberID)
}

func (db *DB) GetMemberByToken(ctx context.Context, token string) (*TeamMember, error) {
	member, err := db.queries.GetMemberByToken(ctx, token)
	if err != nil {
		return nil, err
	}

	tm := teamMemberFromSQLC(member)
	return &tm, nil
}

// TouchRotaSubscription records that the rota ICS calendar was fetched for the given token.
func (db *DB) TouchRotaSubscription(ctx context.Context, token string) error {
	return db.queries.TouchRotaSubscription(ctx, token)
}

// TouchMeetingsSubscription records that the meetings ICS calendar was fetched for the given token.
func (db *DB) TouchMeetingsSubscription(ctx context.Context, token string) error {
	return db.queries.TouchMeetingsSubscription(ctx, token)
}

// GetSubscriptionsByMemberID returns all calendar subscriptions for a given member.
func (db *DB) GetSubscriptionsByMemberID(ctx context.Context, memberID string) ([]CalendarSubscription, error) {
	rows, err := db.queries.GetSubscriptionsByMemberID(ctx, memberID)
	if err != nil {
		return nil, err
	}

	result := make([]CalendarSubscription, len(rows))
	for i := range rows {
		r := &rows[i]
		sub := CalendarSubscription{
			ID:       r.ID,
			MemberID: r.MemberID,
			Token:    r.Token,
		}
		if r.CreatedAt.Valid {
			sub.CreatedAt = r.CreatedAt.Time
		}
		if r.LastUsedAt.Valid {
			t := r.LastUsedAt.Time
			sub.LastUsedAt = &t
		}
		if r.LastUsedRotaAt.Valid {
			t := r.LastUsedRotaAt.Time
			sub.LastUsedRotaAt = &t
		}
		if r.LastUsedMeetingsAt.Valid {
			t := r.LastUsedMeetingsAt.Time
			sub.LastUsedMeetingsAt = &t
		}
		result[i] = sub
	}
	return result, nil
}

// GetAllSubscriptions returns all calendar subscriptions ordered by last_used_at ascending.
func (db *DB) GetAllSubscriptions(ctx context.Context) ([]CalendarSubscription, error) {
	rows, err := db.queries.GetAllSubscriptions(ctx)
	if err != nil {
		return nil, err
	}

	result := make([]CalendarSubscription, len(rows))
	for i := range rows {
		r := &rows[i]
		sub := CalendarSubscription{
			ID:       r.ID,
			MemberID: r.MemberID,
			Token:    r.Token,
		}
		if r.CreatedAt.Valid {
			sub.CreatedAt = r.CreatedAt.Time
		}
		if r.LastUsedAt.Valid {
			t := r.LastUsedAt.Time
			sub.LastUsedAt = &t
		}
		if r.LastUsedRotaAt.Valid {
			t := r.LastUsedRotaAt.Time
			sub.LastUsedRotaAt = &t
		}
		if r.LastUsedMeetingsAt.Valid {
			t := r.LastUsedMeetingsAt.Time
			sub.LastUsedMeetingsAt = &t
		}
		result[i] = sub
	}
	return result, nil
}

// DeleteStaleSubscriptions deletes subscriptions that have not been used since the given cutoff time.
// Subscriptions that have never been used are considered stale if created before the cutoff.
//
// The cutoff is compared with datetime() on both sides: the stored
// timestamps are SQLite's CURRENT_TIMESTAMP format
// ("YYYY-MM-DD HH:MM:SS") and the cutoff arrives as an RFC3339
// string ("YYYY-MM-DDTHH:MM:SSZ"). Compared as text, the space sorts
// before the "T", so a subscription created on the cutoff day read as
// older than the cutoff and was deleted a day early.
func (db *DB) DeleteStaleSubscriptions(ctx context.Context, cutoff time.Time) (int64, error) {
	cutoffNull := sql.NullTime{Time: cutoff, Valid: true}
	result, err := db.queries.DeleteStaleSubscriptions(ctx, sqlc.DeleteStaleSubscriptionsParams{
		Datetime:   cutoffNull,
		Datetime_2: cutoffNull,
	})
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// MemberSubscriptionActivity records whether a member's subscriptions have been
// actively used for the rota and/or meetings calendars recently.
type MemberSubscriptionActivity struct {
	RotaActive     bool
	MeetingsActive bool
}

// GetSubscriptionActivityByMember returns a map of member ID →
// subscription activity for the members whose subscriptions have been
// used since the given cutoff time.
//
// A member whose subscriptions are all stale is not in the map: the
// cutoff is the point of the map, and a member who has not polled a
// feed for weeks is not an active subscriber. The map used to hold
// every member with a subscription row, with both flags false.
func (db *DB) GetSubscriptionActivityByMember(ctx context.Context, since time.Time) (map[string]MemberSubscriptionActivity, error) {
	rows, err := db.queries.GetAllSubscriptions(ctx)
	if err != nil {
		return nil, err
	}

	result := make(map[string]MemberSubscriptionActivity)
	for i := range rows {
		r := &rows[i]
		act := result[r.MemberID]
		if r.LastUsedRotaAt.Valid && r.LastUsedRotaAt.Time.After(since) {
			act.RotaActive = true
		}
		if r.LastUsedMeetingsAt.Valid && r.LastUsedMeetingsAt.Time.After(since) {
			act.MeetingsActive = true
		}
		if !act.RotaActive && !act.MeetingsActive {
			continue
		}
		result[r.MemberID] = act
	}
	return result, nil
}

func (db *DB) GetUpcomingAssignments(ctx context.Context, memberID string, days int) ([]RotaAssignment, error) {
	params := sqlc.GetUpcomingAssignmentsParams{
		MemberID: memberID,
		Column2:  sql.NullString{String: strconv.Itoa(days), Valid: true},
	}

	assignments, err := db.queries.GetUpcomingAssignments(ctx, params)
	if err != nil {
		return nil, err
	}

	result := make([]RotaAssignment, len(assignments))
	for i, a := range assignments {
		result[i] = RotaAssignment{
			ID:                   a.ID,
			Date:                 a.Date.Format("2006-01-02"),
			MemberID:             a.MemberID,
			IsCover:              a.IsCover.Valid && a.IsCover.Int64 == 1,
			IsSwapped:            a.IsSwapped == 1,
			OriginalAssignmentID: getNullString(a.OriginalAssignmentID),
			CreatedAt:            time.Time{},
		}
	}
	return result, nil
}

// DeleteRotaAssignment deletes a rota assignment by ID.
func (db *DB) DeleteRotaAssignment(ctx context.Context, id string) error {
	return db.queries.DeleteRotaAssignment(ctx, id)
}

// Helper functions.
func getNullString(nullStr sql.NullString) *string {
	if nullStr.Valid {
		return &nullStr.String
	}
	return nil
}

// CreateAPIToken creates a new API token for a user with optional expiration.
func (db *DB) CreateAPIToken(ctx context.Context, userID, name, tokenHash string, expiresAt sql.NullTime) (string, error) {
	id := uuid.New().String()
	params := sqlc.CreateAPITokenParams{
		ID:        id,
		UserID:    userID,
		Name:      name,
		TokenHash: tokenHash,
		IsActive:  sql.NullInt64{Int64: 1, Valid: true},
		ExpiresAt: expiresAt,
	}

	_, err := db.queries.CreateAPIToken(ctx, params)
	return id, err
}

// GetAPITokenByHash gets an API token by its hash.
func (db *DB) GetAPITokenByHash(ctx context.Context, tokenHash string) (sqlc.ApiToken, error) {
	return db.queries.GetAPITokenByHash(ctx, tokenHash)
}

// UpdateAPITokenLastUsed updates the last used timestamp of an API token.
func (db *DB) UpdateAPITokenLastUsed(ctx context.Context, tokenID string) error {
	_, err := db.queries.UpdateAPITokenLastUsed(ctx, tokenID)
	return err
}

// CleanupExpiredTokens removes expired API tokens.
func (db *DB) CleanupExpiredTokens(ctx context.Context) error {
	_, err := db.queries.CleanupExpiredTokens(ctx)
	return err
}
