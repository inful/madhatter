package api

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/inful/madhatter/internal/dates"
	"github.com/inful/madhatter/internal/errreport"
	"github.com/inful/madhatter/internal/holiday"
	"github.com/inful/madhatter/internal/notify"
	"github.com/inful/madhatter/internal/notify/channels"
	emailchannel "github.com/inful/madhatter/internal/notify/channels/email"
	logchannel "github.com/inful/madhatter/internal/notify/channels/log"
	"github.com/inful/madhatter/internal/ratelimit"
	"github.com/inful/madhatter/internal/rota"
	"github.com/inful/madhatter/internal/significantdates"
	"github.com/inful/madhatter/internal/web"
	"github.com/inful/madhatter/internal/wfh"
)

const (
	lookaheadDays        = 365
	serverReadTimeout    = 15 * time.Second
	serverWriteTimeout   = 15 * time.Second
	serverIdleTimeout    = 60 * time.Second
	leaveCleanupInterval = 24 * time.Hour      // Clean up expired leave records once a day.
	outboxRetention      = 30 * 24 * time.Hour // How long a delivered notification is kept.
	shutdownTimeout      = 30 * time.Second
	// leaveProposalRetentionDays is how long a decided leave request is
	// kept. The absence it produced is deleted 90 days after it ends;
	// the request that produced it goes at the same time, so the two
	// histories agree about what "past" means.
	leaveProposalRetentionDays = 90

	defaultTokenRatePerIP   = 30   // token bucket capacity per IP for /api/v1/tokens/*
	defaultTokenRateRefillS = 60.0 // seconds over which a full bucket refills
	defaultTokenRateRefill  = defaultTokenRatePerIP / defaultTokenRateRefillS

	// minSessionSecretLength is the minimum SESSION_SECRET size enforced
	// at server startup in non-development mode. The HMAC used by
	// unsubscribe tokens (internal/notify/token.go) is keyed on this
	// secret, so a short or empty value lets anyone forge unsubscribe
	// tokens for arbitrary members. 16 bytes is the documented minimum
	// in the same package's NewUnsubscribeToken comment.
	minSessionSecretLength = 16
)

type Server struct {
	router         *chi.Mux
	api            huma.API
	db             *database.DB
	maintenance    *rota.ScheduleMaintenance
	authManager    *auth.AuthManager
	authMiddleware *auth.Middleware
	sessionManager *auth.SessionManager
	holidayService *holiday.Service
	wfhService     *wfh.Service
	wfhScheduler   *wfh.Scheduler
	// significantDates owns the workplace dates people must not miss.
	// It is built with the web handler (see registerWebRoutes) and
	// shared with the API's own calendar feed.
	significantDates *significantdates.Service
	notifier         *notify.ChannelNotifier
	notifyWorker     *notify.Worker
	tokenRateLimit   *ratelimit.Limiter

	// The calendar feeds' bucket, shared with the web handler.
	feedLimiter *ratelimit.Limiter
	//nolint:containedctx // Context is used for graceful shutdown
	cleanupCtx    context.Context
	cleanupCancel context.CancelFunc
}

// validateSessionSecret enforces the production SESSION_SECRET
// requirement called out in the security review (finding #1): when
// the server runs in non-development mode, SESSION_SECRET must be
// set and at least minSessionSecretLength bytes long. The secret
// HMAC-signs per-recipient one-click unsubscribe tokens; an empty
// or short key means anyone can forge those tokens for arbitrary
// member IDs (the verifier uses hmac.Equal against an empty key,
// so the empty-key HMAC is deterministic and reproducible).
//
// Development mode is exempt so local hacking isn't blocked by
// the production hardening — the dev path uses the fake OAuth
// provider which doesn't emit unsubscribe links in practice.
func validateSessionSecret(development bool) error {
	if development {
		return nil
	}
	secret := os.Getenv("SESSION_SECRET")
	if secret == "" {
		return fmt.Errorf("SESSION_SECRET is required in production (set it to at least %d random bytes)", minSessionSecretLength)
	}
	if len(secret) < minSessionSecretLength {
		return fmt.Errorf("SESSION_SECRET must be at least %d bytes in production (got %d)", minSessionSecretLength, len(secret))
	}
	return nil
}

