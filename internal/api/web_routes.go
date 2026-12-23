package api

import (
	"os"

	"github.com/inful/madhatter/internal/notify"
	"github.com/inful/madhatter/internal/significantdates"
	"github.com/inful/madhatter/internal/web"
)

func (s *Server) registerWebRoutes(development bool) error {
	cfg := web.HandlerConfig{
		DB:             s.db,
		AuthManager:    s.authManager,
		AuthMiddleware: s.authMiddleware,
		Development:    development,
		Notifier:       s.notifier,
		WFHService:     s.wfhService,
		// The server's own rota engine, so the web UI and the API
		// share one cursor and one lock. Two engines would let a web
		// approval and an API edit walk the same leave set at once.
		Maintenance: s.maintenance,

		// The server's own feed bucket, so the web feeds and the
		// API feed share one allowance per subscription token.
		FeedLimiter: s.feedLimiter,
	}
	// The significant dates: the workplace dates people must not
	// miss. The service is built here — this is where the web handler
	// is built, and the CLI never builds one — and shared with the
	// API's own calendar feed.
	s.significantDates = significantdates.NewService(s.db, significantdates.LoadConfigFromEnv())
	cfg.SignificantDatesService = s.significantDates
	if s.holidayService != nil {
		cfg.HolidayChecker = s.holidayService.ShouldSkipDate
		cfg.HolidayLookup = web.NewHolidayLookup(s.holidayService)
	}

	// Unsubscribe plumbing reads two env vars at startup. The
	// HandlerConfig wires both together; supplying one without
	// the other is intentional inert rather than building a
	// half-broken URL factory.
	if secret := os.Getenv("SESSION_SECRET"); secret != "" && s.notifier != nil {
		cfg.UnsubscribeSecret = secret
		cfg.PublicBaseURL = notify.LoadConfigFromEnv().PublicBaseURL
	}

	webHandler, err := web.NewHandlerConfig(cfg)
	if err != nil {
		return err
	}

	// Mount web routes.
	s.router.Mount("/", webHandler.Router())
	return nil
}
