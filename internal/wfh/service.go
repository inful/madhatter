package wfh

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/inful/madhatter/internal/dates"
	"github.com/inful/madhatter/internal/envutil"
	"github.com/inful/madhatter/internal/notify"
)

const (
	defaultMinOnsitePercentage = 50.0
	defaultMinOnsiteAbsolute   = 1
	defaultMaxDaysPerPeriod    = 2
	defaultPeriodDays          = 7
	// defaultSettlementDays covers one full period so a request
	// submitted on day N for any day in the current or next period
	// is settled by the next scheduler tick. The previous value of 2
	// left a five-day gap that surfaced as "still pending over the
	// weekend" reports.
	defaultSettlementDays     = 7
	defaultRequestHorizonDays = 90
	defaultPurgeEnabled       = true
	// defaultSettlementInterval is the period between scheduler
	// ticks. 15 minutes keeps the perceived lag between submitting a
	// request and seeing the approve/deny decision under 15 minutes
	// for ops that want a near-real-time feel, while still cheap on
	// CPU. A daily tick (the previous default) is fine for back-office
	// processing but means a request submitted at 4:55pm waits until
	// midnight to be settled.
	defaultSettlementInterval = 15 * time.Minute
	// defaultPeriodAnchor is a known Monday used as the period epoch.
	defaultPeriodAnchor = "2026-01-05"

	// coPresenceCohortCap is the maximum cohort size the SQL
	// query's IN list accepts. Larger cohorts are truncated;
	// the picker treats truncated cohort members as if they
	// weren't there (the candidate scores the sentinel).
	// Three matches the 3 explicit placeholders in the
	// GetLatestCoPresencePerMember query shape.
	coPresenceCohortCap = 3

	// backfillSafetyMultiplier bounds the backfill loop
	// defaultCoPresenceEnabled is the kill switch for the
	// co-presence tiebreaker (step 10 of
	// plans/assigned-wfh-plan.md). Default true so the picker
	// rotates burden across the team by default; ops that don't
	// want the metric (privacy concerns, early-rollout testing)
	// can disable it without disabling the picker itself.
	defaultCoPresenceEnabled = true
	// defaultCoPresenceHorizonDays = 14 calendar days. 14
	// calendar days spans two work weeks for the picker to
	// consider "recent co-presence." The score itself is in
	// calendar days (see plans/assigned-wfh-plan.md section 4).
	defaultCoPresenceHorizonDays = 14
	// defaultCoPresenceRetentionDays = 30 calendar days.
	// Must be >= CoPresenceHorizonDays or the env loader
	// fails fast at boot. 30 keeps about a month of history,
	// which is enough for the picker to detect a "haven't been
	// on-site with the cohort recently" signal even when the
	// team takes a 2-week holiday mid-cycle.
	defaultCoPresenceRetentionDays = 30
	// defaultAssignmentEnabled is the kill switch for the
	// picker itself. Default true so the seat-cap math runs
	// automatically once WFH_SEAT_CAP is set; ops can disable
	// the picker without disabling the rest of the feature
	// (settlement, admin mark, withdrawal).
	defaultAssignmentEnabled = true
)

// Config holds the configuration for the WFH feature.
type Config struct {
	// Enabled controls whether the WFH feature is active.
	Enabled bool
	// MinOnsitePercentage is the minimum percentage of active members who must be on-site.
	MinOnsitePercentage float64
	// MinOnsiteAbsolute is the absolute minimum number of members who must be on-site.
	MinOnsiteAbsolute int
	// MaxDaysPerPeriod is the maximum number of WFH days (pending + approved) per quota period.
	MaxDaysPerPeriod int
	// PeriodDays is the length of one quota period in days.
	PeriodDays int
	// PeriodAnchor is a fixed past date (YYYY-MM-DD) used as the epoch for computing period boundaries.
	PeriodAnchor string
	// SettlementDays is how many days ahead pending requests are auto-settled.
	SettlementDays int
	// SettlementInterval is the period between scheduler ticks. A
	// shorter value reduces the perceived latency between submission
	// and the approve/deny decision but adds light DB load. Defaults
	// to 15 minutes; can be set via WFH_SETTLEMENT_INTERVAL.
	SettlementInterval time.Duration
	// RequestHorizonDays is how many days ahead a WFH request can be submitted.
	RequestHorizonDays int
	// PurgeEnabled controls whether past-period wfh_requests rows are
	// automatically hard-deleted by the scheduler. When true (default),
	// the daily scheduler runs PurgePastPeriods after each settle tick.
	// Set to false to keep historical WFH rows indefinitely. Note that
	// the WFH feature itself (Enabled) gates the purge as well — when
	// Enabled is false the purge is skipped everywhere.
	PurgeEnabled bool
	// SeatCap is the maximum on-site headcount. When > 0, the
	// picker (step 7 of plans/assigned-wfh-plan.md) assigns WFH to
	// members whose voluntary + admin-marked + swap WFHs would
	// otherwise leave the on-site count over this number. When
	// 0 (the default), the picker is a no-op — the existing
	// behavior. Distinct from MinOnsiteAbsolute, which is the
	// *floor* (settlement denies WFH if approving would drop
	// on-site below that number). Same numerical sense,
	// opposite enforcement direction.
	SeatCap int
	// AssignmentEnabled is the kill switch for the picker. When
	// false, the picker is a no-op regardless of SeatCap.
	// Default true so the seat-cap math runs automatically
	// once SeatCap is set.
	AssignmentEnabled bool
	// CoPresenceEnabled is the kill switch for the
	// co-presence tiebreaker. When false, every candidate's
	// score is 0 and the picker degenerates to
	// (periodWFHCount, alphabetical). The picker itself
	// still runs — only the tiebreaker is suppressed.
	CoPresenceEnabled bool
	// CoPresenceHorizonDays is the calendar days back the
	// picker scans for prior co-presence. 14 (≈ two work
	// weeks) is the conservative default. Score itself is
	// in calendar days.
	CoPresenceHorizonDays int
	// CoPresenceRetentionDays is how many calendar days the
	// wfh_co_presence rows are kept. Must be >=
	// CoPresenceHorizonDays or the env loader fails fast
	// at boot. 30 keeps roughly a month of history.
	CoPresenceRetentionDays int
}

// LoadConfigFromEnv loads WFH configuration from environment variables.
// The five new knobs are added by the seat-cap picker (step 6 of
// plans/assigned-wfh-plan.md). The env var names mirror the
// doc-triggers table in the README and help.html — if you add or
// rename any of them, update those two files in the same commit
// per the project's documentation discipline.
func LoadConfigFromEnv() Config {
	return Config{
		Enabled:             envutil.Bool("WFH_ENABLED", true),
		MinOnsitePercentage: envutil.Float64("WFH_MIN_ONSITE_PERCENTAGE", defaultMinOnsitePercentage),
		MinOnsiteAbsolute:   envutil.Int("WFH_MIN_ONSITE_ABSOLUTE", defaultMinOnsiteAbsolute),
		MaxDaysPerPeriod:    envutil.Int("WFH_MAX_DAYS_PER_PERIOD", defaultMaxDaysPerPeriod),
		PeriodDays:          envutil.Int("WFH_PERIOD_DAYS", defaultPeriodDays),
		PeriodAnchor:        envutil.String("WFH_PERIOD_ANCHOR", defaultPeriodAnchor),
		SettlementDays:      envutil.Int("WFH_SETTLEMENT_DAYS", defaultSettlementDays),
		SettlementInterval:  defaultSettlementIntervalFromEnv(),
		RequestHorizonDays:  envutil.Int("WFH_REQUEST_HORIZON_DAYS", defaultRequestHorizonDays),
		PurgeEnabled:        envutil.Bool("WFH_PURGE_ENABLED", defaultPurgeEnabled),
		// Seat-cap picker (Phase 2). The five knobs are independent
		// of the existing floor / quota knobs; SeatCap can be 0
		// (the picker is a no-op) without disturbing MinOnsiteAbsolute
		// or MaxDaysPerPeriod.
		SeatCap:                 envutil.Int("WFH_SEAT_CAP", 0),
		AssignmentEnabled:       envutil.Bool("WFH_ASSIGNMENT_ENABLED", defaultAssignmentEnabled),
		CoPresenceEnabled:       envutil.Bool("WFH_COPRESENCE_ENABLED", defaultCoPresenceEnabled),
		CoPresenceHorizonDays:   envutil.Int("WFH_COPRESENCE_HORIZON_DAYS", defaultCoPresenceHorizonDays),
		CoPresenceRetentionDays: envutil.Int("WFH_COPRESENCE_RETENTION_DAYS", defaultCoPresenceRetentionDays),
	}
}

// defaultSettlementIntervalFromEnv reads WFH_SETTLEMENT_INTERVAL
// (time.ParseDuration format like "15m", "1h", "30s") and falls back
// to defaultSettlementInterval on missing / unparseable values. The
// helper exists so the scheduler-test default and the production
// default can stay in lockstep without duplicating the parse logic.
func defaultSettlementIntervalFromEnv() time.Duration {
	return envutil.Duration("WFH_SETTLEMENT_INTERVAL", defaultSettlementInterval)
}

