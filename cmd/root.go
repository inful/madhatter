package cmd

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/alecthomas/kong"
	"github.com/google/uuid"
	"github.com/inful/madhatter/internal/api"
	"github.com/inful/madhatter/internal/calendar"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/dates"
	"github.com/inful/madhatter/internal/errreport"
	"github.com/inful/madhatter/internal/holiday"
	"github.com/inful/madhatter/internal/notify"
	"github.com/inful/madhatter/internal/rota"
	"github.com/inful/madhatter/internal/version"
	"github.com/inful/madhatter/internal/wfh"
)

const (
	// File permissions for the files that carry private data: the
	// exported calendar and the database snapshots.
	filePermissionPrivate = 0o600

	// supportRotaDBPath is the default on-disk database file the
	// CLI opens. Production runs against this path. Tests inject
	// their own temp-dir paths into the run* helpers so this value
	// is exercised only by the production entry point.
	supportRotaDBPath = "support_rota.db"
)

// dbPath returns the database file to open: DATABASE_PATH when set,
// otherwise the historical relative default.
//
// A DATABASE_PATH that points at a file that does not exist is a hard
// error. The binary would otherwise create an empty database at that
// path, run every migration on it and serve an empty rota — which
// looks exactly like data loss while the real database sits
// untouched next to it.
//
// That is not hypothetical: the OKE deployment named a file that had
// never existed. The variable was ignored until v0.40.0 started
// honoring it, and the application then opened an empty database
// under that name. The team looked gone; the data was in
// support_rota.db all along, one filename away.
// dbPathForInspection resolves the database path for a command that
// only reads it.
//
// dbPath() refuses a DATABASE_PATH that names a file that is not
// there: the app must not create an empty database at a named path,
// because an empty rota looks exactly like data loss. A command that
// never writes can report on a database that is not there yet.
func dbPathForInspection() string {
	if p := strings.TrimSpace(os.Getenv("DATABASE_PATH")); p != "" {
		return p
	}
	return supportRotaDBPath
}

func dbPath() (string, error) {
	p := strings.TrimSpace(os.Getenv("DATABASE_PATH"))
	if p == "" {
		return supportRotaDBPath, nil
	}
	// The path comes from the environment, so the taint checker
	// flags the Stat; it is not attacker-controlled here.
	if _, err := os.Stat(p); err != nil { //nolint:gosec // G703: the path is the operator's own DATABASE_PATH, not user input
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf(
				"DATABASE_PATH %q does not exist — refusing to create an empty database; "+
					"point it at the live file, or unset it to use %s", p, supportRotaDBPath,
			)
		}
		return "", fmt.Errorf("DATABASE_PATH %q: %w", p, err)
	}
	return p, nil
}

// requireExistingDatabase refuses a command that is not the server
// when the database file is not there.
//
// The server creates the database on its first run; nothing else may.
// The CLI's default path is relative, so "the wrong folder" is the
// ordinary case: a backup taken in a folder that holds no database
// created an empty one there and wrote a 4096-byte snapshot of it —
// a backup that looked successful and held nothing — and restoring
// that file emptied the live rota.
func requireExistingDatabase(path string) error {
	// The path is the operator's own database path, not user input.
	if _, err := os.Stat(path); err != nil { //nolint:gosec // G703: the path is the operator's own database path, not user input
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf(
				"%q does not exist — refusing to work on a database that is not there; "+
					"point DATABASE_PATH at the live file, or start the server once to create it", path,
			)
		}
		return fmt.Errorf("%q: %w", path, err)
	}
	return nil
}

// resolveDBFile resolves the database file the command works on.
//
// The server creates the database on its first run; every other
// command must find it. A command that ran in the wrong folder used
// to create an empty database there and work on that — the backup of
// nothing that a restore then applied over the live rota.
func resolveDBFile(command string) (string, error) {
	dbFile, err := dbPath()
	if err != nil {
		return "", err
	}
	if isServeCommand(command) {
		return dbFile, nil
	}
	if err := requireExistingDatabase(dbFile); err != nil {
		return "", err
	}
	return dbFile, nil
}

