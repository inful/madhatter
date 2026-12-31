package web

import (
	"context"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/calendar"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/envutil"
	"github.com/inful/madhatter/internal/notify"
	"github.com/inful/madhatter/internal/ratelimit"
	"github.com/inful/madhatter/internal/rota"
	"github.com/inful/madhatter/internal/significantdates"
	"github.com/inful/madhatter/internal/wfh"
)

const (
	weekDaysCount               = 10
	weekDaysOffset              = 4
	schedulePrealloc            = 5
	weekDaysInWeek              = 7
	defaultHolidayLookaheadDays = 30
	maxStringLength             = 255
	dictKeyValuePairs           = 2
	schemeHTTPS                 = "https"

	// defaultAuthRateLimit is the bucket capacity for the OAuth
	// login route. 10 requests per minute per IP is enough for
	// normal use (a person clicking the wrong button, refreshing)
	// and tight enough that brute-forcing a code or token would take
	// years.
	defaultAuthRateLimit  = 10
	defaultAuthRateRefill = 10.0 / 60.0 // 10 tokens / 60s ≈ 0.1667 tokens/s
)

type Handler struct {
	db             *database.DB
	maintenance    *rota.ScheduleMaintenance
	tmpl           *pageTemplates
	router         *chi.Mux
	authManager    *auth.AuthManager
	authMiddleware *auth.Middleware
	holidayChecker func(time.Time) bool
	holidayLookup  calendar.HolidayLookup
	development    bool
	wfhService     *wfh.Service
	notifier       notify.Notifier

	// significantDates owns the workplace dates people must not miss.
	// nil = there are none: the pages render without the block and
	// the calendar feed without the events.
	significantDates *significantdates.Service

	// Per-IP rate limiter used by the OAuth login route. Defaults
	// to 10 requests per minute per IP; tests can swap a smaller
	// bucket in via SetRateLimiters to exercise the 429 path.
	authRateLimiter *ratelimit.Limiter

	// The bucket for the public calendar feeds, keyed on the
	// subscription token. The server passes its own so the web
	// feeds and the API feed share one bucket per token.
	feedLimiter *ratelimit.Limiter

	// Unsubscribe plumbing. The secret is shared with the renderer
	// and the email channel via unsubscribeURLFn so URLs minted
	// for the email body and the List-Unsubscribe header come from
	// the same key. publicBaseURL is the externally-visible origin
	// (e.g. https://rota.example.com); when empty, unsubscribe
	// URLs are suppressed in templates.
	unsubscribeSecret string
	publicBaseURL     string
	unsubscribeURLFn  func(memberID string) string

	// Fun-effects toggles. Resolved once at construction from the
	// CONFETTI_ENABLED / SNOW_ENABLED / LEAVES_ENABLED /
	// BIRTHDAY_CONFETTI_ENABLED / FIREWORKS_ENABLED env vars (default
	// true) so a per-request read isn't needed. The dashboard
	// template renders these into the FunEffectsConfetti /
	// FunEffectsSnow / FunEffectsLeaves / FunEffectsBirthday /
	// FunEffectsFireworks data map values, which the
	// dashboard_scripts block turns into a hidden <div>
	// attribute that fun-effects.js reads. The three seasonal
	// markers below follow the same rule.
	confettiEnabled         bool
	snowEnabled             bool
	leavesEnabled           bool
	birthdayConfettiEnabled bool
	fireworksEnabled        bool

	// The three calendar-only seasonal markers: the vernal equinox,
	// the summer solstice and the winter solstice. Same house rule as
	// the switches above — one env var per effect, default on, read
	// once at construction.
	vernalEquinoxEnabled  bool
	summerSolsticeEnabled bool
	winterSolsticeEnabled bool

	// leavePlanningMonths is how far ahead leave may be proposed.
	// Resolved at construction from LEAVE_PLANNING_MONTHS; zero
	// means the default horizon.
	leavePlanningMonths int
}

type presenceDay struct {
	DateISO          string
	DateDisplay      string
	IsToday          bool
	Assigned         *database.TeamMember
	AssignedSwapped  bool
	AssignedSwapInfo string
	// Uncovered is true when the day has a rota assignment but
	// nobody can serve it: the member it names is on leave and no
	// cover was found. The rota still shows them, so the dashboard
	// has to say the day is uncovered rather than present an absent
	// member as the person on call.
	Uncovered bool
	Present   []database.TeamMember
	WFH       []database.TeamMember
	Away      []presenceLeave
	// AdminMarkedMemberIDs is the set of member IDs whose WFH today
	// was recorded by an admin via /admin/wfh/set (the override
	// path), as opposed to a self-requested WFH. The schedule matrix
	// uses this to render admin-marked cells in the purple-blue
	// chip color, distinct from the user-requested WFH color.
	AdminMarkedMemberIDs map[string]struct{}
}