// Validate checks the Config for invariant violations and returns
// an error suitable for logging + aborting process startup. The
// env loader calls this after LoadConfigFromEnv so misconfiguration
// fails fast rather than silently degrading to a half-working
// picker. The current invariants:
//
//   - CoPresenceRetentionDays >= CoPresenceHorizonDays.
//
// Without the invariant, the picker would scan rows that have
// already been pruned, returning a higher-than-expected score for
// every candidate. The horizon is the "what counts as recent"
// window and the retention is "how far back we keep history"; the
// retention must dominate the horizon so every horizon-day has
// data to read.
//
//   - SeatCap >= the on-site floor.
//
// A seat cap below the floor would let the picker empty the office.
// The floor is the larger of MinOnsiteAbsolute and the percentage of
// the on-site-eligible pool, and the pool size is not known when the
// config is loaded — so it is an optional argument. The caller that
// knows it (the picker, which builds the pool for the day) passes it
// and the percentage half of the floor is checked as well; without
// it, only the absolute half is.
//
//   - PeriodDays > 0.
//
// The period math divides the day offset by the period length, so a
// zero-length period panicked with "integer divide by zero" on the
// scheduler's goroutine — the process died and the container
// crash-looped. The bad value is refused at startup instead.
func (c Config) Validate(pool ...int) error {
	if err := c.periodDaysError(); err != nil {
		return err
	}
	if c.CoPresenceRetentionDays < c.CoPresenceHorizonDays {
		return fmt.Errorf("wfh config: CoPresenceRetentionDays (%d) must be >= CoPresenceHorizonDays (%d) — the picker scans the horizon window and would see pruned rows otherwise",
			c.CoPresenceRetentionDays, c.CoPresenceHorizonDays)
	}
	if c.SeatCap > 0 {
		floor := c.MinOnsiteAbsolute
		if len(pool) > 0 {
			floor = c.minOnsiteCount(pool[0])
		}
		if c.SeatCap < floor {
			return fmt.Errorf("wfh config: SeatCap (%d) must be >= the on-site floor (%d) — a seat cap below the floor would empty the office",
				c.SeatCap, floor)
		}
	}
	return nil
}

// periodDaysError returns the error for a quota period that cannot
// hold a day. The period math divides by the period length, so a
// non-positive value is a divide-by-zero, not a degraded mode.
func (c Config) periodDaysError() error {
	if c.PeriodDays <= 0 {
		return fmt.Errorf("wfh config: PeriodDays (%d) must be > 0 — the quota period length cannot be zero", c.PeriodDays)
	}
	return nil
}

// minOnsiteCount is the on-site floor for a pool of the given size:
// the larger of MinOnsiteAbsolute and the percentage of the pool,
// rounded up. The pool is the set of members who could be in the
// office — the permanently-remote members are never there, so they
// must not count towards the floor.
func (c Config) minOnsiteCount(pool int) int {
	const pctDivisor = 100.0
	pctMin := int(math.Ceil(float64(pool) * c.MinOnsitePercentage / pctDivisor))
	if pctMin < c.MinOnsiteAbsolute {
		return c.MinOnsiteAbsolute
	}
	return pctMin
}

// Service orchestrates WFH request settlement and quota management.
type Service struct {
	db  *database.DB
	cfg Config

	// notifierMu guards notifier. The notifier is wired once, at
	// startup, and read from the settlement's goroutine: an
	// unguarded read there could see a half-written interface value
	// and skip the notification for a verdict it had already
	// written to the database.
	notifierMu sync.RWMutex
	notifier   notify.Notifier

	// settleMu serializes the settlement of a date. The settlement
	// reads the free slots and then writes the verdicts; two
	// settlements of the same date at once would both read the same
	// free count and each approve its own request, so the team would
	// be further from the on-site floor than the rule allows.
	//
	// It also covers the seat-cap picker: the picker reads the
	// on-site count and then inserts its rows, so two runs at once
	// would both see the same room and each assign their own
	// members, leaving the office over the cap.
	settleMu sync.Mutex
}

// NewService creates a new WFH service with the given database and configuration.
func NewService(db *database.DB, cfg Config) *Service {
	return &Service{db: db, cfg: cfg}
}

// SetNotifier wires a notifier that the service calls after each WFH
// state transition (settlement approve/deny, admin withdraw). nil
// disables notifications; tests can omit the dependency.
func (s *Service) SetNotifier(n notify.Notifier) {
	s.notifierMu.Lock()
	defer s.notifierMu.Unlock()
	s.notifier = n
}

// currentNotifier returns the wired notifier, or nil when none is
// wired. The read is guarded because the settlement reads it from
// its own goroutine while the server wires it at startup.
func (s *Service) currentNotifier() notify.Notifier {
	s.notifierMu.RLock()
	defer s.notifierMu.RUnlock()
	return s.notifier
}

// Config returns the service configuration.
func (s *Service) Config() Config {
	return s.cfg
}

// QuotaStatus describes a member's WFH usage in the quota period
// containing some reference date. The reference date is normally
// today (GetQuotaStatus) but can be a future date (GetQuotaStatusForDate)
// — useful for forms where the user picks a date in a different
// quota period than the one today belongs to.
type QuotaStatus struct {
	PeriodStart string
	PeriodEnd   string
	Used        int
	Remaining   int
	// OverQuotaBy is the number of days the member is over
	// WFH_MAX_DAYS_PER_PERIOD. Zero in the normal case. Set when
	// an admin has marked the member as WFH past their quota
	// (the mark is a full override; the quota counter is still
	// incremented so the dashboard reflects the actual state).
	OverQuotaBy int
}

// ComputePeriodBounds computes the start and end of the quota period containing the given date.
//
// A period length of zero (or less) is refused with an error rather
// than dividing by zero: the callers include the settlement tick's
// goroutine, where a panic killed the whole process.
func (s *Service) ComputePeriodBounds(date time.Time) (start, end time.Time, err error) {
	if cfgErr := s.cfg.periodDaysError(); cfgErr != nil {
		return time.Time{}, time.Time{}, cfgErr
	}
	anchor, err := time.Parse("2006-01-02", s.cfg.PeriodAnchor)
	if err != nil {
		return time.Time{}, time.Time{}, errors.New("invalid WFH_PERIOD_ANCHOR: " + s.cfg.PeriodAnchor)
	}

	days := int(date.UTC().Truncate(dates.HoursPerDay*time.Hour).Sub(anchor.UTC()).Hours() / dates.HoursPerDay)
	periodIndex := days / s.cfg.PeriodDays
	if days < 0 {
		// Integer division rounds towards zero; adjust for negative offsets.
		periodIndex = (days - s.cfg.PeriodDays + 1) / s.cfg.PeriodDays
	}

	start = anchor.UTC().AddDate(0, 0, periodIndex*s.cfg.PeriodDays)
	end = start.AddDate(0, 0, s.cfg.PeriodDays-1)
	return start, end, nil
}

// IsPurgeEnabled reports whether the past-period purge is active. The
// purge is active only when both the WFH feature is enabled and the
// PurgeEnabled flag is true. Callers can use this to gate the CLI command
// and the admin web button without duplicating the policy.
func (s *Service) IsPurgeEnabled() bool {
	return s.cfg.Enabled && s.cfg.PurgeEnabled
}

// IsEnabled reports whether the WFH feature is active. Gates the
// dashboard "WFH today" button, the same-day report handler, and any
// future caller that needs to surface a kill-switch.
func (s *Service) IsEnabled() bool {
	return s.cfg.Enabled
}

// previousPeriodStart returns the start (inclusive) of the quota period
// immediately preceding the one containing refDate. The purge keeps rows
// from the current and previous periods, so this is the cut-off date:
// anything strictly before it is deleted.
func (s *Service) previousPeriodStart(refDate time.Time) (time.Time, error) {
	currentStart, _, err := s.ComputePeriodBounds(refDate)
	if err != nil {
		return time.Time{}, err
	}
	return currentStart.AddDate(0, 0, -s.cfg.PeriodDays), nil
}

// PurgePastPeriods hard-deletes every wfh_requests row whose date is
// strictly before the start of the previous quota period (relative to
// now). Returns the cutoff date (YYYY-MM-DD) and the number of rows
// deleted. When IsPurgeEnabled is false the function is a no-op and
// returns ("", 0, nil) — callers wanting an error path should check
// IsPurgeEnabled before calling.
//
// The deletion is non-recoverable; callers wanting a preview should
// call PurgePastPeriodsDryRun first. The scheduler runs this after each
// settle tick; the CLI and admin web button surface the dry-run by
// default to keep the destructive action explicit.
func (s *Service) PurgePastPeriods(ctx context.Context) (string, int64, error) {
	if !s.IsPurgeEnabled() {
		return "", 0, nil
	}
	cutoff, err := s.previousPeriodStart(time.Now().UTC())
	if err != nil {
		return "", 0, err
	}
	cutoffStr := cutoff.Format("2006-01-02")
	deleted, err := s.db.PurgeWFHRequestsBefore(ctx, cutoffStr)
	if err != nil {
		return cutoffStr, 0, err
	}
	if deleted > 0 {
		slog.Info("WFH past-period purge completed", "deleted", deleted, "cutoff", cutoffStr)
	}
	return cutoffStr, deleted, nil
}

// PurgePastPeriodsDryRun returns the cutoff date and the number of rows
// that PurgePastPeriods WOULD delete, without touching the table. Same
// gating as PurgePastPeriods: returns ("", 0, nil) when disabled.
func (s *Service) PurgePastPeriodsDryRun(ctx context.Context) (string, int64, error) {
	if !s.IsPurgeEnabled() {
		return "", 0, nil
	}
	cutoff, err := s.previousPeriodStart(time.Now().UTC())
	if err != nil {
		return "", 0, err
	}
	cutoffStr := cutoff.Format("2006-01-02")
	count, err := s.db.CountWFHRequestsBefore(ctx, cutoffStr)
	if err != nil {
		return cutoffStr, 0, err
	}
	return cutoffStr, count, nil
}

// GetQuotaStatus returns the quota status for the given member as of now.
func (s *Service) GetQuotaStatus(ctx context.Context, memberID string) (QuotaStatus, error) {
	return s.GetQuotaStatusForDate(ctx, memberID, time.Now().UTC())
}