func NewServer(db *database.DB, development bool) (*Server, error) {
	if err := validateSessionSecret(development); err != nil {
		return nil, err
	}

	router := chi.NewRouter()

	// Error reporting wraps everything, including the web routes
	// mounted below and the REST API registered through huma. It is
	// registered first so it is the outermost middleware: a panic
	// anywhere below it is recovered, reported, and turned into a
	// 500 instead of killing the connection.
	router.Use(errreport.Middleware)

	// The defensive response headers, on the API surface too. They
	// were installed on the web router only, so /api/v1/holidays
	// answered a browser with no Content-Security-Policy, no nosniff
	// and no X-Frame-Options while /login sent all three.
	//
	// In development the OpenAPI page is served as well, and that page
	// loads the Stoplight bundle from a CDN — so the CDN host is in
	// the policy. It is not in the policy in production, because the
	// page is not served there.
	allowedScriptHost := ""
	if development {
		allowedScriptHost = openAPICDNHost
	}
	router.Use(web.SecurityHeadersMiddleware(allowedScriptHost))

	// Stash the request in its own context so a handler can read the
	// Host (and the forwarded headers) back out of the context HUMA
	// hands it. Needed to build absolute URLs that point at the
	// server the client actually talked to.
	router.Use(withRequest)

	// Setup authentication components
	authManager, authMiddleware, sessionManager, err := setupAuth(db, development)
	if err != nil {
		return nil, err
	}

	// Initialize holiday service
	holidayService, err := holiday.InitializeHolidayService(db)
	if err != nil {
		slog.Warn("failed to initialize holiday service", "error", err)
		// Continue without holiday service - it's optional
		holidayService = nil
	}

	// Wire the holiday checker into the DB so any feature that needs to
	// reject state on holidays (e.g. WFH requests) can consult it.
	if holidayService != nil {
		db.SetHolidayChecker(holidayService.ShouldSkipDate)
	}

	// One maintenance service for the server's lifetime. It owns the
	// engine, and with it the rotation cursor and the lock that
	// serializes the cover passes: a fresh service per request would
	// run two unsynchronized passes over the same leave set.
	maintenance := rota.NewScheduleMaintenance(db)
	if holidayService != nil {
		maintenance.SetHolidayChecker(holidayService.ShouldSkipDate)
	}

	s := &Server{
		router:         router,
		db:             db,
		maintenance:    maintenance,
		authManager:    authManager,
		authMiddleware: authMiddleware,
		sessionManager: sessionManager,
		holidayService: holidayService,
	}

	// Initialize WFH service.
	s.setupWFHService(db)

	// Build the notification system. In --development mode (or when
	// NOTIFY_EMAIL_ENABLED is false), only a LogChannel is registered;
	// every "send" writes to slog and the worker is a no-op. In
	// production the email channel is registered and the worker
	// drains the outbox into SMTP. The notifier itself is always
	// installed, so handlers can call it unconditionally.
	if err := s.setupNotifier(db); err != nil {
		return nil, err
	}

	// Apply authentication middleware to the router BEFORE creating HUMA API
	// This ensures all routes (including HUMA-registered ones) go through auth
	if s.authMiddleware != nil {
		// Use OptionalAuth so API endpoints can check auth status in handlers
		router.Use(s.authMiddleware.OptionalAuth)
	}

	// The API's cookie-authenticated writes need a CSRF token. The REST
	// API is registered on this router — above the web router's own
	// CSRF middleware — so a session cookie alone was enough to make a
	// write from a same-site origin. The guard reads the auth method
	// the middleware above just put in the context, so it must come
	// after it.
	router.Use(csrfGuard)

	// Create HUMA API with Chi adapter and security scheme documentation
	s.api = humachi.New(router, buildHumaConfig(development))

	// Default rate limit on the token mint / revoke endpoints: 30
	// requests per minute per IP. Tests can swap or disable via
	// SetTokenRateLimiter.
	s.tokenRateLimit = ratelimit.New(defaultTokenRatePerIP, defaultTokenRateRefill)

	// One bucket per subscription token for the public calendar
	// feeds. The API feed and the web feeds share it: a subscriber
	// that polls both used to have two allowances, so the work the
	// limit exists to bound could be done twice as fast.
	s.feedLimiter = ratelimit.New(apiFeedRateBurst, apiFeedRatePerSecond)

	// The orchestrator's probes. They are registered on the app's own
	// router, above the web UI's mount below, so the web router's
	// catch-all route cannot swallow them.
	s.registerHealthRoutes()

	// Register all operations
	s.registerOperations(development)
	if err := s.registerWebRoutes(development); err != nil {
		return nil, err
	}

	return s, nil
}

// openAPICDNHost is the host huma's OpenAPI page loads its
// documentation bundle from. The page runs on the app's own origin, so
// the host is only allowed in the CSP in development mode — and the
// page is not served in production at all.
const openAPICDNHost = "unpkg.com"