type presenceLeave struct {
	Member    database.TeamMember
	LeaveType string // empty for plain leave; "conference" for conference leave
}

type scheduleMatrix struct {
	Days []scheduleMatrixDay
	Rows []scheduleMatrixRow
}

type scheduleMatrixDay struct {
	DateISO     string
	DateDisplay string
	IsToday     bool
	// Uncovered is true when nobody is covering that day.
	Uncovered   bool
	AtWorkCount int
	WFHCount    int
	LeaveCount  int
	// AtWFHFloor is true when the day's at-work count has reached
	// the WFH minimum-onsite floor (the larger of MinOnsiteAbsolute
	// and the percentage of active members, rounded up). When set,
	// the column is at-capacity for additional WFH — the WFH icon
	// in the column header is rendered in an orange tone to flag
	// it visually.
	AtWFHFloor bool
	// FullTeamOnSite is true when the day has zero WFH and zero
	// leave rows AND at least one on-site row — i.e. everyone the
	// matrix tracks is physically in the office. The dashboard
	// surfaces a celebratory badge in the column header and a
	// banner at the top of the page when this is true for today.
	FullTeamOnSite bool
}

type scheduleMatrixRow struct {
	Member database.TeamMember
	Cells  []scheduleMatrixCell
}

type scheduleMatrixCell struct {
	Status    string
	Label     string
	Assigned  bool
	Swapped   bool
	SwapInfo  string
	IsToday   bool
	DateISO   string
	DateLabel string
	// LeaveType is the leave_records.leave_type value when Status is
	// "away". Empty when the member is not on leave. The template
	// uses it to pick the per-cell icon and tag color so conference
	// leaves are visually distinct from plain leave.
	LeaveType string
	// IsAdminMarkedWFH is true when the cell is WFH and the row's
	// WFH for this date was recorded by an admin via /admin/wfh/set.
	// The template uses it to swap the chip's Bulma class from
	// is-info (blue) to is-link (purple-blue).
	IsAdminMarkedWFH bool
}

// HandlerConfig is the wired-dependency bundle NewHandlerConfig
// consumes. Fields are optional except DB, AuthManager, and
// AuthMiddleware; the constructor defaults the rest (rate limiter,
// authRateRefill, no-op notifier) so the most common shape —
// `NewHandlerConfig(HandlerConfig{DB: db, AuthManager: am, AuthMiddleware: mw})`
// is enough to get a fully-routable Handler in tests.
//
// This is the additive counterpart to NewHandler (kept for
// back-compat until every caller migrates). After cut-over,
// late-bound setters on *Handler can be deleted; today they
// coexist.
type HandlerConfig struct {
	DB             *database.DB
	AuthManager    *auth.AuthManager
	AuthMiddleware *auth.Middleware

	Development    bool
	HolidayChecker func(time.Time) bool

	// HolidayLookup powers per-day presence snapshots in the
	// calendar/ical package. nil = every date is non-holiday.
	HolidayLookup calendar.HolidayLookup

	// Notifier is the dispatcher handlers reach via notifierOrNil.
	// nil is replaced with a no-op adapter so handlers can
	// unconditionally dispatch without nil checks at every callsite.
	Notifier notify.Notifier

	// WFHService powers the WFH/web flow (request, withdraw,
	// approve). nil = the WFH routes return 503 / unsupported.
	WFHService *wfh.Service

	// SignificantDatesService powers the significant dates: the
	// workplace dates people must not miss, shown on the dashboard,
	// the leave form, the leave requests list and the calendar feed.
	// nil = there are no significant dates.
	SignificantDatesService *significantdates.Service

	// Maintenance is the rota engine the server already holds. The
	// web UI and the API must share one: the engine keeps the cover
	// rotation's cursor, and two engines would let a web approval
	// and an API edit walk the same leave set at once. nil = the
	// handler builds its own.
	Maintenance *rota.ScheduleMaintenance

	// UnsubscribeSecret is the HMAC key used to sign and verify
	// per-recipient one-click unsubscribe tokens. Empty disables
	// the unsubscribe feature (the URL factory stays nil).
	UnsubscribeSecret string

	// PublicBaseURL is the externally-visible origin (scheme + host)
	// used to build absolute unsubscribe URLs in email bodies and
	// List-Unsubscribe headers. Empty disables even when a secret
	// is set.
	PublicBaseURL string

	// LeavePlanningMonths is how far ahead leave may be proposed.
	// Zero means "read LEAVE_PLANNING_MONTHS (default 12)".
	LeavePlanningMonths int

	// FeedLimiter is the bucket for the public calendar feeds. The
	// server passes its own, so the web feeds and the API feed share
	// one bucket per subscription token: a subscriber that polls both
	// gets one allowance, not two. nil = the handler builds its own.
	FeedLimiter *ratelimit.Limiter
}