var CLI struct {
	Version struct{} `cmd:"" help:"Print the build identity of this binary"`

	Serve struct {
		Port           string `default:"8080" arg:""`
		Development    bool   `default:"false" help:"Enable development mode using fake OAuth to bypass full OAuth setup for local development"`
		ReassignCovers bool   `default:"true" help:"On startup, re-run the cover-assignment algorithm against every leave (idempotent on stable data — safe to leave enabled)"`
	} `cmd:"" help:"Start web server"`

	Team struct {
		Add struct {
			Name  string `help:"Team member name" arg:""`
			Email string `help:"Team member email" arg:""`
		} `cmd:"" help:"Add team member"`

		List struct{} `cmd:"" help:"List team members"`
	} `cmd:"" help:"Team management"`

	Leave struct {
		List struct{} `cmd:"" help:"List leave records"`
	} `cmd:"" help:"Leave management"`

	Schedule struct {
		Generate struct {
			Start string `help:"Start date (YYYY-MM-DD)" arg:""`
			End   string `help:"End date (YYYY-MM-DD)" arg:""`
		} `cmd:"" help:"Generate schedule"`

		View struct {
			Date string `help:"Date to view (YYYY-MM-DD)" arg:""`
		} `cmd:"" help:"View schedule for date"`
	} `cmd:"" help:"Schedule management"`

	Calendar struct {
		Subscribe struct {
			Email string `help:"Member email" arg:""`
		} `cmd:"" help:"Create calendar subscription. The printed URL uses the app's public origin (NOTIFY_PUBLIC_BASE_URL, falling back to NOTIFY_BASE_URL), so it points at the server rather than at this machine."`

		Export struct {
			Email  string `help:"Member email" arg:""`
			Output string `help:"Output file path" arg:""`
		} `cmd:"" help:"Export ICS file"`
	} `cmd:"" help:"Calendar management"`

	ReassignCovers struct{} `cmd:"" help:"Re-run the cover-assignment algorithm against all leaves (idempotent on stable data — safe to run at any time)"`

	Swap struct {
		Reconcile struct {
			ID    string `help:"Reconcile a single swap by ID. Mutually exclusive with --all."`
			All   bool   `help:"Reconcile every accepted swap in the database. Default: dry-run only."`
			Apply bool   `help:"Commit the reconciliation. Without this flag the command runs in dry-run mode and prints what WOULD change."`
		} `cmd:"" help:"Repair drift between accepted hat_swaps and rota_assignments (historical-only — future swaps use the new v0.32.5 captured-pair semantics)"`
	} `cmd:"" help:"HAT swap inspection and repair"`

	WFH struct {
		Purge struct {
			Apply  bool   `help:"Actually delete. Without this, prints a dry-run summary."`
			Before string `help:"Override the cutoff date (YYYY-MM-DD). Default: start of the previous quota period."`
		} `cmd:"" help:"Purge WFH requests older than the previous quota period"`
		Report struct {
			MemberID string `name:"member-id" help:"Member ID (UUID) or email" arg:""`
		} `cmd:"" help:"Report WFH for today (settled inline against the on-site floor). It writes to the rota, so it refuses to run while the server holds the database: run it with the server stopped, and with the same NOTIFY_* environment, so the notification reaches the member when the server starts."`
	} `cmd:"" help:"WFH management"`

	Migrate struct {
		Status struct{} `cmd:"" help:"Show the migration status of the database without applying pending migrations"`
	} `cmd:"" help:"Database migration management"`

	Backup struct {
		Output string `help:"Output file path for the SQLite snapshot" arg:""`
		Force  bool   `help:"Overwrite the output file if it already exists"`
	} `cmd:"" help:"Take a consistent SQLite snapshot of the support-rota database to <path>"`

	Restore struct {
		Input string `help:"Backup file path to restore from" arg:""`
		Apply bool   `help:"Apply the restore to the live database. Without this flag the command validates the file and reports the outcome without mutating."`
	} `cmd:"" help:"Restore the support-rota database from a backup <path> (validates by default; --apply to commit)"`
}

// dispatchEarlyCommand runs the commands that must not open the
// database, and reports whether it ran one.
//
// migrate-status is the only command that must NOT auto-apply
// pending migrations before inspecting the database — a dirty schema
// would refuse to open via database.New, taking the inspection
// command down with the very thing it's diagnosing.
//
// The version command reads no state. It is dispatched before the
// database is opened so it cannot create an empty support_rota.db in
// the working directory just to answer "which build is this?" — the
// CI runs it as the proof that the artifact it built actually starts.
func dispatchEarlyCommand(command string) bool {
	switch command {
	case "migrate status":
		migrateStatusCommand(context.Background())
		return true
	case "version":
		versionCommand()
		return true
	}
	return false
}