// buildHumaConfig returns the HUMA config with the OpenAPI security
// schemes documented. Extracted to keep NewServer's cyclomatic
// complexity below the lint limit.
//
// The browsable documentation page is served in development mode only.
// It loads the Stoplight bundle from unpkg.com, so it runs a
// third-party script on the app's own origin — a supply-chain risk
// that a documentation page is not worth. The OpenAPI spec itself
// (/openapi.json and /openapi.yaml) is always served.
func buildHumaConfig(development bool) huma.Config {
	config := huma.DefaultConfig("Support Rota API", "1.0.0")
	if !development {
		config.DocsPath = ""
	}
	config.Components.SecuritySchemes = map[string]*huma.SecurityScheme{
		// Session-based authentication (web interface)
		"sessionAuth": {
			Type:        "apiKey",
			In:          "cookie",
			Name:        "session_token",
			Description: "Session-based authentication using secure cookies. Used for web interface authentication.",
		},
		// Token-based authentication (API access)
		"apiTokenAuth": {
			Type:         "http",
			Scheme:       "bearer",
			BearerFormat: "API Token",
			Description:  "Token-based authentication using Bearer tokens. Generated via /api/v1/tokens/generate endpoint.",
		},
	}
	return config
}

// setupWFHService initializes the WFH service and scheduler when
// WFH is enabled in config. Failures to start the scheduler are
// logged but do not abort server construction. Extracted from
// NewServer for cyclomatic complexity.
func (s *Server) setupWFHService(db *database.DB) {
	wfhCfg := wfh.LoadConfigFromEnv()
	if !wfhCfg.Enabled {
		return
	}
	// Validate before constructing the service. The picker
	// (Phase 2 of plans/assigned-wfh-plan.md) silently reads
	// past rows that are already pruned if retention < horizon,
	// so we fail fast here rather than shipping a picker that
	// appears to work but always returns the sentinel score.
	// The service itself is also built so the scheduler can
	// log the misconfig if startup continues past this point.
	if err := wfhCfg.Validate(); err != nil {
		slog.Error("WFH config validation failed", "error", err)
		return
	}
	s.wfhService = wfh.NewService(db, wfhCfg)
	s.wfhScheduler = wfh.NewScheduler(s.wfhService)
	// The scheduler is started in Start(), not here. Its immediate
	// tick runs the settlement on its own goroutine, and the
	// settlement tells the members about its verdicts through the
	// notifier — which is wired in setupNotifier, AFTER this
	// function returns. A tick that started here could read a nil
	// notifier, decide a request without telling anyone, and leave
	// no outbox row to retry from.
}

// setupNotifier builds the notification system and wires it into
// the consumers. In --development mode (or when
// NOTIFY_EMAIL_ENABLED is false), only a LogChannel is registered;
// in production the email channel is registered and the worker
// drains the outbox into SMTP. Returns the underlying error
// (wrapped) when building fails so NewServer can fail fast.
func (s *Server) setupNotifier(db *database.DB) error {
	notifier, worker, err := s.buildNotifier(db)
	if err != nil {
		return fmt.Errorf("build notifier: %w", err)
	}
	s.notifier = notifier
	s.notifyWorker = worker

	if s.wfhService != nil {
		s.wfhService.SetNotifier(s.notifier)
	}
	// The cover notification is fired by the engine inside the
	// maintenance service — that is the engine the leave approval
	// path uses — so the notifier goes there.
	if s.maintenance != nil {
		s.maintenance.SetNotifier(s.notifier)
	}
	if s.authManager != nil {
		s.authManager.SetNotifier(s.notifier)
	}
	return nil
}

func (s *Server) setupSessionCleanup(ctx context.Context) {
	cleanupCtx, cleanupCancel := context.WithCancel(ctx)
	s.cleanupCtx = cleanupCtx
	s.cleanupCancel = cleanupCancel

	// Start session cleanup background task (only if auth is enabled)
	if s.sessionManager != nil {
		slog.Info("starting session cleanup task")
		//nolint:contextcheck // Cleanup context is properly managed and canceled in StopCleanup
		s.sessionManager.StartCleanup(s.cleanupCtx)
	} else {
		slog.Info("authentication disabled, skipping session cleanup")
	}
}

// newScheduleMaintenance returns the server's maintenance service. It
// is built once, at startup: the service owns the engine, and with it
// the rotation cursor and the lock that serializes the cover passes.
// A fresh service per request would run two unsynchronized passes over
// the same leave set, and the cover that survives would be whichever
// pass wrote last.
func (s *Server) newScheduleMaintenance() *rota.ScheduleMaintenance {
	return s.maintenance
}