// NewHandlerConfig builds a Handler from a wired dependency bundle.
// See HandlerConfig for field semantics. Use this in new code; the
// positional NewHandler is the back-compat shape and will be
// deleted once all callers migrate (tracked by a follow-up
// commit).
// applyConfig applies the parts of the configuration the handler
// constructor cannot take: the server's own rota engine, the
// notifier and the holiday lookup.
func (h *Handler) applyConfig(cfg HandlerConfig) {
	if cfg.Maintenance != nil {
		// The server's own rota engine: one cursor, one lock, shared
		// by the web UI and the API.
		h.maintenance = cfg.Maintenance
		if cfg.HolidayChecker != nil {
			h.maintenance.SetHolidayChecker(cfg.HolidayChecker)
		}
	}
	if cfg.Notifier != nil {
		h.notifier = cfg.Notifier
	} else {
		// Default to a no-op adapter so handlers can dispatch
		// unconditionally without nil checks at every call site.
		h.notifier = notifyNoop{}
	}
	if cfg.HolidayLookup != nil {
		h.holidayLookup = cfg.HolidayLookup
	}
}

func NewHandlerConfig(cfg HandlerConfig) (*Handler, error) {
	h, err := NewHandler(
		cfg.DB,
		cfg.AuthManager,
		cfg.AuthMiddleware,
		cfg.Development,
		cfg.HolidayChecker,
	)
	if err != nil {
		return nil, err
	}
	h.applyConfig(cfg)
	if cfg.WFHService != nil {
		h.wfhService = cfg.WFHService
	}
	if cfg.SignificantDatesService != nil {
		h.significantDates = cfg.SignificantDatesService
	}
	if cfg.FeedLimiter != nil {
		h.feedLimiter = cfg.FeedLimiter
	}
	if cfg.LeavePlanningMonths > 0 {
		h.leavePlanningMonths = cfg.LeavePlanningMonths
	} else {
		h.leavePlanningMonths = LeavePlanningHorizonMonths()
	}
	switch {
	case cfg.UnsubscribeSecret != "" && cfg.PublicBaseURL != "":
		// Build the URL factory once at construction; this is
		// the same wiring SetUnsubscribeSecret / SetPublicBaseURL
		// performed in sequence.
		h.unsubscribeSecret = cfg.UnsubscribeSecret
		h.publicBaseURL = cfg.PublicBaseURL
		h.unsubscribeURLFn = notify.UnsubscribeURLFactory(cfg.PublicBaseURL, cfg.UnsubscribeSecret)
	case cfg.UnsubscribeSecret != "":
		// Secret without base URL: keep the secret so callers that
		// set the base URL later can compose a factory, but skip
		// building the factory (it would be against a placeholder
		// origin and produce broken links).
		h.unsubscribeSecret = cfg.UnsubscribeSecret
	case cfg.PublicBaseURL != "":
		// Base URL without secret: same logic in the other axis.
		h.publicBaseURL = cfg.PublicBaseURL
	}
	return h, nil
}

