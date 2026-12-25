// Command seed writes a fixture into a database: a team with leave,
// WFH days, a rota and a pending swap, so that the pages have
// something on them.
//
// It is a development tool. The interface audit runs it against a
// temporary database before it stands the app up; it has no business
// near a live one.
//
// Usage:
//
//	go run ./cmd/seed <database path>
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/inful/madhatter/internal/rota"
	"github.com/inful/madhatter/internal/testutil"
)

// seedMember is one person in the fixture.
type seedMember struct {
	name     string
	email    string
	birthday time.Time
	// recurring puts the member on a contractual WFH day, so the
	// team page shows the recurring-WFH badges and the materialiser
	// has rows to work with.
	recurring bool
}

// seedMembers is the team. The dev user is first: the fake login
// resolves dev@example.com, and the first user to log in becomes the
// administrator.
var seedMembers = []seedMember{
	{name: "Development User", email: "dev@example.com"},
	{name: "Alice Anderson", email: "alice@example.com", birthday: time.Date(1991, 4, 17, 0, 0, 0, 0, time.UTC)},
	{name: "Bob Brown", email: "bob@example.com", birthday: time.Date(1988, 9, 2, 0, 0, 0, 0, time.UTC)},
	{name: "Carol Chen", email: "carol@example.com", recurring: true},
	{name: "David Diaz", email: "david@example.com"},
	{name: "Erin Evans", email: "erin@example.com", recurring: true},
	{name: "Frank Fischer", email: "frank@example.com", recurring: true},
	{name: "Grace Garcia", email: "grace@example.com"},
	{name: "Henry Huang", email: "henry@example.com"},
	{name: "Isabel Ibrahim", email: "isabel@example.com"},
}

const (
	// rotaDays is how far the rota reaches: the dashboard's matrix
	// shows a fortnight.
	rotaDays = 14

	// argsCount is how many arguments the command takes: the path of
	// the database to seed.
	argsCount = 2

	// exitUsage and exitFailure are the exit codes.
	exitUsage   = 2
	exitFailure = 1

	// wfhDays is how many WFH days the dev member gets: one
	// recurring, one ad-hoc and one withdrawn.
	wfhDays = 3
)

func main() {
	if len(os.Args) < argsCount {
		log.Printf("usage: seed <database path>")
		os.Exit(exitUsage)
	}

	if err := run(os.Args[1]); err != nil {
		log.Printf("seed: %v", err)
		os.Exit(exitFailure)
	}
}

// run seeds the database at path.
func run(path string) error {
	db, err := database.New(path)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	defer func() { _ = db.Close() }()

	if err := seed(db, time.Now().UTC()); err != nil {
		return fmt.Errorf("seed %s: %w", path, err)
	}
	//nolint:gosec // G706: the path is the operator's own argument, printed back to them.
	log.Printf("seed: wrote the fixture to %s\n", path)
	return nil
}

// seed writes the fixture into db.
//
// The dates are relative to today, so the fixture always straddles
// the current day: today is on the matrix, this week's leave is in
// the request list, and the picker's dates are in the future. Every
// date that has to be a working day is moved forward to one.
func seed(db *database.DB, today time.Time) error {
	ctx := context.Background()

	ids, err := seedTeam(ctx, db)
	if err != nil {
		return err
	}
	dev := ids[0]

	if err := seedLeave(ctx, db, ids, today); err != nil {
		return err
	}
	if err := seedWFH(ctx, db, dev, today); err != nil {
		return err
	}
	if err := seedRota(ctx, db, today); err != nil {
		return err
	}
	return seedSwap(ctx, db, today)
}

// seedTeam adds the team and returns the member ids in the order
// they were added.
func seedTeam(ctx context.Context, db *database.DB) ([]string, error) {
	ids := make([]string, 0, len(seedMembers))

	for _, m := range seedMembers {
		var birthday *time.Time
		if !m.birthday.IsZero() {
			b := m.birthday
			birthday = &b
		}

		id, err := db.AddTeamMember(ctx, m.name, m.email, birthday)
		if err != nil {
			return nil, fmt.Errorf("add %s: %w", m.email, err)
		}

		if m.recurring {
			err = db.GetQueries().SetTeamMemberRecurringWFHDays(ctx, sqlc.SetTeamMemberRecurringWFHDaysParams{
				ID:                    id,
				RecurringWfhMonday:    1,
				RecurringWfhWednesday: 1,
				RecurringWfhFriday:    1,
			})
			if err != nil {
				return nil, fmt.Errorf("set recurring days for %s: %w", m.email, err)
			}
		}

		ids = append(ids, id)
	}
	return ids, nil
}