// startLeaveCleanup starts a background goroutine that deletes expired leave records daily.
func (s *Server) startLeaveCleanup() {
	slog.Info("starting daily cleanup task")
	ticker := time.NewTicker(leaveCleanupInterval)
	go func() {
		// A panic in the worker takes the process down. It is
		// reported first, so the tracker sees the crash the
		// orchestrator restarts the container for.
		defer errreport.ReportPanic(s.cleanupCtx)
		defer ticker.Stop()
		// Run immediately on start.
		s.runDailyCleanup()
		for {
			select {
			case <-ticker.C:
				s.runDailyCleanup()
			case <-s.cleanupCtx.Done():
				return
			}
		}
	}()
}

// runDailyCleanup does the once-a-day housekeeping: expired leave
// records, and delivered notification outbox rows older than the
// retention window. The outbox purge is what keeps that table
// bounded — without it every notification kept its recipient and
// rendered body for ever.
func (s *Server) runDailyCleanup() {
	// The absences that have ended become "completed": a finished
	// leave is not an absence any more, so the engine must stop
	// assigning covers for it. The rows stay — they are the record
	// of who was away, and when.
	if err := s.db.CompleteEndedLeaveRecords(s.cleanupCtx); err != nil {
		slog.Error("leave completion error", "error", err)
		errreport.Capture(s.cleanupCtx, fmt.Errorf("leave completion: %w", err))
	}
	if err := s.db.DeleteExpiredLeaveRecords(s.cleanupCtx); err != nil {
		slog.Error("leave cleanup error", "error", err)
		errreport.Capture(s.cleanupCtx, fmt.Errorf("leave cleanup: %w", err))
	}
	cutoff := time.Now().UTC().Add(-outboxRetention)
	deleted, err := s.db.PurgeSentOutboxEntries(s.cleanupCtx, cutoff)
	if err != nil {
		// The steps below are independent of this one. The purge used
		// to return here, and the four steps after it — the ones that
		// keep the rota, the tokens and the subscriptions bounded —
		// were skipped for the day. The tables they prune grew again
		// with nothing in the log but this one error.
		slog.Error("outbox purge error", "error", err)
		errreport.Capture(s.cleanupCtx, fmt.Errorf("outbox purge: %w", err))
	} else if deleted > 0 {
		slog.Info("outbox purge: deleted delivered notifications", "count", deleted, "older_than", cutoff.Format("2006-01-02"))
	}

	// The decided leave requests that have outlived the absence they
	// produced. The request history used to be kept for ever.
	proposalCutoff := time.Now().UTC().Truncate(dates.HoursPerDay*time.Hour).AddDate(0, 0, -leaveProposalRetentionDays)
	if err := s.db.DeleteOldDecidedLeaveProposals(s.cleanupCtx, proposalCutoff); err != nil {
		slog.Error("leave proposal cleanup error", "error", err)
		errreport.Capture(s.cleanupCtx, fmt.Errorf("leave proposal cleanup: %w", err))
	}

	// The rota assignments older than the retention window. The table
	// grew by two rows per business day — the original and its cover —
	// and nothing removed them.
	if err := s.db.PruneOldAssignments(s.cleanupCtx); err != nil {
		slog.Error("rota assignment prune error", "error", err)
		errreport.Capture(s.cleanupCtx, fmt.Errorf("rota assignment prune: %w", err))
	}

	// The expired bearer tokens. They were only cleaned when an admin
	// remembered to call the endpoint, so they piled up in the table
	// until then.
	if err := s.db.CleanupExpiredTokens(s.cleanupCtx); err != nil {
		slog.Error("api token cleanup error", "error", err)
		errreport.Capture(s.cleanupCtx, fmt.Errorf("api token cleanup: %w", err))
	}

	// The calendar subscriptions nobody polls any more. Every row is
	// a live public URL — the token is the only thing that
	// authenticates the feed — and nothing removed them but the
	// admin's cleanup button, so the table grew for the life of the
	// deployment.
	subCutoff := time.Now().UTC().AddDate(0, 0, -web.StaleSubscriptionDays)
	if _, err := s.db.DeleteStaleSubscriptions(s.cleanupCtx, subCutoff); err != nil {
		slog.Error("calendar subscription cleanup error", "error", err)
		errreport.Capture(s.cleanupCtx, fmt.Errorf("calendar subscription cleanup: %w", err))
	}
}