func Execute() {
	ctx := kong.Parse(&CLI)
	command := ctx.Command()
	ctxBg := context.Background()

	// The commands that must not open the database are dispatched
	// before it is opened.
	if dispatchEarlyCommand(command) {
		return
	}

	// Resolve the database path before anything opens it, so a
	// DATABASE_PATH that names a file which does not exist stops the
	// process here instead of quietly creating an empty database.
	dbFile, err := resolveDBFile(command)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	// The server holds the database lock for its lifetime: a restore
	// rewrites every table, and it must not do that under a running
	// server. The lock is taken before the migrations, so two servers
	// cannot migrate at the same time and leave the schema dirty.
	if isServeCommand(command) {
		if serveErr := runServer(ctxBg, dbFile); serveErr != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", serveErr)
			os.Exit(1)
		}
		return
	}

	// The write-capable commands must not run under a live server.
	//
	// Each of them builds its own rota engine — its own rotation
	// cursor and its own lock — so the lock that serializes the
	// cover passes inside one process cannot reach across two. A
	// nightly `reassign-covers` cron that overlapped an admin
	// approval would have two passes over the same leave set, and
	// the reconciler in each deletes the cover rows it judges stale
	// before re-creating them: the day can transiently have no
	// cover at all, and the cover the server emailed can be
	// re-pointed at somebody else.
	//
	// The restore already refuses under a running server (see
	// cmd/restore.go); these commands are the same shape of write.
	if refuseErr := refuseUnderRunningServer(dbFile, command); refuseErr != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", refuseErr)
		os.Exit(1)
	}

	// Open the database. Only the server migrates it — every other
	// command opens the database as it is.
	db, err := openCommandDatabase(dbFile, command)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	// The schema can be behind: only the server applies the pending
	// migrations. Say so, so the "no such table" that a write command
	// hits afterwards is explainable.
	if pending, pendingErr := db.PendingMigrationCount(ctxBg); pendingErr == nil && pending > 0 {
		fmt.Fprintf(os.Stderr,
			"Note: the database schema is %d migration(s) behind — the server applies them when it starts.\n", pending)
	}

	// Map command to handler
	handlers := map[string]func(context.Context, *database.DB){
		"team add <name> <email>":          teamAddCommand,
		"team list":                        teamListCommand,
		"leave list":                       leaveListCommand,
		"schedule generate <start> <end>":  scheduleGenerateCommand,
		"schedule view <date>":             scheduleViewCommand,
		"calendar subscribe <email>":       calendarSubscribeCommand,
		"calendar export <email> <output>": calendarExportCommand,
		"reassign-covers":                  reassignCoversCommand,
		"swap reconcile":                   swapReconcileCommand,
		"wfh purge":                        wfhPurgeCommand,
		"wfh report <member-id>":           wfhReportTodayCommand,
		"backup <output>":                  backupCommand,
		"restore <input>":                  restoreCommand,
	}

	if handler, exists := handlers[command]; exists {
		handler(ctxBg, db)
	} else {
		fmt.Fprintf(os.Stderr, "Unknown command: %s\n", command)
		os.Exit(1)
	}
}

// runServer takes the database lock, opens the database (migrating
// it) and runs the server until it stops.
//
// The lock is taken before the migrations, so a second server cannot
// migrate the same database at the same time and leave the schema
// dirty for both of them.
func runServer(ctx context.Context, dbFile string) error {
	lock, err := database.AcquireServerLock(dbFile)
	if err != nil {
		return err
	}
	serverLock = lock
	defer func() {
		_ = serverLock.Release()
		serverLock = nil
	}()

	//nolint:contextcheck // ctx is reserved for the long-running server lifecycle; the database constructor uses its own short-lived contexts
	db, err := openCommandDatabase(dbFile, "serve")
	if err != nil {
		return err
	}
	defer func() {
		_ = db.Close()
	}()

	serveCommand(ctx, db)
	return nil
}

// writeCapableCommands are the commands that write to the rota: the
// cover assignment, the rota itself and the WFH requests. They must
// not run while a server holds the same database.
//
// The read-only commands (team list, leave list, schedule view,
// calendar export, migrate status) are unaffected: they only read.
var writeCapableCommands = map[string]bool{
	"reassign-covers":                 true,
	"schedule generate <start> <end>": true,
	"wfh purge":                       true,
	"wfh report <member-id>":          true,
	"swap reconcile":                  true,
}

// refuseUnderRunningServer returns an error when a write-capable
// command is about to run against a database a server holds.
//
// The server's lock file is the claim on the database, and the
// restore already refuses under a running server for the same
// reason: the restore rewrites every table, and these commands
// write the tables the server's own background jobs are writing.
func refuseUnderRunningServer(dbFile, command string) error {
	if !writeCapableCommands[command] {
		return nil
	}
	if err := database.CheckServerLock(dbFile); err != nil {
		return fmt.Errorf("%s refused: %w", command, err)
	}
	return nil
}

// openCommandDatabase opens the database for a CLI command.
//
// Only the server migrates. A command that advanced the schema would
// break a running server: the old binary's queries then fail ("no
// such column: ...") and every leave page 500s until the server is
// restarted. It also races the server's own migration — the server
// and a cron backup starting in the same second both call migrate
// Up, and the loser sees a dirty schema and exits 1.
//
// The other commands open the database as it is: a pending migration
// is the server's business, and a dirty schema must not stop a
// read-only command from running.
func openCommandDatabase(dbFile, command string) (*database.DB, error) {
	if isServeCommand(command) {
		return database.New(dbFile)
	}
	return database.Open(dbFile)
}

// serverLock is the lock the running server holds on its database
// file. It is released when the server stops, so a restore can run
// against a free database.
var serverLock *database.ServerLock

// isServeCommand reports whether the parsed command starts the
// server. Kong spells it "serve" or "serve <port>" depending on
// whether the port argument was given.
func isServeCommand(command string) bool {
	return command == "serve" || command == "serve <port>"
}