// seedLeave files one leave request in each status the schema
// allows, so the requests list, the approval queue and the leave
// chart all have rows. The approved one also becomes an absence, so
// the schedule matrix shows a day somebody is away.
func seedLeave(ctx context.Context, db *database.DB, ids []string, today time.Time) error {
	type proposal struct {
		member    int
		offset    int
		days      int
		leaveType string
		status    string
	}

	requests := []proposal{
		{1, 1, 3, database.LeaveTypeLeave, database.LeaveProposalStatusProposed},
		{2, 3, 2, database.LeaveTypeConference, database.LeaveProposalStatusApproved},
		{3, 5, 4, database.LeaveTypeLeave, database.LeaveProposalStatusDenied},
		{4, 8, 1, database.LeaveTypeLeave, database.LeaveProposalStatusCancelled},
	}

	for _, r := range requests {
		start := nextWeekday(today.AddDate(0, 0, r.offset))
		end := start.AddDate(0, 0, r.days-1)

		_, err := db.CreateLeaveProposal(ctx, database.LeaveProposal{
			MemberID:  ids[r.member],
			StartDate: start.Format("2006-01-02"),
			EndDate:   end.Format("2006-01-02"),
			LeaveType: r.leaveType,
			Status:    r.status,
			CreatedBy: ids[0],
		})
		if err != nil {
			return fmt.Errorf("file the %s leave request: %w", r.status, err)
		}

		// A request only becomes an absence when it is approved, and
		// the absence is what the rota reads when it assigns cover.
		if r.status == database.LeaveProposalStatusApproved {
			_, err = db.CreateLeaveRecord(ctx, ids[r.member],
				start.Format("2006-01-02"), end.Format("2006-01-02"), r.leaveType, ids[0])
			if err != nil {
				return fmt.Errorf("record the approved absence: %w", err)
			}
		}
	}
	return nil
}

// seedWFH gives the dev member WFH days: an approved recurring one
// and an approved ad-hoc one, so the quota card has figures and the
// on-site picker has a date to pick, and a withdrawn one, so the WFH
// list shows every state it can be in.
//
// The three dates come from one cursor rather than three independent
// shifts from today: shifts moved forward to a working day
// independently, and on a Wednesday two of them landed on the same
// date and the seed died half-way through. testutil.NextBusinessDays
// hands back distinct working days, which is the whole requirement.
func seedWFH(ctx context.Context, db *database.DB, devID string, today time.Time) error {
	days := testutil.NextBusinessDays(today, wfhDays)

	if err := db.CreateApprovedRecurringWFHRequest(ctx, devID, days[0].Format("2006-01-02"), today); err != nil {
		return fmt.Errorf("seed the recurring WFH day: %w", err)
	}

	row, err := db.CreateWFHRequest(ctx, devID, days[1].Format("2006-01-02"))
	if err != nil {
		return fmt.Errorf("file the ad-hoc WFH day: %w", err)
	}
	err = db.UpdateWFHRequestStatus(ctx, row.ID, database.WFHStatusApproved)
	if err != nil {
		return fmt.Errorf("approve the ad-hoc WFH day: %w", err)
	}

	gone, err := db.CreateWFHRequest(ctx, devID, days[2].Format("2006-01-02"))
	if err != nil {
		return fmt.Errorf("file the withdrawn WFH day: %w", err)
	}
	err = db.UpdateWFHRequestStatus(ctx, gone.ID, database.WFHStatusWithdrawn)
	if err != nil {
		return fmt.Errorf("withdraw the WFH day: %w", err)
	}
	return nil
}

// seedRota fills the fortnight the dashboard's matrix shows.
func seedRota(ctx context.Context, db *database.DB, today time.Time) error {
	engine := rota.NewEngine(db)
	if err := engine.GenerateSchedule(ctx, today, today.AddDate(0, 0, rotaDays)); err != nil {
		return fmt.Errorf("generate the rota: %w", err)
	}
	return nil
}

// seedSwap files a pending HAT-day swap, so the swaps page has a row
// to show. A swap trades one day for another, so the two assignments
// have to be on different dates and belong to different people.
func seedSwap(ctx context.Context, db *database.DB, today time.Time) error {
	assignments, err := db.GetAssignmentsByDateRange(ctx,
		today.Format("2006-01-02"), today.AddDate(0, 0, rotaDays).Format("2006-01-02"))
	if err != nil {
		return fmt.Errorf("read the rota: %w", err)
	}

	var requester, target *database.RotaAssignment
	for i := range assignments {
		if requester == nil {
			requester = &assignments[i]
			continue
		}
		if assignments[i].MemberID != requester.MemberID && assignments[i].Date != requester.Date {
			target = &assignments[i]
			break
		}
	}

	if requester == nil || target == nil {
		// A fortnight with no rota (a holiday week, a team too small
		// to rotate) is not a failure: the swap page shows an empty
		// state, and the rest of the fixture is still good.
		return nil
	}

	_, err = db.CreateHatSwap(ctx, requester.ID, target.ID, requester.MemberID, target.MemberID)
	if err != nil {
		return fmt.Errorf("file the swap: %w", err)
	}
	return nil
}

// nextWeekday moves t forward to the next day the rota works on.
func nextWeekday(t time.Time) time.Time {
	for t.Weekday() == time.Saturday || t.Weekday() == time.Sunday {
		t = t.AddDate(0, 0, 1)
	}
	return t
}