func (s *Server) handleShutdownSignals(parentCtx context.Context, srv *http.Server) {
	// A panic in the handler takes the process down. It is reported
	// first, so the tracker sees the crash the orchestrator restarts
	// the container for.
	defer errreport.ReportPanic(parentCtx)

	sigint := make(chan os.Signal, 1)
	signal.Notify(sigint, os.Interrupt, syscall.SIGTERM)
	select {
	case <-sigint:
		slog.Info("shutting down server")
		s.shutdownServer(parentCtx, srv)
	case <-parentCtx.Done():
		// Parent context canceled
		slog.Info("parent context canceled, shutting down server")
		s.stopCleanup()
	}
}

// shutdownServer stops the HTTP listener and then the background
// tasks.
//
// The order matters. The background tasks -- the settlement, the
// outbox worker -- are cancelled by stopCleanup, and the listener is
// still accepting requests while that happens: a settlement in flight
// was abandoned while the server was still taking work, and the
// orchestrator's grace period could expire before this timeout even
// started.
//
// The listener goes down first, so the requests that are already in
// are finished before the background tasks stop.
func (s *Server) shutdownServer(parentCtx context.Context, srv *http.Server) {
	shutdownCtx, shutdownCancel := context.WithTimeout(parentCtx, shutdownTimeout)
	defer shutdownCancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.Error("server shutdown error", "error", err)
	}

	s.stopCleanup()
}

func (s *Server) stopCleanup() {
	if s.cleanupCancel != nil {
		s.cleanupCancel()
	}
	if s.sessionManager != nil {
		s.sessionManager.StopCleanup()
	}
	if s.wfhScheduler != nil {
		s.wfhScheduler.Stop()
	}
	// The holiday scheduler fetches on its own timer, so it has to
	// be stopped too: nothing else ends it, and in the test rig
	// every server construction leaked a goroutine and a timer that
	// kept hitting the iCal provider for a server that was gone.
	if s.holidayService != nil {
		// The scheduler may never have been started, and Stop()
		// says so with an error; that is not a failure to report.
		if err := s.holidayService.Stop(); err != nil &&
			!errors.Is(err, holiday.ErrSchedulerNotRunning) {
			slog.Warn("holiday scheduler did not stop cleanly", "error", err)
		}
	}
	// The notifier worker is cancelled via s.cleanupCtx; nothing
	// more to do here. The goroutine exits when the context is
	// cancelled.
}

func (s *Server) Start(ctx context.Context, port string) error {
	s.setupSessionCleanup(ctx)
	s.startLeaveCleanup()
	if s.notifyWorker != nil {
		// Run the outbox worker under the same lifecycle context as
		// the rest of the background tasks; cancellation via
		// s.stopCleanup() (or parent ctx cancel) stops it cleanly.
		//nolint:contextcheck // cleanupCtx is properly cancelled in stopCleanup
		go s.notifyWorker.Run(s.cleanupCtx)
	}
	// The WFH scheduler starts here, not in the constructor: its
	// immediate tick runs the settlement, and the settlement tells
	// the members about its verdicts through the notifier. The
	// notifier is wired in setupNotifier, so a tick that started in
	// the constructor could decide a request before the notifier
	// existed — the request would be decided and the member would
	// never be told.
	if s.wfhScheduler != nil {
		if startErr := s.wfhScheduler.Start(); startErr != nil {
			slog.Warn("failed to start WFH scheduler", "error", startErr)
		}
	}
	defer s.stopCleanup()

	// Use http.Server with timeouts for production
	srv := &http.Server{
		Addr:         ":" + port,
		Handler:      s.router,
		ReadTimeout:  serverReadTimeout,
		WriteTimeout: serverWriteTimeout,
		IdleTimeout:  serverIdleTimeout,
	}

	// Handle graceful shutdown
	go s.handleShutdownSignals(ctx, srv)

	slog.Info("server starting", "port", port)
	err := srv.ListenAndServe()
	if err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

// Holiday API Handlers

type GetHolidaysOutput struct {
	Body struct {
		Holidays []holiday.Holiday `json:"holidays"`
		Message  string            `json:"message"`
	}
}

func (s *Server) handleGetHolidays(ctx context.Context, input *struct{}) (*GetHolidaysOutput, error) {
	if s.holidayService == nil {
		return nil, huma.Error503ServiceUnavailable("Holiday service not available")
	}

	holidays := s.holidayService.GetUpcomingHolidays(lookaheadDays)

	resp := &GetHolidaysOutput{}
	resp.Body.Holidays = holidays
	resp.Body.Message = fmt.Sprintf("Found %d upcoming holidays", len(holidays))
	return resp, nil
}

type GetHolidayStatusOutput struct {
	Body struct {
		SchedulerRunning bool   `json:"scheduler_running"`
		LastFetch        string `json:"last_fetch,omitempty"`
		LastError        string `json:"last_error,omitempty"`
		URLCount         int    `json:"url_count"`
		HolidayCount     int    `json:"holiday_count"`
	}
}

func (s *Server) handleGetHolidayStatus(ctx context.Context, input *struct{}) (*GetHolidayStatusOutput, error) {
	if s.holidayService == nil {
		return nil, huma.Error503ServiceUnavailable("Holiday service not available")
	}

	status := s.holidayService.GetStatus()

	resp := &GetHolidayStatusOutput{}
	resp.Body.SchedulerRunning = status.SchedulerRunning
	if !status.LastFetch.IsZero() {
		resp.Body.LastFetch = status.LastFetch.Format("2006-01-02 15:04:05")
	}
	if status.LastError != nil {
		resp.Body.LastError = status.LastError.Error()
	}
	resp.Body.URLCount = status.URLCount
	resp.Body.HolidayCount = status.HolidayCount
	return resp, nil
}

type RefreshHolidaysOutput struct {
	Body struct {
		Message string `json:"message"`
		Success bool   `json:"success"`
	}
}

func (s *Server) handleRefreshHolidays(ctx context.Context, input *struct{}) (*RefreshHolidaysOutput, error) {
	// Check authentication
	if s.authMiddleware == nil {
		return nil, huma.Error503ServiceUnavailable("Authentication not available")
	}

	// Get user from context using middleware's context key
	userSession, ok := auth.GetUserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("Authentication required")
	}

	// Check admin privileges
	if !auth.IsAdminSession(userSession) {
		return nil, huma.Error403Forbidden("Admin privileges required")
	}

	if s.holidayService == nil {
		return nil, huma.Error503ServiceUnavailable("Holiday service not available")
	}

	err := s.holidayService.ForceRefresh(ctx)
	if err != nil {
		return nil, internalError(ctx, "Failed to refresh holidays", err)
	}

	resp := &RefreshHolidaysOutput{}
	resp.Body.Message = "Holiday refresh initiated successfully"
	resp.Body.Success = true
	return resp, nil
}