func NewHandler(db *database.DB, authManager *auth.AuthManager, authMiddleware *auth.Middleware, development bool, holidayChecker func(time.Time) bool) (*Handler, error) {
	// Parse templates.
	tmpl, err := parseTemplates()
	if err != nil {
		return nil, err
	}

	router := chi.NewRouter()
	// Apply defensive HTTP headers to every response. Mounted first
	// so it covers auth routes, the API mount, and the static asset
	// handlers alike.
	router.Use(securityHeadersMiddleware)
	// CSRF protection (security review finding #3). The middleware
	// enforces a double-submit-cookie pattern by default
	// (CSRF_ENABLED=true); set CSRF_ENABLED=false to opt out —
	// used by the e2e harness and dev-mode flows that POST
	// directly without the cookie. Every form template has the
	// csrf_token hidden field wired via the csrfToken template
	// helper.
	router.Use(csrfMiddleware)
	// Vendored third-party assets (HTMX, Bulma, FontAwesome). Local
	// URLs let the strict CSP keep default-src 'self' without
	// exception; see internal/web/static.go and security_headers.go.
	router.Handle("/static/*", staticHandler())
	maintenance := rota.NewScheduleMaintenance(db)
	if holidayChecker != nil {
		maintenance.SetHolidayChecker(holidayChecker)
	}

	h := &Handler{
		db:                      db,
		maintenance:             maintenance,
		tmpl:                    tmpl,
		router:                  router,
		authManager:             authManager,
		authMiddleware:          authMiddleware,
		holidayChecker:          holidayChecker,
		development:             development,
		authRateLimiter:         ratelimit.New(defaultAuthRateLimit, defaultAuthRateRefill),
		feedLimiter:             ratelimit.New(calendarFeedRateBurst, calendarFeedRatePerSecond),
		confettiEnabled:         envutil.Bool("CONFETTI_ENABLED", true),
		snowEnabled:             envutil.Bool("SNOW_ENABLED", true),
		leavesEnabled:           envutil.Bool("LEAVES_ENABLED", true),
		birthdayConfettiEnabled: envutil.Bool("BIRTHDAY_CONFETTI_ENABLED", true),
		fireworksEnabled:        envutil.Bool("FIREWORKS_ENABLED", true),
		vernalEquinoxEnabled:    envutil.Bool("VERNAL_EQUINOX_ENABLED", true),
		summerSolsticeEnabled:   envutil.Bool("SUMMER_SOLSTICE_ENABLED", true),
		winterSolsticeEnabled:   envutil.Bool("WINTER_SOLSTICE_ENABLED", true),
	}

	// The rota engine's cover event goes to the handler's notifier.
	// The handler resolves its notifier when the event fires, so a
	// notifier installed after this point (the config constructor
	// does that) is the one that receives it.
	h.maintenance.SetNotifier(h)

	h.registerRoutes()

	// Register development-specific routes if in development mode.
	if development {
		h.registerDevelopmentRoutes()
	}

	return h, nil
}

// notifierOrNil returns the installed notifier, or a no-op when none
// is wired. The no-op satisfies the notify.Notifier interface but
// drops every event, so handlers can call it unconditionally.
func (h *Handler) notifierOrNil() notify.Notifier {
	if h.notifier == nil {
		return notifyNoop{}
	}
	return h.notifier
}

// CoverAssigned emits the rota engine's cover event through the
// handler's notifier. It is the sink the rota adapter forwards to:
// the engine's notifier is wired when the handler is built, but the
// handler's notifier is installed afterwards, so the event is
// resolved when it fires rather than when it is wired.
func (h *Handler) CoverAssigned(ctx context.Context, e notify.CoverEvent) {
	h.notifierOrNil().CoverAssigned(ctx, e)
}

// notifyNoop is the no-op notifier used when a handler is constructed
// without a real Notifier (e.g. in some unit tests). It exists so
// handlers can call h.notifierOrNil().SwapXxx(...) without nil checks
// at every call site.
type notifyNoop struct{}

func (notifyNoop) SwapRequested(_ context.Context, _ notify.SwapEvent)                      {}
func (notifyNoop) SwapAccepted(_ context.Context, _ notify.SwapEvent)                       {}
func (notifyNoop) SwapRejected(_ context.Context, _ notify.SwapEvent)                       {}
func (notifyNoop) SwapCancelled(_ context.Context, _ notify.SwapEvent)                      {}
func (notifyNoop) WFHStateChanged(_ context.Context, _ notify.WFHEvent)                     {}
func (notifyNoop) CoverAssigned(_ context.Context, _ notify.CoverEvent)                     {}
func (notifyNoop) UserPendingApproval(_ context.Context, _ notify.UserPendingApprovalEvent) {}
func (notifyNoop) LeaveApproved(_ context.Context, _ notify.LeaveEvent)                     {}
func (notifyNoop) LeaveDenied(_ context.Context, _ notify.LeaveEvent)                       {}