func serveCommand(ctx context.Context, db *database.DB) {
	// Error reporting first: a tracker that is unreachable must not
	// stop the rota from serving. A failure here is logged and the
	// server starts without reporting.
	if err := errreport.Init(); err != nil {
		log.Printf("Error reporting disabled: %v\n", err)
	}

	// Run the cover reassignment before bringing the server up. The
	// operation is idempotent on a steady-state rota, so this is a
	// no-op when nothing has changed; when the algorithm HAS changed
	// (e.g. a bug-fix deploy), the existing on-disk covers converge
	// to the new algorithm's output before the first request is
	// served. Disable with --reassign-covers=false for debugging.
	//
	// The reassignment runs after the server is constructed so it
	// can use the server's holiday service: the holiday set decides
	// the working-day counts that drive the rotation, and an empty
	// set (the fetch had not finished yet) would rewrite covers the
	// server would not have.
	//nolint:contextcheck // ctx is reserved for the long-running server lifecycle; the constructor uses its own short-lived contexts
	server, err := api.NewServer(db, CLI.Serve.Development)
	if err != nil {
		log.Fatalf("Failed to create server: %v\n", err)
	}

	if CLI.Serve.ReassignCovers {
		runCoverReassignment(ctx, server)
	}

	log.Printf("Starting server on port %s\n", CLI.Serve.Port)
	if CLI.Serve.Development {
		log.Println("! DEVELOPMENT MODE ENABLED - Using fake OAuth authentication")
	}
	if err := server.Start(ctx, CLI.Serve.Port); err != nil {
		log.Printf("Server error: %v\n", err)
		// The lock is released here: the deferred release in Execute
		// does not run when the process exits.
		if serverLock != nil {
			_ = serverLock.Release()
		}
		os.Exit(1)
	}
}

// versionCommand prints the build identity of the binary.
//
// The values come from internal/version, which the release pipeline
// fills through ldflags. Before this command existed the identity
// was unreachable from a shell: the CI's "does the artifact run"
// check was `./madhatter version || ./madhatter --help`, and the
// first half always failed (there was no `version` command), so the
// check was really "does --help exit 0" — green for any binary at
// all, including one that cannot start.
func versionCommand() {
	_, _ = fmt.Fprintf(os.Stdout, "madhatter %s\n", version.Current())
	if version.BuildTime != "" {
		_, _ = fmt.Fprintf(os.Stdout, "built: %s\n", version.BuildTime)
	}
}

func teamAddCommand(ctx context.Context, db *database.DB) {
	// The CLI's `team add` subcommand predates #60 and has no
	// birthdate flag. Members added via CLI start with no
	// birthdate — admins can set it later from the team page.
	id, err := db.AddTeamMember(ctx, CLI.Team.Add.Name, CLI.Team.Add.Email, nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	log.Printf("Added team member: %s (%s) - ID: %s\n", CLI.Team.Add.Name, CLI.Team.Add.Email, id)
}

func teamListCommand(ctx context.Context, db *database.DB) {
	members, err := db.GetActiveTeamMembers(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	log.Println("Active Team Members:")
	for i, m := range members {
		log.Printf("%d. %s - %s (ID: %s)\n", i+1, m.Name, m.Email, m.ID)
	}
}

func leaveListCommand(ctx context.Context, db *database.DB) {
	leaves, err := db.GetLeaveRecords(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	log.Println("Leave Records:")
	if len(leaves) == 0 {
		log.Println("No leave records found")
	} else {
		for i := range leaves {
			l := &leaves[i]
			log.Printf("%d. %s - %s to %s [%s]\n", i+1, l.MemberID, l.StartDate, l.EndDate, l.Status)
		}
	}
}

// dateLayout is the date format every CLI date argument uses.
const dateLayout = "2006-01-02"

// parseScheduleRange parses and validates the date range the schedule
// generator was asked for.
//
// The parse error used to be thrown away ("startDate, _ :=
// time.Parse(...)"), so a bad date became the zero time and the
// command reported success over a range nobody asked for.
func parseScheduleRange(start, end string) (time.Time, time.Time, error) {
	startDate, err := time.Parse(dateLayout, start)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("invalid start date %q (expected YYYY-MM-DD)", start)
	}

	endDate, err := time.Parse(dateLayout, end)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("invalid end date %q (expected YYYY-MM-DD)", end)
	}

	if endDate.Before(startDate) {
		return time.Time{}, time.Time{}, errors.New("the end date must not be before the start date")
	}
	if endDate.Sub(startDate) > rota.MaxScheduleRangeDays*24*time.Hour {
		return time.Time{}, time.Time{}, fmt.Errorf("the range is too long — at most %d days", rota.MaxScheduleRangeDays)
	}

	return startDate, endDate, nil
}

func scheduleGenerateCommand(ctx context.Context, db *database.DB) {
	startDate, endDate, err := parseScheduleRange(CLI.Schedule.Generate.Start, CLI.Schedule.Generate.End)
	if err != nil {
		fmt.Fprintf(os.Stderr, "schedule generate: %v\n", err)
		os.Exit(1)
	}

	// The holiday set decides which days are working days. Without
	// it the engine hands out HAT duty on Christmas Eve and New
	// Year's Day — and those rows then stick, because the fill
	// path keeps the dates that already have an assignment. The
	// service fetches synchronously, so the set is loaded before
	// the schedule is written.
	//nolint:contextcheck // holiday service goroutines are fire-and-forget; the call chain through InitializeHolidayService does not accept a context.
	holidayService, err := holiday.InitializeHolidayService(db)
	if err != nil {
		log.Printf("Holiday service init failed (continuing without holidays): %v\n", err)
		holidayService = nil
	}

	// The same path the web and the API use: fill the gaps, and
	// leave the days that already have assignments alone. The bare
	// engine walked EVERY day of the range, and on a day that
	// already had a cover it computed the cover and recorded the
	// rotation slot before the insert was skipped on the unique
	// constraint — so the cover rotation advanced for days the
	// command did not write, and the CLI filled the same gap with a
	// different person than the server did.
	maintenance := buildMaintenance(db, holidayCheckerFor(holidayService))

	_, err = maintenance.GenerateMissingDays(ctx, startDate, endDate)
	stopHolidayService(holidayService)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	log.Printf("Schedule generated from %s to %s\n", CLI.Schedule.Generate.Start, CLI.Schedule.Generate.End)
}

func scheduleViewCommand(ctx context.Context, db *database.DB) {
	// Get schedule for specific date
	dateStr := CLI.Schedule.View.Date
	assignments, err := db.GetAssignmentsByDate(ctx, dateStr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	log.Printf("Schedule for %s:\n", dateStr)
	if len(assignments) == 0 {
		log.Println("No assignments found")
	} else {
		for i, a := range assignments {
			status := "Normal"
			if a.IsCover {
				status = "COVER"
			}
			log.Printf("%d. %s - %s (%s)\n", i+1, a.MemberName, a.MemberEmail, status)
		}
	}
}

func calendarSubscribeCommand(ctx context.Context, db *database.DB) {
	// Get member by email
	member, err := db.GetMemberByEmail(ctx, CLI.Calendar.Subscribe.Email)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	// The member's own feed is reused: a subscription row is a live,
	// publicly-readable URL whose token is the only auth, so minting a
	// new one per run left a member with a feed URL per run — and every
	// earlier token stayed live until the cleanup reaped it.
	token, err := db.GetOrCreateCalendarSubscription(ctx, member.ID)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	// The URL has to point at the server the subscriber's calendar
	// client can reach, not at this machine's localhost. The app's
	// public origin is NOTIFY_PUBLIC_BASE_URL (it falls back to
	// NOTIFY_BASE_URL).
	base := strings.TrimSuffix(notify.LoadConfigFromEnv().PublicBaseURL, "/")

	log.Printf("Calendar subscription created for %s\n", CLI.Calendar.Subscribe.Email)
	log.Printf("Calendar URL: %s/calendar/%s/ics\n", base, token)
	log.Printf("Subscribe in your calendar app using this URL\n")
}

func calendarExportCommand(ctx context.Context, db *database.DB) {
	// Get member by email
	member, err := db.GetMemberByEmail(ctx, CLI.Calendar.Export.Email)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	// The ICS is generated from the member's assignments, so it needs
	// no subscription token. The export used to create one and throw
	// the token away, leaving an unused live credential in
	// calendar_subscriptions on every run.

	// Generate ICS content
	const defaultLookaheadDays = 90
	assignments, err := db.GetUpcomingAssignments(ctx, member.ID, defaultLookaheadDays)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error getting assignments: %v\n", err)
		os.Exit(1)
	}

	// Generate ICS content using new calendar library
	icsContent, err := calendar.GenerateICalFromAssignments(assignments, member.Name)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error generating calendar: %v\n", err)
		os.Exit(1)
	}

	// Write to file
	filePath := CLI.Calendar.Export.Output
	if len(filePath) < 4 || filePath[len(filePath)-4:] != ".ics" {
		filePath += ".ics"
	}

	err = os.WriteFile(filePath, []byte(icsContent), filePermissionPrivate)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error writing ICS file: %v\n", err)
		os.Exit(1)
	}

	log.Printf("ICS file exported for %s to %s\n", member.Name, filePath)
	log.Printf("Total assignments: %d\n", len(assignments))
}