// API Token Input/Output Types

// ReassignCovers runs the cover reassignment over every leave.
//
// The startup hook calls this: the server's own maintenance service
// owns the holiday checker and the notifier, so a colleague it puts
// on duty is told. A service built outside the server has no
// notifier, and the pass would put people on duty in silence.
func (s *Server) ReassignCovers(ctx context.Context) (rota.ReassignResult, error) {
	if s.maintenance == nil {
		return rota.ReassignResult{}, errors.New("no maintenance service")
	}
	return s.maintenance.ReassignCovers(ctx)
}

type GenerateAPITokenInput struct {
	Body struct {
		Name       string `json:"name" minLength:"1"`
		ExpiryDays int    `json:"expiry_days,omitempty" minimum:"1"`
	}
}

type GenerateAPITokenOutput struct {
	Body struct {
		Token     string `json:"token"`
		ExpiresAt string `json:"expires_at,omitempty"`
		Message   string `json:"message"`
	}
}

type ListAPITokensOutput struct {
	Body struct {
		Tokens []APITokenInfo `json:"tokens"`
	}
}

type APITokenInfo struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	IsActive   bool   `json:"is_active"`
	CreatedAt  string `json:"created_at"`
	ExpiresAt  string `json:"expires_at,omitempty"`
	LastUsedAt string `json:"last_used_at,omitempty"`
}

type RevokeAPITokenInput struct {
	Path struct {
		ID string `doc:"Token ID to revoke" path:"id"`
	}
}

type RevokeAPITokenOutput struct {
	Body struct {
		Message string `json:"message"`
	}
}

type CleanupExpiredTokensOutput struct {
	Body struct {
		Message string `json:"message"`
	}
}

// requireSessionAuth refuses a request that did not authenticate with
// the session cookie.
//
// The token endpoints are session-only: a bearer token that leaked must
// not be able to mint a replacement for itself, and the OpenAPI
// declaration says sessionAuth for exactly these three endpoints. The
// bearer path carries no cookie, so a script is unaffected — it simply
// cannot manage the tokens.
func requireSessionAuth(ctx context.Context) error {
	if auth.AuthMethod(ctx) != auth.AuthMethodSession {
		return huma.Error403Forbidden("This endpoint requires a session login")
	}
	return nil
}