// GetQuotaStatusForDate returns the quota status for the quota period
// containing the given date. Mirrors GetQuotaStatus but lets the caller
// scope the period to a non-today date — needed by the WFH request
// form so the quota banner reflects the period the user is requesting
// for, not always the current period. A user with 0 remaining in the
// current period can still have 2 remaining in the next period, and
// the form should reflect that.
func (s *Service) GetQuotaStatusForDate(ctx context.Context, memberID string, refDate time.Time) (QuotaStatus, error) {
	start, end, err := s.ComputePeriodBounds(refDate)
	if err != nil {
		return QuotaStatus{}, err
	}

	requests, err := s.db.GetWFHRequestsVoluntaryInPeriod(ctx, memberID,
		start.Format("2006-01-02"), end.Format("2006-01-02"))
	if err != nil {
		return QuotaStatus{}, err
	}

	// Recurring-WFH occurrences are pre-materialized as approved rows by the
	// materializer, so they're already counted in len(requests). No separate
	// recurring-day accounting is needed at this layer.
	used := len(requests)
	remaining := max(s.cfg.MaxDaysPerPeriod-used, 0)
	overQuotaBy := max(used-s.cfg.MaxDaysPerPeriod, 0)

	return QuotaStatus{
		PeriodStart: start.Format("2006-01-02"),
		PeriodEnd:   end.Format("2006-01-02"),
		Used:        used,
		Remaining:   remaining,
		OverQuotaBy: overQuotaBy,
	}, nil
}

// IsHoliday reports whether the given date (YYYY-MM-DD) falls on a
// holiday according to the database's installed holiday checker.
// Returns false when the date fails to parse (the form layer will
// surface that as a separate error) or when no checker is installed
// (the production default installs one on database init).
func (s *Service) IsHoliday(date string) bool {
	t, err := time.Parse("2006-01-02", date)
	if err != nil {
		return false
	}
	return s.db.IsHoliday(t)
}

// CanWithdraw reports whether the WFH request for the given date
// can still be withdrawn. A request is withdrawable as long as
// its date is today or later (i.e., the day has not yet passed).
// Once the date is in the past, the request is no longer
// withdrawable — the day has already been lived and the
// on-site roster has been acted on. This applies to both
// self-withdraw and admin-withdraw.
func (s *Service) CanWithdraw(wfhDate time.Time) bool {
	return !wfhDate.UTC().Before(dates.Today())
}

// MaxRequestDate returns the latest date (midnight UTC) up to which an
// ad-hoc WFH request can be submitted. Contractual recurring-WFH rows are
// produced by the materializer, which is not bounded by this horizon.
func (s *Service) MaxRequestDate() time.Time {
	now := time.Now().UTC()
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).
		AddDate(0, 0, s.cfg.RequestHorizonDays)
}

// ValidateRequestDate reports whether the given date is within the request horizon.
// Returns nil if valid; ErrWFHDateTooFar if beyond the horizon; ErrWFHInvalidDate if unparseable.
func (s *Service) ValidateRequestDate(date string) error {
	wfhDate, err := time.Parse("2006-01-02", date)
	if err != nil {
		return database.ErrWFHInvalidDate
	}
	if wfhDate.After(s.MaxRequestDate()) {
		return database.ErrWFHDateTooFar
	}
	return nil
}

// CheckQuota reports whether the member has remaining WFH days in the period containing date.
func (s *Service) CheckQuota(ctx context.Context, memberID, date string) (bool, error) {
	wfhDate, err := time.Parse("2006-01-02", date)
	if err != nil {
		return false, database.ErrWFHInvalidDate
	}

	// Weekends and holidays are not valid WFH days. Mirror the DB-layer
	// guard so forms can disable the date picker and surface a clear
	// error to the user.
	//
	// The weekend comes first: the holiday checker is the holiday
	// service's ShouldSkipDate, and that answers true for weekends too
	// — so a Saturday was refused here as a holiday.
	if dates.IsWeekend(wfhDate) {
		return false, database.ErrWFHOnWeekend
	}
	if s.db.IsHoliday(wfhDate) {
		return false, database.ErrWFHOnHoliday
	}

	start, end, err := s.ComputePeriodBounds(wfhDate)
	if err != nil {
		return false, err
	}

	requests, err := s.db.GetWFHRequestsVoluntaryInPeriod(ctx, memberID,
		start.Format("2006-01-02"), end.Format("2006-01-02"))
	if err != nil {
		return false, err
	}

	// Recurring occurrences are already in len(requests) as pre-approved rows.
	// A request for a date that is the member's contractual recurring weekday
	// will fail with ErrWFHDuplicateRequest at the DB layer; we let that error
	// surface so the form can offer a withdraw-first flow.
	used := len(requests)
	return used < s.cfg.MaxDaysPerPeriod, nil
}

// SettlePendingRequests auto-approves or denies all pending WFH requests whose dates fall
// within the settlement window. It groups requests by date, enforces on-site minimums,
// and prioritizes by (fewest period days used ASC, earliest created_at ASC).
//
// Phase 2 of plans/assigned-wfh-plan.md: the picker (step 8) runs
// after settlement for every working day in the settlement window,
// independent of byDate. A date can be over cap even with zero
// pending WFH requests (everyone is on-site, no one asked to WFH,
// but the cap is exceeded) — running the picker over the full window
// catches that case. byDate iteration alone wouldn't.
func (s *Service) SettlePendingRequests(ctx context.Context) error {
	cutoff := time.Now().UTC().AddDate(0, 0, s.cfg.SettlementDays)
	cutoffStr := cutoff.Format("2006-01-02")

	// Materialize recurring occurrences for the settlement window before
	// processing pending requests, so approved recurring rows are visible to
	// the on-site-minimums accounting. Materialization is idempotent and
	// bounded to the next SettlementDays.
	today := dates.Today()
	if _, err := s.EnsureRecurringMaterialized(ctx, today, cutoff); err != nil {
		slog.Error("WFH recurring materializer failed", "error", err)
	}

	pending, err := s.db.GetPendingForSettlement(ctx, cutoffStr)
	if err != nil {
		return err
	}

	// Group by date.
	byDate := make(map[string][]database.WFHRequest)
	for i := range pending {
		byDate[pending[i].Date] = append(byDate[pending[i].Date], pending[i])
	}

	// Process each date in chronological order.
	dates := make([]string, 0, len(byDate))
	for d := range byDate {
		dates = append(dates, d)
	}
	sort.Strings(dates)

	for _, date := range dates {
		events, err := s.settleDate(ctx, date, byDate[date])
		if err != nil {
			slog.Error("WFH settlement error", "date", date, "error", err)
		}
		// The members are told after the settlement lock is
		// released: the notification writes to the outbox, and
		// holding the lock across those writes keeps the single
		// SQLite writer busy for the whole batch.
		s.fireSettlementEvents(ctx, events)
	}
	s.settleAssignmentPass(ctx, today, cutoff)
	if err := s.AutoCancelExpiredSwaps(ctx); err != nil {
		slog.Error("WFH swap auto-cancel failed", "error", err)
	}
	if err := s.BackfillCoPresence(ctx); err != nil {
		slog.Error("WFH co-presence backfill failed", "error", err)
	}
	return nil
}

// settleAssignmentPass runs the seat-cap picker for every working
// day in the settlement window [today, cutoff]. Independent of
// byDate — a date can be over cap even with zero pending WFH
// requests. The picker is a no-op for past dates, holidays, and
// weekends (handled inside AssignWFHForDate). Errors are logged
// and the loop continues — one bad date must not block the rest
// of the window.
//
// The pass holds the settlement lock: the picker reads the on-site
// count and then inserts its rows, so two runs at once — a scheduler
// tick and the admin's "Settle now" button — would both see the
// same room and each assign their own members, leaving the office
// over the cap and telling a member they are WFH on a day the cap
// says they should be on site.
func (s *Service) settleAssignmentPass(ctx context.Context, today, cutoff time.Time) {
	if !s.cfg.Enabled || !s.cfg.AssignmentEnabled || s.cfg.SeatCap <= 0 {
		return
	}
	s.settleMu.Lock()
	defer s.settleMu.Unlock()
	for d := today; !d.After(cutoff); d = d.AddDate(0, 0, 1) {
		if dates.IsWeekend(d) {
			continue
		}
		date := d.Format("2006-01-02")
		if err := s.AssignWFHForDate(ctx, date); err != nil {
			slog.Error("WFH picker failed", "date", date, "error", err)
		}
	}
}

// WriteCoPresenceForPastDate records co-presence pairs for the
// given date. Step 11 of plans/assigned-wfh-plan.md. Called from
// RefreshFor (opportunistic — a calendar render that walks past
// dates catches the cohort while it's fresh) and from the
// scheduler's BackfillCoPresence pass (the authoritative
// eventually-consistent source).
//
// Implementation: build a Cohort snapshot for date (active -
// leave - permanent WFH - approved WFH), then enumerate all
// C(n, 2) unordered pairs from the on-site IDs and write the day in
// one transaction. The bool lets us count actual writes per call
// without a second SELECT. INSERT OR IGNORE — idempotent. The
// UNIQUE constraint guarantees correctness across concurrent
// writers; the CHECK constraint enforces canonical (a < b)
// ordering at the storage layer.
//
// Returns the number of pairs actually written (i.e., not
// skipped as duplicates). The pair count for an empty
// cohort is 0; for a single-member cohort, 0; for n>=2,
// C(n,2) = n*(n-1)/2.
func (s *Service) WriteCoPresenceForPastDate(ctx context.Context, dateStr string) (int, error) {
	date, err := time.Parse("2006-01-02", dateStr)
	if err != nil {
		return 0, database.ErrWFHInvalidDate
	}
	if !s.pastDateGuard(date) {
		return 0, nil
	}
	cohort, err := s.NewCohort(ctx, dateStr)
	if err != nil {
		return 0, err
	}
	return s.writeCoPresencePairs(ctx, dateStr, cohort.OnSiteIDs())
}

// pastDateGuard returns true when the given date is strictly
// before today (UTC midnight). Used by both the writer
// (WriteCoPresenceForPastDate) and the picker (AssignWFHForDate
// past-date branch) to short-circuit before any DB work.
func (s *Service) pastDateGuard(date time.Time) bool {
	nowUTC := time.Now().UTC()
	today := time.Date(nowUTC.Year(), nowUTC.Month(), nowUTC.Day(), 0, 0, 0, 0, time.UTC)
	return date.UTC().Before(today)
}