// reassignCoversCommand re-runs the cover-assignment algorithm against
// every leave in the database. The operation is idempotent on a
// steady-state rota, so it's safe to invoke at any time — including
// to recover from manual cover edits or to confirm a deploy.
//
// A leave that could not be processed is a failure of the command, not
// a footnote: the covers for that leave are missing, and a cron job
// that reports success while covers are missing is worse than one
// that reports the failure.
func reassignCoversCommand(ctx context.Context, db *database.DB) {
	//nolint:contextcheck // holiday service goroutines are fire-and-forget; the call chain through InitializeHolidayService does not accept a context.
	holidayService, err := holiday.InitializeHolidayService(db)
	if err != nil {
		log.Printf("Reassignment: holiday service init failed (continuing without): %v\n", err)
		holidayService = nil
	}

	maintenance := buildMaintenance(db, holidayCheckerFor(holidayService))

	result, err := maintenance.ReassignCovers(ctx)
	if err != nil {
		stopHolidayService(holidayService)
		fmt.Fprintf(os.Stderr, "Reassignment failed: %v\n", err)
		os.Exit(1)
	}
	stopHolidayService(holidayService)
	log.Printf("Reassignment: %d leaves processed, %d covers changed\n",
		result.LeavesProcessed, result.CoversChanged)
	if len(result.Failures) > 0 {
		fmt.Fprintf(os.Stderr, "Reassignment: %d leave(s) failed to process and were skipped: %v\n",
			len(result.Failures), result.Failures)
		os.Exit(1)
	}
}