// handleGenerateAPIToken generates a new API token for the authenticated user.
func (s *Server) handleGenerateAPIToken(ctx context.Context, input *GenerateAPITokenInput) (*GenerateAPITokenOutput, error) {
	// Check if auth is enabled
	if s.authManager == nil || s.authMiddleware == nil {
		return nil, huma.Error503ServiceUnavailable("Authentication not available")
	}

	// Get user from context using middleware's context key
	userSession, ok := auth.GetUserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("Authentication required")
	}

	if err := requireSessionAuth(ctx); err != nil {
		return nil, err
	}

	// Generate token
	token, err := generateSecureToken()
	if err != nil {
		return nil, internalError(ctx, "Failed to generate token", err)
	}

	// Hash token for storage (the auth package's one hashing rule).
	hashedToken := auth.HashToken(token)

	// Calculate expiration if provided
	var expiresAt sql.NullTime
	if input.Body.ExpiryDays > 0 {
		expiresAt = sql.NullTime{
			// The expiry is an instant, so it is computed in UTC: the
			// local clock is an hour off the answer on a deployment
			// east of Greenwich.
			Time:  time.Now().UTC().AddDate(0, 0, input.Body.ExpiryDays),
			Valid: true,
		}
	}

	// Store token in database
	if _, err = s.db.CreateAPIToken(ctx, userSession.UserID, input.Body.Name, hashedToken, expiresAt); err != nil {
		return nil, internalError(ctx, "Failed to store token", err)
	}

	// Return token to user (only time it's shown)
	resp := &GenerateAPITokenOutput{}
	resp.Body.Token = token
	if expiresAt.Valid {
		resp.Body.ExpiresAt = formatNullableTime(expiresAt)
	}
	resp.Body.Message = "API token generated successfully. Save this token - it will not be shown again."
	return resp, nil
}

// convertTokenToInfo converts a database token to API response format.
func convertTokenToInfo(token sqlc.ApiToken) APITokenInfo {
	return APITokenInfo{
		ID:         token.ID,
		Name:       token.Name,
		IsActive:   token.IsActive.Valid && token.IsActive.Int64 == 1,
		CreatedAt:  formatNullableTime(token.CreatedAt),
		ExpiresAt:  formatNullableTime(token.ExpiresAt),
		LastUsedAt: formatNullableTime(token.LastUsedAt),
	}
}

// formatNullableTime formats a nullable time to ISO 8601 string.
//
// The instant is converted to UTC first: the value used to be the
// server's local wall clock with a "Z" bolted on, so on a deployment
// east of Greenwich the reported expiry was an hour late and a client
// that refreshed at expires_at - 5min got a 403 an hour early.
func formatNullableTime(nullTime sql.NullTime) string {
	if nullTime.Valid {
		return nullTime.Time.UTC().Format("2006-01-02T15:04:05Z")
	}
	return ""
}

// handleListAPITokens lists all API tokens for the authenticated user.
func (s *Server) handleListAPITokens(ctx context.Context, input *struct{}) (*ListAPITokensOutput, error) {
	// Check if auth is enabled
	if s.authManager == nil || s.authMiddleware == nil {
		return nil, huma.Error503ServiceUnavailable("Authentication not available")
	}

	// Get user from context using middleware's context key
	userSession, ok := auth.GetUserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("Authentication required")
	}

	if err := requireSessionAuth(ctx); err != nil {
		return nil, err
	}

	// Get tokens from database
	tokens, err := s.db.GetQueries().GetAPITokensByUser(ctx, userSession.UserID)
	if err != nil {
		return nil, internalError(ctx, "Failed to get tokens", err)
	}

	// Convert to response format
	tokenInfos := make([]APITokenInfo, len(tokens))
	for i := range tokens {
		tokenInfos[i] = convertTokenToInfo(tokens[i])
	}

	resp := &ListAPITokensOutput{}
	resp.Body.Tokens = tokenInfos
	return resp, nil
}

// handleRevokeAPIToken revokes an API token.
func (s *Server) handleRevokeAPIToken(ctx context.Context, input *RevokeAPITokenInput) (*RevokeAPITokenOutput, error) {
	// Check if auth is enabled
	if s.authManager == nil || s.authMiddleware == nil {
		return nil, huma.Error503ServiceUnavailable("Authentication not available")
	}

	// Get user from context using middleware's context key
	userSession, ok := auth.GetUserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("Authentication required")
	}

	if err := requireSessionAuth(ctx); err != nil {
		return nil, err
	}

	// Verify token belongs to user. A token that is not there is a
	// 404; a broken database is not — the caller would conclude the
	// token was revoked and stop using it.
	token, err := s.db.GetQueries().GetAPITokenByID(ctx, input.Path.ID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, huma.Error404NotFound("Token not found")
		}
		return nil, internalError(ctx, "Failed to look up the API token", err)
	}

	if token.UserID != userSession.UserID {
		return nil, huma.Error403Forbidden("Not authorized")
	}

	// Delete token
	_, err = s.db.GetQueries().DeleteAPIToken(ctx, input.Path.ID)
	if err != nil {
		return nil, internalError(ctx, "Failed to delete token", err)
	}

	resp := &RevokeAPITokenOutput{}
	resp.Body.Message = "API token revoked successfully"
	return resp, nil
}