// minPairSize is the minimum cohort size for which co-presence
// pairs exist. n=0 or n=1 → no pairs; n>=2 → C(n,2) pairs.
const minPairSize = 2

// writeCoPresencePairs writes all C(n, 2) pairs for the given
// onSite set. Returns the count of newly-inserted pairs (zero
// when the cohort is too small, when every pair already
// exists, or when n < minPairSize).
//
// The day's pairs are ONE transaction. A day is written as a unit:
// before the fix every pair was its own auto-commit statement, so a
// failure in the middle left the day with half its rows — and the
// next tick saw rows for that date and skipped the day for good
// (HasCoPresenceForDate), leaving the picker to score against half a
// day's history. A failed day now leaves nothing behind, so the next
// tick retries it.
func (s *Service) writeCoPresencePairs(ctx context.Context, dateStr string, onSite []string) (int, error) {
	if len(onSite) < minPairSize {
		return 0, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	q := s.db.GetQueries().WithTx(tx)
	written := 0
	for i := range onSite {
		for j := i + 1; j < len(onSite); j++ {
			inserted, err := insertCoPresencePair(ctx, q, dateStr, onSite[i], onSite[j])
			if err != nil {
				return 0, err
			}
			if inserted {
				written++
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return written, nil
}

// insertCoPresencePair writes one co-presence pair through the
// transaction's queries.
//
// The pair is canonicalised (member_id_a < member_id_b) and the row
// id is derived from the pair, so a repeated write is a no-op on the
// primary key as well as on the (working_date, a, b) unique
// constraint. The id and the ordering match
// database.InsertWFHCoPresencePair, so both writers produce the same
// row for the same pair.
func insertCoPresencePair(ctx context.Context, q *sqlc.Queries, dateStr, memberA, memberB string) (bool, error) {
	if memberA > memberB {
		memberA, memberB = memberB, memberA
	}
	workingDate, err := time.Parse("2006-01-02", dateStr)
	if err != nil {
		return false, database.ErrWFHInvalidDate
	}
	result, err := q.RecordWFHCoPresencePair(ctx, sqlc.RecordWFHCoPresencePairParams{
		CoPresenceID: "co-pres-" + dateStr + "-" + memberA + "-" + memberB,
		WorkingDate:  workingDate,
		MemberIDA:    memberA,
		MemberIDB:    memberB,
	})
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return rows > 0, nil
}

// AutoCancelExpiredSwaps flips every pending swap whose
// swap_date is strictly before today to status='cancelled'.
// Step 15 of plans/assigned-wfh-plan.md: SettlePendingRequests
// calls this after the existing settleDate / settleAssignment
// passes. The cutoff is today (UTC midnight). Past swaps are
// stale — the WFH day they referenced has already happened,
// so the assigned row's "you can swap this out" offer is no
// longer meaningful. The requester is left with their
// assigned WFH and the conflict guard releases, so a future
// "request a swap" submission can succeed without
// contending against the stale pending swap.
func (s *Service) AutoCancelExpiredSwaps(ctx context.Context) error {
	nowUTC := time.Now().UTC()
	today := time.Date(nowUTC.Year(), nowUTC.Month(), nowUTC.Day(), 0, 0, 0, 0, time.UTC)
	return s.db.CancelExpiredWFHSwaps(ctx, today)
}

// BackfillCoPresence runs WriteCoPresenceForPastDate for the
// last N working days, where N is WFH_COPRESENCE_RETENTION_DAYS
// bounded by 7 (the plan's recommendation; the full retention
// window would be 30 days by default but the daily tick only
// needs to catch the last week). Step 11 of
// plans/assigned-wfh-plan.md. Called from the scheduler
// (SettlePendingRequests) after each settlement tick.
//
// The pass also prunes the rows older than the retention window, so
// the documented retention is real: the table only ever holds the
// history the picker reads.
//
// Eventual consistency: the daily backfill re-reads current
// state for each day and writes pair rows via INSERT OR
// IGNORE. Original (possibly incomplete) writes survive
// because INSERT OR IGNORE skips rows that already exist.
// Late-arriving leave approvals or WFH withdrawals on day
// N-2 are reflected in subsequent picker scores but not in
// the original co-presence rows — that's the
// eventually-consistent semantic the plan documents.
func (s *Service) BackfillCoPresence(ctx context.Context) error {
	if s.cfg.CoPresenceEnabled {
		s.backfillCoPresenceWindow(ctx)
	}
	// The retention is only real if something deletes the rows the
	// backfill writes, so the prune runs after every pass — with the
	// writer switched off too, or the rows written before the switch
	// would stay forever.
	return s.pruneCoPresence(ctx)
}

// backfillWalkMargin is how many calendar days the co-presence
// backfill may look at for every working day it writes. A week of
// working days spans at most nine calendar days, so three is a
// generous margin: the walk stops long before it reaches the history.
const backfillWalkMargin = 3

// backfillCoPresenceWindow writes the co-presence pairs for the last
// few working days. Split out of BackfillCoPresence so the pass and
// the prune can be gated separately.
func (s *Service) backfillCoPresenceWindow(ctx context.Context) {
	nowUTC := time.Now().UTC()
	today := time.Date(nowUTC.Year(), nowUTC.Month(), nowUTC.Day(), 0, 0, 0, 0, time.UTC)
	// 7 working days back, capped at retention. The upper bound
	// on `d` is set to 2 * daysBack as a generous safety margin
	// so the loop terminates even if the weekday-skip logic
	// skips too many days.
	daysBack := 7
	if s.cfg.CoPresenceRetentionDays < daysBack {
		daysBack = min(s.cfg.CoPresenceRetentionDays, daysBack)
	}
	// The counter counts the WORKING days written, not the days
	// walked: it used to count calendar days, so the pass reached
	// ten days back instead of the seven it documents.
	//
	// The walk is bounded twice over: by the working days it has
	// written, and by the number of calendar days it may look at.
	// The second bound is what stops a failing query from turning
	// the pass into an endless walk through history — the error paths
	// do not count a written day, so without it a locked database
	// kept the loop running, one failing query per day, for ever.
	//
	// The context is checked too, and that is the case that matters
	// at shutdown: the scheduler cancels the settlement's context and
	// then waits for the goroutine, so a pass that kept walking on a
	// cancelled context would spin until the process was killed and
	// the shutdown would never finish.
	written := 0
	maxDays := daysBack * backfillWalkMargin
	for i := 0; i < maxDays && written < daysBack; i++ {
		if ctx.Err() != nil {
			return
		}
		d := today.AddDate(0, 0, -1-i)
		if dates.IsWeekend(d) {
			continue
		}
		date := d.Format("2006-01-02")

		// A day that already has its pairs is left alone. Writing
		// them again is a no-op per row, but each no-op is still its
		// own write transaction on the single SQLite writer — and the
		// pass runs on every settlement tick.
		has, err := s.db.HasCoPresenceForDate(ctx, date)
		if err != nil {
			slog.Error("WFH co-presence backfill failed", "date", date, "error", err)
			continue
		}
		if has {
			written++
			continue
		}

		if _, err := s.WriteCoPresenceForPastDate(ctx, date); err != nil {
			slog.Error("WFH co-presence backfill failed", "date", date, "error", err)
			continue
		}
		written++
	}
}

// pruneCoPresence deletes the co-presence rows older than the
// retention window (WFH_COPRESENCE_RETENTION_DAYS). The backfill
// writes C(n,2) pairs per working day, so without a prune the table
// grows forever — a 5-person team writes about 2,600 rows a year.
//
// The cutoff is midnight UTC of (today - retention); a row dated
// exactly on the cutoff survives, so the picker still sees a full
// retention window of history.
func (s *Service) pruneCoPresence(ctx context.Context) error {
	cutoff := dates.Today().AddDate(0, 0, -s.cfg.CoPresenceRetentionDays)
	return s.db.PruneWFHCoPresenceOlderThan(ctx, cutoff)
}

// ReportToday is the same-day "unforeseen WFH" entry point. It is the
// fast-path version of the future-dated request flow: creates a
// pending row for today and settles it inline so the caller (web /
// API / CLI) can surface the outcome immediately without waiting for
// the scheduler tick.
//
// Policy: the request is created first, then run through the same
// settleDate logic the scheduler uses, so the capacity-floor
// enforcement stays uniform. If today is at the floor already the
// row is settled to "denied" — the dashboard reads it as On-site
// (no approved row), the user sees a flash banner. There is no
// "auto-approve anyway" escape hatch; fairness for the team wins
// over individual convenience.
//
// Returns the row with its final status. Errors map to:
//   - database.ErrWFHDisabled      — WFH_ENABLED=false
//   - database.ErrWFHOnHoliday      — today is a holiday
//   - database.ErrWFHDuplicateRequest — any row exists for (member, today)
//   - database.ErrWFHQuotaExhausted — member has used the full period quota
//
// The duplicate guard fires for any status (approved, pending,
// withdrawn, cancelled). A self-withdrawn recurring day is a
// resurrectable row that the user must revive through the regular
// request path, not by re-reporting.
func (s *Service) ReportToday(ctx context.Context, memberID string) (database.WFHRequest, error) {
	if !s.cfg.Enabled {
		return database.WFHRequest{}, database.ErrWFHDisabled
	}

	today, err := s.reportTodayValidate(ctx)
	if err != nil {
		return database.WFHRequest{}, err
	}

	exists, err := s.db.HasWFHRequestOnDate(ctx, memberID, today)
	if err != nil {
		return database.WFHRequest{}, err
	}
	if exists {
		return database.WFHRequest{}, database.ErrWFHDuplicateRequest
	}

	hasQuota, err := s.CheckQuota(ctx, memberID, today)
	if err != nil {
		return database.WFHRequest{}, err
	}
	if !hasQuota {
		return database.WFHRequest{}, database.ErrWFHQuotaExhausted
	}

	pending, err := s.db.CreateWFHRequest(ctx, memberID, today)
	if err != nil {
		return database.WFHRequest{}, err
	}

	// Settle inline for today. settleDate already swallows per-row
	// errors and continues, so a transient failure here leaves the row
	// in pending state; the next scheduler tick will pick it up.
	events, sErr := s.settleDate(ctx, today, []database.WFHRequest{*pending})
	if sErr != nil {
		slog.Error("WFH: inline settle failed for ReportToday", "id", pending.ID, "error", sErr)
		return *pending, sErr
	}
	// The member is told after the settlement lock is released.
	s.fireSettlementEvents(ctx, events)

	return s.reportTodayReRead(ctx, pending)
}

// SignalOnSiteToday withdraws any approved WFH row for memberID on
// today's date (UTC). The intent is the dashboard "I'm actually
// coming in today" button: a member normally projected as WFH
// (contractual recurring weekday, permanent-WFH, or an approved
// ad-hoc request) signals they're in the office instead. The
// dashboard's status projection already honors a withdrawn row as
// On-site, so flipping status here is the entire user-visible
// effect. The contractual pattern is unchanged: a recurring
// weekday member who withdraws today is still WFH next week
// unless they withdraw that row too.
//
// Returns the withdrawn row on success. Errors map to:
//   - database.ErrWFHNotFound    — no approved row exists for
//     (member, today); nothing to override. The handler renders
//     a flash banner and stays on the dashboard.
//   - database.ErrWFHDatePassed  — today is in the past
//     (defensive; the dashboard button shouldn't be rendered for
//     past dates but the handler must not silently succeed).
//   - database.ErrWFHAssigned    — the row is system-assigned
//     (cap-picker) or a swap target; the user can't self-override
//     those — they must swap instead.
//
// Ad-hoc and recurring rows are eligible; permanent-WFH members
// have recurring rows that flow through the recurring path. The
// "Withdrawing" wording in the /wfh list page uses the same
// underlying call; this method is the date-keyed entry point
// for callers that don't have a row ID.
func (s *Service) SignalOnSiteToday(ctx context.Context, memberID string) (database.WFHRequest, error) {
	today := dates.Today().Format("2006-01-02")
	return s.withdrawApprovedRowOnDate(ctx, memberID, today)
}

// SignalOnSiteOnDate is the forward-dated sibling of SignalOnSiteToday.
// Phase 3 of the "I'm actually coming in" feature: a member who
// knows today that they'll be in the office on a future WFH day
// can pre-emptively withdraw that row, so the team sees the
// updated projection before the day arrives.
//
// The behavior is identical to SignalOnSiteToday except:
//
//   - The target date is explicit (passed as YYYY-MM-DD), not
//     implicitly today.
//   - Past dates are rejected with database.ErrWFHDatePassed.
//     SignalOnSiteToday uses todayUTC as a sentinel for "the
//     date is not in the past" — that implicit invariant is
//     made explicit here because the dashboard's future-dated
//     control could otherwise be tricked by a tampered query
//     string into overwriting a row from last week.
//
// Errors:
//   - database.ErrWFHInvalidDate — date is not YYYY-MM-DD.
//   - database.ErrWFHDatePassed  — date is strictly before
//     today UTC. Same handler-side flash banner as the today-
//     button's "This WFH day has already passed" message.
//   - database.ErrWFHNotFound    — no approved row exists for
//     (member, date). Surfaced as "No approved WFH on that day
//     to override." so the user understands they need to pick a
//     date they actually have a row for.
//   - database.ErrWFHAssigned    — the row is system-assigned
//     (cap-picker) or a swap target; the user must swap instead.
//
// Returns the withdrawn row on success, mirroring SignalOnSiteToday.
func (s *Service) SignalOnSiteOnDate(ctx context.Context, memberID, date string) (database.WFHRequest, error) {
	parsed, err := time.Parse("2006-01-02", date)
	if err != nil {
		return database.WFHRequest{}, database.ErrWFHInvalidDate
	}

	nowUTC := dates.Today()
	today := time.Date(nowUTC.Year(), nowUTC.Month(), nowUTC.Day(), 0, 0, 0, 0, time.UTC)
	target := time.Date(parsed.Year(), parsed.Month(), parsed.Day(), 0, 0, 0, 0, time.UTC)
	if target.Before(today) {
		return database.WFHRequest{}, database.ErrWFHDatePassed
	}

	return s.withdrawApprovedRowOnDate(ctx, memberID, date)
}

// withdrawApprovedRowOnDate finds an approved row for (member, date)
// that the member is allowed to self-withdraw (ad-hoc or
// recurring, not system-assigned or a swap target) and withdraws
// it. Returns the withdrawn row, or one of:
//
//   - database.ErrWFHAssigned — row exists but is system-assigned
//     or a swap target; the user must swap instead.
//   - database.ErrWFHNotFound — no approved row matches.
//
// Shared between SignalOnSiteToday (the today button) and
// SignalOnSiteOnDate (the Phase 3 forward-dated picker).
func (s *Service) withdrawApprovedRowOnDate(ctx context.Context, memberID, date string) (database.WFHRequest, error) {
	rows, err := s.db.GetWFHRequestsByMember(ctx, memberID)
	if err != nil {
		return database.WFHRequest{}, err
	}
	for i := range rows {
		r := &rows[i]
		if r.Date != date {
			continue
		}
		if r.Status != database.WFHStatusApproved {
			continue
		}
		// Skip system-assigned rows and swap targets; the user
		// must use the swap path to move those.
		if r.Origin == "assigned" || r.Origin == "swap" {
			return database.WFHRequest{}, database.ErrWFHAssigned
		}
		if err := s.db.WithdrawOwnWFHRequest(ctx, r.ID, memberID); err != nil {
			return database.WFHRequest{}, err
		}
		withdrawn, err := s.db.GetWFHRequestByID(ctx, r.ID)
		if err != nil {
			return database.WFHRequest{}, err
		}
		return *withdrawn, nil
	}
	return database.WFHRequest{}, database.ErrWFHNotFound
}

// AdminReassignWFH moves a system-assigned WFH row from one
// member to another in a single transaction. The cap is
// preserved: the original row flips to status='withdrawn'
// (the withdrawn_by column references users(id), so the
// actorUserID is stored raw — the reassign nature is
// surfaced in the notifier's ActorName suffix), and a new
// row with origin='assigned' lands for the replacement.
// Returns the new row's ID.
//
// Step 16 of plans/assigned-wfh-plan.md. The handler (web
// layer) calls this from POST /admin/wfh/{id}/reassign.
//
// Constraints:
//   - original row must be origin='assigned' and status='approved'.
//   - replacement member must be active, not exempt, not on
//     leave, not WFH on the date (mirrors the picker's
//     candidate filter).
//
// The withdrawal and the replacement are written in one
// transaction: either the cap holds with the new member in place,
// or the original row is still approved. The recovery the old
// best-effort write relied on — the next settlement re-issues the
// picker — is no longer needed.
func (s *Service) AdminReassignWFH(ctx context.Context, originalRowID, replacementMemberID, actorUserID, actorName string) (string, error) {
	if !s.cfg.Enabled {
		return "", database.ErrWFHDisabled
	}

	// The settlement lock, like the picker's: the reassign withdraws
	// one row and inserts another for the same day, and the picker
	// running at the same time reads the on-site count and inserts
	// its own rows. Without the lock the two can each see room that
	// the other has taken, and the day ends up over the cap.
	s.settleMu.Lock()
	defer s.settleMu.Unlock()
	original, err := s.db.GetWFHRequestByID(ctx, originalRowID)
	if err != nil {
		return "", err
	}
	if original.Origin != "assigned" {
		return "", database.ErrWFHAssigned
	}
	if original.Status != database.WFHStatusApproved {
		return "", database.ErrWFHNotApproved
	}

	ok, err := s.adminReassignTargetOK(ctx, original.Date, original.MemberID, replacementMemberID)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errors.New("replacement member is not eligible (active, not on leave, not WFH on date, not exempt)")
	}

	// The withdrawal and the replacement are one decision: the cap
	// must not be short for a tick, and the admin must not be told
	// the reassign failed when it half-succeeded. The transaction
	// rolls both back together.
	settledAt := time.Now().UTC()
	if err := s.db.ReassignAssignedWFH(ctx, originalRowID, replacementMemberID,
		actorUserID, original.Date, settledAt); err != nil {
		return "", err
	}

	s.adminReassignNotify(ctx, originalRowID, original, replacementMemberID, original.Date, actorName)
	return s.adminReassignResultID(ctx, replacementMemberID, original.Date), nil
}

// adminReassignTargetOK returns true when replacementMemberID
// is in the eligible-target set for date. The picker-style
// filter (active, not exempt, not on leave, not WFH on date,
// not the requester) is applied via EligibleSwapTargets.
// Extracted from AdminReassignWFH to keep the orchestrator
// under the cyclomatic-complexity budget.
func (s *Service) adminReassignTargetOK(ctx context.Context, date, requesterID, replacementMemberID string) (bool, error) {
	targets, err := s.EligibleSwapTargets(ctx, date, requesterID)
	if err != nil {
		return false, err
	}
	for i := range targets {
		if targets[i].ID == replacementMemberID {
			return true, nil
		}
	}
	return false, nil
}

// adminReassignNotify fires the WFHStateChanged events for
// both the original (withdrawn) and replacement (approved)
// rows. nil-safe — the notifier can be nil in tests.
func (s *Service) adminReassignNotify(ctx context.Context, originalRowID string, original *database.WFHRequest, replacementMemberID, date, actorName string) {
	notifier := s.currentNotifier()
	if notifier == nil {
		return
	}
	notifier.WFHStateChanged(ctx, notify.WFHEvent{
		RequestID:  originalRowID,
		MemberID:   original.MemberID,
		MemberName: s.resolveMemberName(ctx, original.MemberID),
		Date:       date,
		OldStatus:  database.WFHStatusApproved,
		NewStatus:  database.WFHStatusWithdrawn,
		ActorName:  actorName,
	})
	replacementReq, _ := s.db.GetWFHRequestByMemberAndDate(ctx, replacementMemberID, date)
	if replacementReq != nil {
		notifier.WFHStateChanged(ctx, notify.WFHEvent{
			RequestID:  replacementReq.ID,
			MemberID:   replacementMemberID,
			MemberName: s.resolveMemberName(ctx, replacementMemberID),
			Date:       date,
			OldStatus:  "",
			NewStatus:  database.WFHStatusApproved,
			ActorName:  actorName,
		})
	}
}

// adminReassignResultID returns the just-inserted replacement
// row ID, or "" if the lookup failed. Best-effort: the reassign
// itself already happened, and the ID is only for the caller.
func (s *Service) adminReassignResultID(ctx context.Context, replacementMemberID, date string) string {
	replacementReq, _ := s.db.GetWFHRequestByMemberAndDate(ctx, replacementMemberID, date)
	if replacementReq == nil {
		return ""
	}
	return replacementReq.ID
}

// maxAdminRangeDays is the longest span an admin may set in one go.
// A typo in the "from" field must not create a year of rows. It is
// the same horizon the codebase uses for a member's own requests, but
// it is a constant of its own: the admin path is not bound by
// WFH_REQUEST_HORIZON_DAYS, which is the member's submission rule.
const maxAdminRangeDays = 90

// SetWFHForDate records that memberID worked from home on date. The
// row may not exist yet, or it may exist in any state: a withdrawn
// or denied row is resurrected to approved, keeping its recurring
// flag and recording the admin who set it.
//
// Two consequences of the override:
//
//   - The set BYPASSES the per-member quota (WFH_MAX_DAYS_PER_PERIOD)
//     and the daily capacity floor (MinOnsiteCount). The admin is
//     taking responsibility for the action; the safety rails do not
//     block the override.
//
//   - The day IS still counted in the quota and the floor once
//     recorded. The row is approved, every downstream query (quota
//     counter, on-site count, ICS feed) sees it. This keeps the
//     dashboard math honest — if the set were excluded from the math,
//     the dashboard would still show the wrong state.
//
// The date may be in the past — the motivating case is a correction
// to what the system said — but a weekend or a holiday is refused:
// there is no working day to record.
func (s *Service) SetWFHForDate(ctx context.Context, memberID, date, actorUserID, actorName string) (database.WFHRequest, error) {
	if !s.cfg.Enabled {
		return database.WFHRequest{}, database.ErrWFHDisabled
	}
	if err := s.validateWFHSetDate(date); err != nil {
		return database.WFHRequest{}, err
	}
	if err := s.validateWFHMember(ctx, memberID); err != nil {
		return database.WFHRequest{}, err
	}
	req, oldStatus, err := s.setWFHOnDate(ctx, memberID, date, actorUserID)
	if err != nil {
		return database.WFHRequest{}, err
	}
	s.fireWFHStateChanged(ctx, req, oldStatus, database.WFHStatusApproved, actorName)
	return req, nil
}

// SetWFHForRange records that memberID worked from home on every
// working day between from and to, and returns the dates it set.
//
// The weekends and the holidays in the range are skipped: they are
// not working days, and a trip spans them. A day that is already
// WFH is skipped too — the admin asked for a day that is already
// WFH, so there is nothing to change.
//
// The range may not span more days than maxAdminRangeDays.
//
// The member gets ONE message for the whole range, not one per day: a
// five-day trip is one email, not five. The message names the first
// and the last day; the days in between are the working days inside
// the span, and the member's own WFH page lists them.
func (s *Service) SetWFHForRange(ctx context.Context, memberID, from, to, actorUserID, actorName string) ([]string, error) {
	if !s.cfg.Enabled {
		return nil, database.ErrWFHDisabled
	}
	if err := s.validateWFHMember(ctx, memberID); err != nil {
		return nil, err
	}
	fromTime, toTime, err := parseWFHRange(from, to)
	if err != nil {
		return nil, err
	}

	set := []string{}
	for d := fromTime; !d.After(toTime); d = d.AddDate(0, 0, 1) {
		if dates.IsWeekend(d) || s.db.IsHoliday(d) {
			continue
		}
		date := d.Format("2006-01-02")
		if _, _, err := s.setWFHOnDate(ctx, memberID, date, actorUserID); err != nil {
			if errors.Is(err, database.ErrWFHDuplicateRequest) {
				continue
			}
			return set, err
		}
		set = append(set, date)
	}
	if len(set) > 0 {
		s.fireWFHStateChangedForRange(ctx, memberID, set[0], set[len(set)-1], actorName)
	}
	return set, nil
}

// fireWFHStateChangedForRange notifies a range of WFH days with one
// message, the way a cover assignment does. The old status is left
// empty: the days in a range can each have had a different one, and
// the message is about the range, not about one row's history.
func (s *Service) fireWFHStateChangedForRange(ctx context.Context, memberID, from, to, actorName string) {
	notifier := s.currentNotifier()
	if notifier == nil {
		return
	}
	notifier.WFHStateChanged(ctx, notify.WFHEvent{
		MemberID:   memberID,
		MemberName: s.resolveMemberName(ctx, memberID),
		Date:       from,
		EndDate:    to,
		NewStatus:  database.WFHStatusApproved,
		ActorName:  actorName,
	})
}

// ClearWFHForDate withdraws the member's WFH on date. The row's
// audit trail keeps who withdrew it and when, and the withdrawal
// frees the quota slot.
//
// This is the admin's undo: it clears a dead row — withdrawn,
// denied, pending — and a picker-assigned one, whatever state the
// row is in. The ordinary withdraw refuses those.
func (s *Service) ClearWFHForDate(ctx context.Context, memberID, date, actorUserID, actorName string) (database.WFHRequest, error) {
	if !s.cfg.Enabled {
		return database.WFHRequest{}, database.ErrWFHDisabled
	}
	existing, err := s.db.GetWFHRequestByMemberAndDate(ctx, memberID, date)
	if err != nil {
		return database.WFHRequest{}, err
	}
	if err = s.db.ClearAdminWFHForDate(ctx, existing.ID, actorUserID); err != nil {
		return database.WFHRequest{}, err
	}
	req, err := s.db.GetWFHRequestByID(ctx, existing.ID)
	if err != nil {
		return database.WFHRequest{}, err
	}
	s.fireWFHStateChanged(ctx, *req, existing.Status, database.WFHStatusWithdrawn, actorName)
	return *req, nil
}

// setWFHOnDate writes the row for (member, date): it resurrects a row
// that exists in any state but approved, and inserts an approved,
// admin-marked row when there is none.
//
// A duplicate insert (two admins, the same date) is not an error:
// the service re-reads the row and takes it over.
// setWFHOnDate writes the row for (member, date) and returns it
// with the status the row had before (empty when there was no row).
//
// It does not notify: one day and a range of days notify differently,
// so the caller decides.
func (s *Service) setWFHOnDate(ctx context.Context, memberID, date, actorUserID string) (database.WFHRequest, string, error) {
	existing, err := s.db.GetWFHRequestByMemberAndDate(ctx, memberID, date)
	if err == nil {
		if existing.Status == database.WFHStatusApproved {
			return database.WFHRequest{}, "", database.ErrWFHDuplicateRequest
		}
		return s.resurrectWFH(ctx, existing, actorUserID)
	}
	if !errors.Is(err, database.ErrWFHNotFound) {
		return database.WFHRequest{}, "", err
	}

	id := uuid.NewString()
	if err = s.db.MarkAdminWFH(ctx, id, memberID, date, actorUserID); err != nil {
		if !errors.Is(err, database.ErrWFHDuplicateRequest) {
			return database.WFHRequest{}, "", err
		}
		// Another admin set the same day between our read and our
		// insert: re-read the row and take it over.
		row, readErr := s.db.GetWFHRequestByMemberAndDate(ctx, memberID, date)
		if readErr != nil {
			return database.WFHRequest{}, "", readErr
		}
		return s.resurrectWFH(ctx, row, actorUserID)
	}

	req, err := s.db.GetWFHRequestByID(ctx, id)
	if err != nil {
		return database.WFHRequest{}, "", err
	}
	return *req, "", nil
}

// resurrectWFH turns a row that is not approved into an approved,
// admin-marked row: the admin is recording reality, so the day
// becomes WFH again. The recurring flag is left alone — a recurring
// row stays a recurring row — but the origin becomes the member's
// own 'ad_hoc', so the day counts towards their quota.
//
// It returns the row with the status it had before, and does not
// notify: the caller decides.
func (s *Service) resurrectWFH(ctx context.Context, existing *database.WFHRequest, actorUserID string) (database.WFHRequest, string, error) {
	if err := s.db.SetAdminWFHForDate(ctx, existing.ID, actorUserID); err != nil {
		return database.WFHRequest{}, "", err
	}
	req, err := s.db.GetWFHRequestByID(ctx, existing.ID)
	if err != nil {
		return database.WFHRequest{}, "", err
	}
	return *req, existing.Status, nil
}

// validateWFHSetDate parses the date an admin sets and refuses the
// days that carry no work: a malformed date, a weekend and a
// holiday. A date in the past is allowed — correcting the record is
// the point of the admin path.
func (s *Service) validateWFHSetDate(date string) error {
	dateTime, err := time.Parse("2006-01-02", date)
	if err != nil {
		return database.ErrWFHInvalidDate
	}
	if dates.IsWeekend(dateTime) {
		return database.ErrWFHOnWeekend
	}
	if s.db.IsHoliday(dateTime) {
		return database.ErrWFHOnHoliday
	}
	return nil
}

// validateWFHMember ensures the target member exists before a row is
// written. A non-existent member id is the most common admin form
// misconfiguration (a deleted user still in the dropdown), so it
// surfaces as ErrWFHMemberNotFound rather than a generic DB error.
func (s *Service) validateWFHMember(ctx context.Context, memberID string) error {
	if _, err := s.db.GetMemberByID(ctx, memberID); err != nil {
		if errors.Is(err, database.ErrWFHMemberNotFound) || errors.Is(err, sql.ErrNoRows) {
			return database.ErrWFHMemberNotFound
		}
		return err
	}
	return nil
}

// parseWFHRange parses the bounds of an admin range and refuses a
// range that is malformed, reversed, or longer than the admin
// horizon.
func parseWFHRange(from, to string) (time.Time, time.Time, error) {
	fromTime, err := time.Parse("2006-01-02", from)
	if err != nil {
		return time.Time{}, time.Time{}, database.ErrWFHInvalidDate
	}
	toTime, err := time.Parse("2006-01-02", to)
	if err != nil {
		return time.Time{}, time.Time{}, database.ErrWFHInvalidDate
	}
	if toTime.Before(fromTime) {
		return time.Time{}, time.Time{}, database.ErrWFHInvalidDate
	}
	if int(toTime.Sub(fromTime).Hours()/dates.HoursPerDay)+1 > maxAdminRangeDays {
		return time.Time{}, time.Time{}, database.ErrWFHDateTooFar
	}
	return fromTime, toTime, nil
}

// reportTodayValidate returns today's date string after the feature-
// enabled and working-day gates pass. Pulled out of ReportToday so the
// orchestration function stays below the cyclop budget; the policy
// sequence (feature on → valid date → working day) is short enough
// that one helper covers it.
func (s *Service) reportTodayValidate(_ context.Context) (string, error) {
	today := dates.Today().Format("2006-01-02")
	wfhDate, err := time.Parse("2006-01-02", today)
	if err != nil {
		return "", database.ErrWFHInvalidDate
	}
	// The weekend first, for the same reason as everywhere else: the
	// holiday checker answers true for weekends too, so a Saturday
	// was refused as a holiday.
	if dates.IsWeekend(wfhDate) {
		return "", database.ErrWFHOnWeekend
	}
	if s.db.IsHoliday(wfhDate) {
		return "", database.ErrWFHOnHoliday
	}
	return today, nil
}

// reportTodayReRead fetches the row after settleDate commits its
// final status. A transient read failure here is non-fatal: the row
// was settled (the scheduler tick would have done the same thing),
// so we return the pre-read value and let the next caller pick up
// the post-settle state. Pulled out of ReportToday to keep its
// cyclomatic complexity below the limit.
func (s *Service) reportTodayReRead(ctx context.Context, pending *database.WFHRequest) (database.WFHRequest, error) {
	settled, err := s.db.GetWFHRequestByID(ctx, pending.ID)
	if err != nil {
		// The settle has already persisted; a fresh read by the
		// caller will surface the post-settle state. Returning the
		// pre-read row avoids a 500 for what is effectively a
		// caching miss.
		return *pending, nil //nolint:nilerr // deliberate: pre-read row is valid; caller will see post-settle state on next refresh
	}
	return *settled, nil
}

// settleDate settles all pending requests for a single date.
//
// The settlement of a date is one decision: the free slots are read
// once and the verdicts are written against that reading. Two
// settlements of the same date at the same time would both read the
// same free count — neither had written yet — and each approve its
// own request, so the team would be further from the on-site floor
// than the rule allows. The lock makes the read and the writes one
// step.
//
// The verdicts are returned, not told: the notification writes to the
// outbox, and holding the lock across those writes keeps the single
// SQLite writer busy for the whole batch.
func (s *Service) settleDate(ctx context.Context, date string, pending []database.WFHRequest) ([]settlementEvent, error) {
	s.settleMu.Lock()
	defer s.settleMu.Unlock()

	cohort, err := s.NewCohort(ctx, date)
	if err != nil {
		return nil, err
	}
	if cohort.PoolSize() == 0 {
		return nil, nil
	}

	// The free slots and the number of approved rows the date may
	// carry in total.
	availableSlots, maxApproved := s.settlementBounds(cohort)

	// Sort pending requests by priority: fewest period-days used → earliest created_at.
	prioritized, err := s.prioritisePending(ctx, date, pending)
	if err != nil {
		return nil, err
	}

	// Only requests that are still pending get a verdict. The list was
	// read before the lock was taken — another settlement, or an
	// admin, may have decided one of them already. Deciding it again
	// would overwrite the first verdict and tell the member twice.
	stillPending, err := s.db.GetWFHRequestsByDateAndStatus(ctx, date, database.WFHStatusPending)
	if err != nil {
		return nil, err
	}
	pendingIDs := make(map[string]bool, len(stillPending))
	for i := range stillPending {
		pendingIDs[stillPending[i].ID] = true
	}

	// Approve up to availableSlots; deny the rest. Denials land with
	// a human-readable reason so the user is told why their request
	// was rejected (the row carries the reason to the WFH list page,
	// the admin manage page, and the email notification — no more
	// silent "Denied" tags).
	events, err := s.writeSettlementVerdicts(ctx, date, prioritized, pendingIDs, cohort.OnLeave, availableSlots, maxApproved,
		denialReason(s.MinOnsiteCount(cohort.PoolSize()), cohort.PoolAway()))
	if err != nil {
		return nil, err
	}
	return events, nil
}

// settlementBounds returns the free slots for the date and the number
// of approved WFH rows the date may carry in total.
//
// The free slots are what this settlement may hand out: the pool of
// members who could be in the office (the active members minus the
// ones who never come on site) minus the pool members who are already
// away (any leave row plus any approved WFH) minus the on-site floor.
// The floor is computed against the same pool, so the two numbers
// count the same people.
//
// Recurring-WFH occurrences are materialized as approved rows too, so
// they are counted here as well.
//
// The total is the guard the database applies. The verdict is written
// with a WHERE clause that counts the rows already approved for the
// date, so the decision belongs to the database and not to one
// process's memory: the CLI settles in another process, and two
// processes must not both take the last slot.
func (s *Service) settlementBounds(cohort *Cohort) (availableSlots, maxApproved int) {
	pool := cohort.PoolSize()
	minOnsite := s.MinOnsiteCount(pool)
	availableSlots = max(pool-cohort.PoolAway()-minOnsite, 0)
	maxApproved = availableSlots + len(cohort.ApprovedWFH)
	return availableSlots, maxApproved
}

// settlementEvent is a verdict the settlement decided, waiting to be
// told.
type settlementEvent struct {
	request   database.WFHRequest
	oldStatus string
	newStatus string
	reason    string
	actorName string
}

// sqlExecer is the write side the settlement's verdicts go through:
// the transaction that carries one date's verdicts, or the database
// itself when a caller writes a single verdict on its own.
type sqlExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// writeSettlementVerdicts writes the verdicts of one settlement as
// one transaction: approve up to availableSlots, deny the rest.
//
// The verdicts of a date are one decision, so they land together: a
// failure in the middle rolls the whole date back instead of leaving
// it half-settled. The transaction is committed before the members
// are told, so an approved row is never left un-notified.
//
// A request that is no longer pending — decided while this settlement
// was waiting — keeps the verdict it has.
//
// A request whose member is away that day (on leave) is denied with
// its own reason: they would be on leave and working from home at the
// same time, and the quota day would be spent on a day they were
// never going to be in the office. The capacity math cannot catch it
// — the member already consumes a slot, so approving their request
// looks like there is room.
//
// The verdicts are returned, not told: the caller tells them once the
// settlement lock is released.
func (s *Service) writeSettlementVerdicts(
	ctx context.Context,
	date string,
	prioritized []database.WFHRequest,
	pendingIDs map[string]bool,
	onLeave map[string]struct{},
	availableSlots int,
	maxApproved int,
	reason string,
) ([]settlementEvent, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	events := s.writeVerdicts(ctx, tx, date, prioritized, pendingIDs, onLeave, availableSlots, maxApproved, reason)
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return events, nil
}

// writeVerdicts writes the verdicts through the given executor. The
// caller owns the transaction.
func (s *Service) writeVerdicts(
	ctx context.Context,
	exec sqlExecer,
	date string,
	prioritized []database.WFHRequest,
	pendingIDs map[string]bool,
	onLeave map[string]struct{},
	availableSlots int,
	maxApproved int,
	reason string,
) []settlementEvent {
	var events []settlementEvent

	// approved counts the slots this settlement hands out. It counts
	// only the requests it actually approves, so a request that was
	// decided elsewhere — or whose write failed — does not use up a
	// slot.
	approved := 0
	for i := range prioritized {
		if !pendingIDs[prioritized[i].ID] {
			// Already decided while this settlement was waiting.
			continue
		}
		event, tookSlot, err := s.decideRequest(ctx, exec, date, prioritized[i], onLeave, approved, availableSlots, maxApproved, reason)
		if err != nil {
			// A write that failed for this request alone does not
			// cost the next request its slot: the request stays
			// pending and the next tick decides it.
			slog.Error("WFH: settlement write failed",
				"date", date, "request_id", prioritized[i].ID, "error", err)
			continue
		}
		if event != nil {
			events = append(events, *event)
		}
		if tookSlot {
			approved++
		}
	}
	return events
}

// decideRequest writes the verdict for one pending request and reports
// the event it produced and whether it took a free slot.
//
// A write that fails is the caller's problem: the request stays
// pending and the next tick decides it, so the free slot it was
// holding is not spent.
func (s *Service) decideRequest(
	ctx context.Context,
	exec sqlExecer,
	date string,
	req database.WFHRequest,
	onLeave map[string]struct{},
	approved, availableSlots, maxApproved int,
	reason string,
) (*settlementEvent, bool, error) {
	if _, away := onLeave[req.MemberID]; away {
		event, denied, err := s.denyLeaveConflict(ctx, exec, req)
		if err != nil {
			return nil, false, err
		}
		if !denied {
			return nil, false, nil
		}
		return event, false, nil
	}

	if approved >= availableSlots {
		denied, err := s.denySettlementVerdict(ctx, exec, req.ID, reason)
		if err != nil {
			return nil, false, err
		}
		if !denied {
			return nil, false, nil
		}
		return &settlementEvent{
			request:   req,
			oldStatus: database.WFHStatusPending,
			newStatus: database.WFHStatusDenied,
			reason:    reason,
			actorName: "system",
		}, false, nil
	}

	ok, err := s.approveSettlementVerdict(ctx, exec, req.ID, date, maxApproved)
	if err != nil {
		return nil, false, err
	}
	if !ok {
		// The row was decided elsewhere, or the date has no room
		// left: the next settlement decides it.
		return nil, false, nil
	}
	return &settlementEvent{
		request:   req,
		oldStatus: database.WFHStatusPending,
		newStatus: database.WFHStatusApproved,
		actorName: "system",
	}, true, nil
}

// denyLeaveConflict denies a pending request whose member is away that
// day (on leave). The request never becomes a WFH day, so the quota
// day is not spent. Returns the event when the denial was written —
// the row may have been decided elsewhere in the meantime.
func (s *Service) denyLeaveConflict(ctx context.Context, exec sqlExecer, req database.WFHRequest) (*settlementEvent, bool, error) {
	denied, err := s.denySettlementVerdict(ctx, exec, req.ID, leaveConflictDenialReason)
	if err != nil {
		return nil, false, err
	}
	if !denied {
		return nil, false, nil
	}
	return &settlementEvent{
		request:   req,
		oldStatus: database.WFHStatusPending,
		newStatus: database.WFHStatusDenied,
		reason:    leaveConflictDenialReason,
		actorName: "system",
	}, true, nil
}

// approveSettlementVerdict writes the approval if the row is still
// pending and the date has room for another WFH row.
//
// The count of the approved rows for the date is part of the WHERE
// clause, so the database makes the decision: two processes settling
// the same date cannot both take the last slot. Returns false when the
// row was decided elsewhere or the date is full — the row keeps the
// verdict it has.
func (s *Service) approveSettlementVerdict(ctx context.Context, exec sqlExecer, id, date string, maxApproved int) (bool, error) {
	const query = `UPDATE wfh_requests
		SET status = 'approved', settled_at = ?
		WHERE id = ?
		  AND status = 'pending'
		  AND (SELECT COUNT(*) FROM wfh_requests
		       WHERE julianday(date) = julianday(?) AND status = 'approved') < ?`

	result, err := exec.ExecContext(ctx, query, time.Now().UTC(), id, date, maxApproved)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

// denySettlementVerdict writes the denial if the row is still pending.
// A row that was decided elsewhere keeps the verdict it has: the
// denial must not overwrite an approval another process wrote.
func (s *Service) denySettlementVerdict(ctx context.Context, exec sqlExecer, id, reason string) (bool, error) {
	const query = `UPDATE wfh_requests
		SET status = 'denied', settled_at = ?, denial_reason = ?
		WHERE id = ? AND status = 'pending'`

	var reasonValue any
	if reason != "" {
		reasonValue = reason
	}

	result, err := exec.ExecContext(ctx, query, time.Now().UTC(), reasonValue, id)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

// fireSettlementEvents tells the members about the verdicts the
// settlement decided.
//
// The events are fired after the settlement lock is released: the
// notification writes to the outbox, and every contended statement
// inside the lock waits — so the member's "I'm WFH today" button
// queues behind the whole batch.
func (s *Service) fireSettlementEvents(ctx context.Context, events []settlementEvent) {
	for i := range events {
		event := &events[i]
		s.fireWFHStateChangedInternal(ctx, event.request, event.oldStatus, event.newStatus, event.actorName, event.reason)
	}
}

// denialReason returns a human-readable explanation for a request
// being denied at settlement. The wording is generic enough to be
// useful regardless of the specific floor value, and the user can
// always re-read the help page for the floor math. The reason is
// stored in wfh_requests.denial_reason and shown on the WFH list
// page, the admin manage page, and the email notification.
func denialReason(minOnsite, slotsUsed int) string {
	// The settlement loop denies a request only when approving it
	// would drop on-site count below the floor. The wording is
	// the same regardless of which day or which floor, so the user
	// gets a clear, consistent message.
	return fmt.Sprintf(
		"On-site coverage would drop below the minimum (%d on-site required). %d members are already unavailable; approving more would leave the team under the floor.",
		minOnsite, slotsUsed,
	)
}

// fireWFHStateChanged invokes the wired notifier (if any) with the
// new WFH state. nil notifier is a no-op.
func (s *Service) fireWFHStateChanged(ctx context.Context, req database.WFHRequest, oldStatus, newStatus, actorName string) {
	s.fireWFHStateChangedInternal(ctx, req, oldStatus, newStatus, actorName, "")
}

// fireWFHStateChangedWithReason is the denial-path variant. The
// reason lands in the email template (and the on-disk
// wfh_requests.denial_reason column) so the user is told why
// their request was rejected instead of seeing a bare "Denied"
// status.
func (s *Service) fireWFHStateChangedWithReason(ctx context.Context, req database.WFHRequest, oldStatus, newStatus, reason, actorName string) {
	s.fireWFHStateChangedInternal(ctx, req, oldStatus, newStatus, actorName, reason)
}

// fireWFHStateChangedInternal invokes the wired notifier (if any)
// with the new WFH state. nil notifier is a no-op. The reason
// field is empty for non-denial transitions and populated for
// denials so the email template can surface it.
func (s *Service) fireWFHStateChangedInternal(ctx context.Context, req database.WFHRequest, oldStatus, newStatus, actorName, reason string) {
	notifier := s.currentNotifier()
	if notifier == nil {
		return
	}
	notifier.WFHStateChanged(ctx, notify.WFHEvent{
		RequestID:  req.ID,
		MemberID:   req.MemberID,
		MemberName: s.resolveMemberName(ctx, req.MemberID),
		Date:       req.Date,
		OldStatus:  oldStatus,
		NewStatus:  newStatus,
		ActorName:  actorName,
		Reason:     reason,
	})
}

// resolveMemberName looks up a member's display name for the
// notification. Returns "" if the member is not found; the notifier
// itself skips recipients with empty addresses but a missing name
// is non-fatal.
func (s *Service) resolveMemberName(ctx context.Context, memberID string) string {
	if memberID == "" {
		return ""
	}
	m, err := s.db.GetMemberByID(ctx, memberID)
	if err != nil || m == nil {
		return ""
	}
	return m.Name
}

// ResolveMemberName is the public wrapper for resolveMemberName,
// exposed so the swap inbox (web layer) can attach the
// requester's display name to each pending swap without
// duplicating the GetMemberByID lookup. Used in step 14 of
// plans/assigned-wfh-plan.md.
func (s *Service) ResolveMemberName(ctx context.Context, memberID string) string {
	return s.resolveMemberName(ctx, memberID)
}

// EligibleSwapTargets returns the active members who could
// swap onto this date: not the requester, not on leave, not
// WFH today, not exempt. Mirrors the picker's candidate
// filter (Phase 2 / step 7) so the dropdown contains the
// same set the picker would have picked from.
//
// Used by the swap form (step 14) to populate the
// target_member_id select. Exposed as a public service
// method so the web layer doesn't have to re-implement the
// picker's eligibility rules.
func (s *Service) EligibleSwapTargets(ctx context.Context, dateStr, requesterID string) ([]database.TeamMember, error) {
	cohort, err := s.NewCohort(ctx, dateStr)
	if err != nil {
		return nil, err
	}
	return cohort.EligibleSwapTargets(requesterID), nil
}

// MinOnsiteCount computes the minimum on-site count from config.
// It is the larger of MinOnsiteAbsolute and the percentage of the
// on-site-eligible pool rounded up — the same formula settleDate
// uses to decide available WFH slots. The pool is the number of
// members who could be in the office (the active members minus the
// ones who never come on site), so the floor is a floor on the
// people who can actually be in the room.
//
// Exposed so the schedule matrix can flag days that have hit the WFH
// floor.
func (s *Service) MinOnsiteCount(pool int) int {
	return s.cfg.minOnsiteCount(pool)
}

type pendingWithUsage struct {
	req      database.WFHRequest
	usedDays int
}

// prioritisePending sorts pending requests by (usedDays ASC, createdAt ASC).
// usedDays comes from the period's existing wfh_requests count; recurring
// occurrences are already in that count as approved rows.
func (s *Service) prioritisePending(ctx context.Context, date string, pending []database.WFHRequest) ([]database.WFHRequest, error) {
	wfhDate, err := time.Parse("2006-01-02", date)
	if err != nil {
		return nil, err
	}
	start, end, err := s.ComputePeriodBounds(wfhDate)
	if err != nil {
		return nil, err
	}
	startStr := start.Format("2006-01-02")
	endStr := end.Format("2006-01-02")

	items := make([]pendingWithUsage, 0, len(pending))
	// One query for the whole team: the sort needs each member's
	// used-day count, and asking per request was one query per
	// pending request.
	usedByMember, err := s.db.CountVoluntaryWFHDaysByMemberInPeriod(ctx, startStr, endStr)
	if err != nil {
		return nil, err
	}
	for i := range pending {
		items = append(items, pendingWithUsage{req: pending[i], usedDays: usedByMember[pending[i].MemberID]})
	}

	sort.SliceStable(items, func(i, j int) bool {
		if items[i].usedDays != items[j].usedDays {
			return items[i].usedDays < items[j].usedDays
		}
		return items[i].req.CreatedAt.Before(items[j].req.CreatedAt)
	})

	result := make([]database.WFHRequest, len(items))
	for i := range items {
		result[i] = items[i].req
	}
	return result, nil
}