// runCoverReassignment is the startup-hook entry point used by
// `serve`. It runs the reassignment unconditionally on every startup:
// because the algorithm is idempotent, a steady-state rota is a
// cheap no-op, and a freshly-deployed binary with a new algorithm
// will self-heal into the new output before the server accepts its
// first request. An error is logged and startup continues.
//
// The pass runs on the server's own maintenance service: it owns the
// holiday checker — the hook must resolve the same working days the
// server does, or it would rewrite covers the server would not have
// — and the notifier, so a colleague the pass puts on duty is told. A
// service built outside the server has no notifier, and the pass
// would put people on duty in silence.
func runCoverReassignment(ctx context.Context, server *api.Server) {
	result, err := server.ReassignCovers(ctx)
	if err != nil {
		log.Printf("Cover reassignment error (continuing with on-disk data): %v\n", err)
		return
	}
	if len(result.Failures) > 0 {
		log.Printf("Cover reassignment: %d leave(s) failed to process and were skipped: %v\n",
			len(result.Failures), result.Failures)
	}
	if result.CoversChanged == 0 {
		log.Printf("Cover reassignment: %d leaves processed, no changes\n", result.LeavesProcessed)
		return
	}
	log.Printf("Cover reassignment: %d leaves processed, %d covers changed\n",
		result.LeavesProcessed, result.CoversChanged)
}

// holidayCheckerFor returns the checker of a holiday service, or nil
// when there is no service (no HOLIDAY_URLS configured, or the
// service failed to initialize). A nil checker means "no holidays",
// which is the behavior of a database without a holiday service.
func holidayCheckerFor(service *holiday.Service) func(time.Time) bool {
	if service == nil {
		return nil
	}
	return service.ShouldSkipDate
}

// stopHolidayService releases the holiday service background
// goroutine. A "scheduler is not running" error means the service
// was never started (no HOLIDAY_URLS configured) — a normal no-op,
// not a failure worth logging.
func stopHolidayService(service *holiday.Service) {
	if service == nil {
		return
	}
	if stopErr := service.Stop(); stopErr != nil && !isNoOpHolidayStopErr(stopErr) {
		log.Printf("Holiday service stop failed: %v\n", stopErr)
	}
}

// buildMaintenance constructs a *rota.ScheduleMaintenance configured to
// match what api.NewServer wires up for the live server: holiday checker
// attached on the engine. The CLI's runners must use the same
// configuration as production or they would diverge on any leave that
// spans a holiday — a leave that the live server would skip would get a
// cover from the cmd-side runner.
//
// Note: the returned maintenance is intentionally NOT wired with a
// notifier. The reassignment follows the same HandleLeaveChange
// convention as the server's newScheduleMaintenance — bulk cover
// processing is silent. Only the single-leave AssignCoversForLeave
// path (taken by the API endpoint on a fresh leave report) fires
// CoverAssigned events. The cmd runner is for catch-up / self-heal
// runs that shouldn't spam the cover assignee with notifications
// every time a deploy reconverges the rota.
func buildMaintenance(db *database.DB, holidayChecker func(time.Time) bool) *rota.ScheduleMaintenance {
	maintenance := rota.NewScheduleMaintenance(db)
	if holidayChecker != nil {
		maintenance.SetHolidayChecker(holidayChecker)
	}
	return maintenance
}

// isNoOpHolidayStopErr reports whether a holiday.Service.Stop error
// is just the well-known "scheduler was never started" response —
// which happens on every boot when HOLIDAY_URLS was empty. The
// service returns this even though stopping was a no-op.
func isNoOpHolidayStopErr(err error) bool {
	return err != nil && err.Error() == "scheduler is not running"
}

// wfhPurgeCommand purges wfh_requests rows older than the start of the
// swapReconcileCommand repairs the historical drift between
// hat_swaps (captured swap records) and rota_assignments (the
// member_id rows the dashboard and calendar render). Before
// v0.32.5 the swap execution path read live assignment owners
// instead of the captured pair, and before v0.32.3 the cover
// scheduler stomped is_swapped=1 rows on every re-run. Production
// swaps executed under either bug retained their hat_swaps row
// (status='accepted') but had member_ids that didn't match the
// user-facing intent. This command rewrites the assignments to
// match the captured pair — historical repair, not a behavioral
// change for future swaps.
//
// Usage:
//
//	support-rota swap reconcile --id=<swap-id>          # dry-run single
//	support-rota swap reconcile --id=<swap-id> --apply  # commit single
//	support-rota swap reconcile --all                  # dry-run every accepted swap
//	support-rota swap reconcile --all --apply          # commit every accepted swap
//
// Without --id or --all the command prints usage and exits 2
// (the Kong-default for missing required arg). The dry-run path
// is the default; pass --apply to commit.
func swapReconcileCommand(ctx context.Context, db *database.DB) {
	results, err := runSwapReconcile(ctx, db, CLI.Swap.Reconcile.ID, CLI.Swap.Reconcile.All, CLI.Swap.Reconcile.Apply)
	if err != nil {
		fmt.Fprintf(os.Stderr, "swap reconcile: %v\n", err)
		os.Exit(1)
	}
	printSwapReconcileReport(results, CLI.Swap.Reconcile.Apply)
	if swapReconcileHasFatalError(results) {
		fmt.Fprintln(os.Stderr, "swap reconcile: one or more swaps could not be reconciled — see the errors above")
		os.Exit(1)
	}
}