// handleCleanupExpiredTokens removes expired API tokens (admin only).
func (s *Server) handleCleanupExpiredTokens(ctx context.Context, input *struct{}) (*CleanupExpiredTokensOutput, error) {
	// Check if auth is enabled
	if s.authManager == nil || s.authMiddleware == nil {
		return nil, huma.Error503ServiceUnavailable("Authentication not available")
	}

	// Get user from context using middleware's context key
	userSession, ok := auth.GetUserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("Authentication required")
	}

	// Check admin privileges
	if !auth.IsAdminSession(userSession) {
		return nil, huma.Error403Forbidden("Admin privileges required")
	}

	// Cleanup expired tokens
	_, err := s.db.GetQueries().CleanupExpiredTokens(ctx)
	if err != nil {
		return nil, internalError(ctx, "Failed to cleanup tokens", err)
	}

	resp := &CleanupExpiredTokensOutput{}
	resp.Body.Message = "Expired tokens cleaned up successfully"
	return resp, nil
}

// buildNotifier wires the notification system: a resolver that maps
// member_id to email, a renderer for templates, a worker that
// dispatches outbox rows to registered channels, and a ChannelNotifier
// that producer code calls. Returns the notifier and worker; the
// caller is responsible for starting the worker.
func (s *Server) buildNotifier(db *database.DB) (*notify.ChannelNotifier, *notify.Worker, error) {
	cfg := notify.LoadConfigFromEnv()
	if err := cfg.Validate(); err != nil {
		return nil, nil, err
	}

	// Pick the channel set based on config. The names in
	// cfg.EnabledChannels decide which outbox rows are written; the
	// registered channels decide where those rows go. The two lists
	// have to agree: a row written for a channel that is not
	// registered is marked dead by the worker.
	var chans []channels.Channel
	if cfg.Email.Enabled {
		ch := emailchannel.New(
			cfg.Email.Host,
			cfg.Email.From,
			cfg.Email.Identity,
			cfg.Email.User,
			cfg.Email.Password,
		)
		chans = append(chans, ch)
		slog.Info("notify: email channel registered", "host", cfg.Email.Host, "from", cfg.Email.From)
	}
	if !cfg.Email.Enabled {
		// No email configured — the log channel is the delivery
		// mechanism, so the notification is written to the outbox
		// and logged by the worker instead of being dropped.
		chans = append(chans, logchannel.New(nil))
		slog.Info("notify: log channel registered (email disabled)")
	} else if slices.Contains(cfg.EnabledChannels, notify.ChannelLog) {
		chans = append(chans, logchannel.New(nil))
		slog.Info("notify: log channel registered (requested)")
	}

	// Build the worker. Its goroutine is started by Start().
	resolver := notify.NewStaticResolver(chans...)
	worker := notify.NewWorker(db, resolver, cfg.Outbox, nil)

	// Build the renderer. The unsubscribe URL factory is wired
	// when the server's signing secret is available; if the secret
	// is missing the renderer silently drops the link (templates
	// guard the footer on .UnsubscribeURL being non-empty).
	secret := os.Getenv("SESSION_SECRET")
	var unsubFn func(string) string
	if secret != "" {
		unsubFn = notify.UnsubscribeURLFactory(cfg.PublicBaseURL, secret)
	}
	r, err := notify.NewRenderer(cfg.BaseURL, unsubFn)
	if err != nil {
		return nil, nil, fmt.Errorf("build renderer: %w", err)
	}

	notifier := notify.NewChannelNotifier(
		db, notify.NewDBResolver(db), r, cfg.EnabledChannels,
		nil,
	)
	return notifier, worker, nil
}

// dbRecipientResolver resolves a member_id to an email address and
// display name by looking up team_members. Used by the production
// ChannelNotifier.
// generateSecureToken generates a cryptographically secure API token.
func generateSecureToken() (string, error) {
	const tokenSize = 32
	bytes := make([]byte, tokenSize)
	if _, err := rand.Read(bytes); err != nil {
		return "", err
	}
	// Add prefix to identify as Support Rota token
	return "srp_" + base64.URLEncoding.EncodeToString(bytes), nil
}