// swapReconcileHasFatalError reports whether any swap in the report
// carries a fatal error.
//
// The bulk walk does not abort on one bad swap: the operator wants to
// see every swap's drift in one pass. The error travels as a drift
// entry with the field name "error", so the report can show it — and
// the command must still exit non-zero, because a swap that was not
// repaired is a failure of the run.
func swapReconcileHasFatalError(results []database.HatSwapReconcileResult) bool {
	for _, r := range results {
		if len(r.RequesterDrift) > 0 && r.RequesterDrift[0].Field == "error" {
			return true
		}
	}
	return false
}

// runSwapReconcile is the testable inner half of swapReconcileCommand:
// it parses the (id, all, apply) flag triple and returns the
// per-swap results. Returning the results slice (rather than
// printing) lets the cmd-level test assert on drift shape and
// apply-mutation effects without having to capture log output.
//
// Returns an error for the two CLI usage failures (id+all set,
// neither id nor all set) — the CLI layer maps those to exit 2
// and a stderr message.
func runSwapReconcile(ctx context.Context, db *database.DB, id string, all, apply bool) ([]database.HatSwapReconcileResult, error) {
	switch {
	case id != "" && all:
		return nil, errSwapReconcileMutuallyExclusive
	case id == "" && !all:
		return nil, errSwapReconcileMissingTarget
	}

	if all {
		return db.ReconcileAllAcceptedSwaps(ctx, apply)
	}
	res, err := db.ReconcileAcceptedSwap(ctx, id, apply)
	if err != nil {
		return nil, err
	}
	return []database.HatSwapReconcileResult{res}, nil
}

// errSwapReconcileMutuallyExclusive and errSwapReconcileMissingTarget
// are the CLI-usage errors. They map to exit 2 with a stderr
// message; tests assert on the error identity rather than the
// exit code so they don't need to intercept os.Exit.
var (
	errSwapReconcileMutuallyExclusive = errors.New("--id and --all are mutually exclusive")
	errSwapReconcileMissingTarget     = errors.New("pass --id=<swap-id> to reconcile a single swap, or --all to walk every accepted swap")
)

// printSwapReconcileReport writes a per-swap drift summary. The
// shape is the same for dry-run and apply — in dry-run mode the
// list describes what WOULD change; in apply mode it describes
// what just changed. One line per swap keeps the output scannable
// for operators triaging a long list. Per-side empty drift is
// printed as "<none>" so the absence-of-drift case is visible.
func printSwapReconcileReport(results []database.HatSwapReconcileResult, apply bool) {
	if len(results) == 0 {
		log.Println("swap reconcile: no accepted swaps found in the database.")
		return
	}
	mode := "dry-run"
	if apply {
		mode = "apply"
	}
	log.Printf("swap reconcile (%s): %d accepted swap(s) scanned\n", mode, len(results))

	for _, r := range results {
		// Surface per-swap fatal errors as a single-line summary
		// so the operator can see which swaps need manual
		// attention without reading multi-line stack traces.
		if len(r.RequesterDrift) > 0 && r.RequesterDrift[0].Field == "error" {
			log.Printf("  swap %s: ERROR — %s\n", r.SwapID, r.RequesterDrift[0].NewValue)
			continue
		}
		if r.AssignmentMissing {
			log.Printf("  swap %s: skipped — one or both assignments no longer exist (see logs)\n", r.SwapID)
			continue
		}
		log.Printf("  swap %s:\n", r.SwapID)
		log.Printf("    requester side: %s\n", formatDriftList(r.RequesterDrift))
		log.Printf("    target side:    %s\n", formatDriftList(r.TargetDrift))
	}
}

// formatDriftList renders the per-side drift as "field: old →
// new, field: old → new" or "<none>" when empty. Empty drift
// means the row already matches the captured pair (idempotent
// re-run case).
func formatDriftList(drifts []database.FieldChange) string {
	if len(drifts) == 0 {
		return "<none>"
	}
	parts := make([]string, 0, len(drifts))
	for _, d := range drifts {
		parts = append(parts, fmt.Sprintf("%s: %s → %s", d.Field, d.OldValue, d.NewValue))
	}
	return strings.Join(parts, ", ")
}

// previous quota period. Dry-run by default; pass --apply to commit.
// --before YYYY-MM-DD overrides the period-derived cutoff for one-off
// catch-up cleans.
func wfhPurgeCommand(ctx context.Context, db *database.DB) {
	svc := wfh.NewService(db, wfh.LoadConfigFromEnv())
	if !svc.IsPurgeEnabled() {
		fmt.Fprintln(os.Stderr, "WFH past-period purge is disabled (WFH_ENABLED=false). Nothing to do.")
		os.Exit(1)
	}

	override := CLI.WFH.Purge.Before
	cutoff, affected, err := wfhPurgeWithOverride(ctx, db, svc, override, CLI.WFH.Purge.Apply)
	if err != nil {
		fmt.Fprintf(os.Stderr, "WFH purge failed: %v\n", err)
		os.Exit(1)
	}

	if CLI.WFH.Purge.Apply {
		log.Printf("WFH past-period purge: deleted %d rows with date < %s\n", affected, cutoff)
		return
	}
	log.Printf("WFH past-period purge (dry-run): %d rows would be deleted with date < %s\n", affected, cutoff)
	log.Printf("Re-run with --apply to commit.\n")
}

// wfhPurgeWithOverride runs the purge, with the --before override
// validated first.
//
// The override must be a date in the past. The DELETE removes every
// WFH row dated before the cutoff, so a cutoff in the future — a
// typo, or a year written where a day was meant — would delete every
// row in the table: today's approved WFH days, the next settlement
// window's pending requests, the admin-marked corrections, and the
// recurring rows the materializer will not re-create (it only
// materializes future dates, and the deleted rows block re-creation
// through the unique constraint on member and date).
//
// The command is not reversible, so the guard is the only thing
// standing between a mistyped date and an empty table.
func wfhPurgeWithOverride(ctx context.Context, db *database.DB, svc *wfh.Service, override string, apply bool) (string, int64, error) {
	if override != "" {
		// Validate the override before counting so an obviously bad
		// --before surfaces as an input error, not a silent zero.
		cutoff, err := time.Parse("2006-01-02", override)
		if err != nil {
			return "", 0, fmt.Errorf("invalid --before date (expected YYYY-MM-DD): %s", override)
		}
		today := time.Now().UTC().Truncate(dates.HoursPerDay * time.Hour)
		if !cutoff.Before(today) {
			return "", 0, fmt.Errorf(
				"refusing to purge from %s: the cutoff must be before today (%s)",
				override, today.Format("2006-01-02"),
			)
		}
	}
	return runWFHPurge(ctx, db, svc, override, apply)
}

// runWFHPurge routes the (override, apply) matrix to the right DB or
// service method and normalises the (int64, error) and (string, int64,
// error) return shapes. Pulled out of wfhPurgeCommand to keep the
// apply/dry-run branches at a single nesting level.
func runWFHPurge(ctx context.Context, db *database.DB, svc *wfh.Service, override string, apply bool) (string, int64, error) {
	if apply {
		if override != "" {
			n, err := db.PurgeWFHRequestsBefore(ctx, override)
			return override, n, err
		}
		return svc.PurgePastPeriods(ctx)
	}
	if override != "" {
		n, err := db.CountWFHRequestsBefore(ctx, override)
		return override, n, err
	}
	return svc.PurgePastPeriodsDryRun(ctx)
}

// wfhReportTodayCommand is the CLI mirror of the dashboard "WFH
// today" button. Resolves the member by ID or email, calls
// Service.ReportToday (which creates + settles inline), and prints
// the outcome. Mirrors the web/API behavior so a script running
// while the operator is away from the browser produces the same
// approved-or-denied answer.
func wfhReportTodayCommand(ctx context.Context, db *database.DB) {
	svc := wfh.NewService(db, wfh.LoadConfigFromEnv())
	if !svc.IsEnabled() {
		fmt.Fprintln(os.Stderr, "WFH feature is disabled (WFH_ENABLED=false). Nothing to do.")
		os.Exit(1)
	}

	memberID := resolveWFHReportMemberID(ctx, db, CLI.WFH.Report.MemberID)

	// The member should be told. The notification goes to the outbox
	// and the running server's worker delivers it — so a script that
	// reports a WFH for someone away reaches them like any other
	// notification.
	//
	// A notifier that cannot be built is FATAL here: the command
	// would otherwise report "approved" and exit 0 while the
	// notification went nowhere. The row is written for the channels
	// in THIS process's environment, and the server delivers only the
	// channels in ITS environment — so the two must agree, which is
	// why the command needs the server's NOTIFY_* environment.
	cfg := notify.LoadConfigFromEnv()
	notifier, nErr := notify.BuildChannelNotifier(db, cfg)
	if nErr != nil {
		fmt.Fprintf(os.Stderr, "WFH notification not wired: %v\n", nErr)
		os.Exit(1)
	}
	svc.SetNotifier(notifier)
	log.Printf("WFH report: the notification goes to the outbox for channel(s): %s\n",
		strings.Join(cfg.EnabledChannels, ", "))

	req, err := svc.ReportToday(ctx, memberID)
	if err != nil {
		fmt.Fprintf(os.Stderr, "WFH report-today failed: %v\n", err)
		os.Exit(1)
	}

	log.Printf("WFH for %s on %s: %s\n", req.MemberID, req.Date, req.Status)
}

// resolveWFHReportMemberID accepts a CLI member identifier that may
// be a UUID or an email. The web/API flow derives the member from
// the session; the CLI doesn't have a session, so the operator
// passes the ID explicitly. Tries UUID first (no IO), then falls
// back to the email lookup. Errors out with a clear message rather
// than letting the service-side validation do the talking.
func resolveWFHReportMemberID(ctx context.Context, db *database.DB, idOrEmail string) string {
	if _, err := uuid.Parse(idOrEmail); err == nil {
		return idOrEmail
	}
	m, err := db.GetMemberByEmail(ctx, idOrEmail)
	if err != nil || m == nil {
		fmt.Fprintf(os.Stderr, "Could not resolve member %q (not a UUID and no team member found)\n", idOrEmail)
		os.Exit(1)
	}
	return m.ID
}
