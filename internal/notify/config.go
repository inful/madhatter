package notify

import (
	"errors"
	"os"
	"strings"
	"time"

	"github.com/inful/madhatter/internal/envutil"
)

// Config is the runtime configuration for the notification subsystem.
// All values are loaded from environment variables by LoadConfigFromEnv.
//
// The struct is intentionally flat — there is one sub-section per channel
// in v1 (Email). When a second channel is added, prefer a separate struct
// nested under the channel name rather than growing this one.
type Config struct {
	// BaseURL is used in templates for "view in dashboard" links.
	BaseURL string

	// PublicBaseURL is the externally-visible origin used for
	// absolute URLs in emails (one-click unsubscribe links). Falls
	// back to BaseURL when unset.
	PublicBaseURL string

	// EnabledChannels lists the channel names whose outbox rows should
	// be written. The valid values are "email" and "log"; Validate
	// rejects every other name.
	EnabledChannels []string

	// Email holds SMTP configuration. Ignored unless "email" is in
	// EnabledChannels.
	Email EmailConfig

	// Outbox controls the worker's polling cadence and retry policy.
	Outbox OutboxConfig
}

// EmailConfig is the SMTP configuration for the email channel. Empty
// fields fall through to the underlying mail library's defaults where
// possible; missing required values make Validate return an error.
type EmailConfig struct {
	Enabled  bool
	Host     string // "smtp.example.com:587"
	User     string // empty for anonymous relay
	Password string
	From     string // "MadHatter Rota <noreply@example.com>"
	// Identity is the smtp.PlainAuth identity, passed verbatim: there
	// is no fallback to User. Falling back to User is what broke Brevo
	// (every send failed with 535 5.7.8).
	Identity string
}

// OutboxConfig controls the outbox worker.
type OutboxConfig struct {
	PollInterval time.Duration // default 30s
	MaxAttempts  int           // default 7
	BackoffBase  time.Duration // default 30s, cap 1h
}

// Default values for the outbox worker. Exposed as named constants so
// the mnd linter rule doesn't fire on literal durations.
const (
	defaultOutboxPollInterval = 30 * time.Second
	// Seven attempts with the 30s base: 30 + 60 + 120 + 240 + 480
	// + 960 seconds ≈ 31 minutes of retries, which is the window the
	// docs and the code comments describe. Five attempts only
	// reached 7.5 minutes, so a ten-minute provider incident killed
	// every queued notification.
	defaultOutboxMaxAttempts = 7
	defaultOutboxBackoffBase = 30 * time.Second
)

// LoadConfigFromEnv reads the notify configuration from the process
// environment. It never returns an error for missing values; defaults
// are applied. Validate checks the loaded config and returns an error
// for values that cannot be defaulted (e.g. missing SMTP host when
// email is enabled).
func LoadConfigFromEnv() Config {
	// Default channel list depends on whether email is enabled: when
	// email is on, the default is the email channel; when it is off,
	// the default is the log channel, so a notification is still
	// written to the outbox and logged by the worker. An empty list
	// would drop every notification on the floor. Operators who want
	// email must set NOTIFY_CHANNELS=email AND
	// NOTIFY_EMAIL_ENABLED=true.
	channels := os.Getenv("NOTIFY_CHANNELS")
	emailEnabled := envutil.Bool("NOTIFY_EMAIL_ENABLED", false)
	var enabledChannels []string
	switch {
	case channels != "":
		for name := range strings.SplitSeq(channels, ",") {
			if name = strings.TrimSpace(name); name != "" {
				enabledChannels = append(enabledChannels, name)
			}
		}
	case emailEnabled:
		enabledChannels = []string{ChannelEmail}
	default:
		enabledChannels = []string{ChannelLog}
	}
	baseURL := envutil.String("NOTIFY_BASE_URL", "http://localhost:8080")
	// PublicBaseURL is the externally-visible origin used for
	// absolute URLs in emails (one-click unsubscribe links). In
	// production this should be the public HTTPS host; in dev
	// we fall back to BaseURL. The fallback is intentional so
	// --development mode produces working links without extra
	// config.
	publicBaseURL := os.Getenv("NOTIFY_PUBLIC_BASE_URL")
	if publicBaseURL == "" {
		publicBaseURL = baseURL
	}
	return Config{
		BaseURL:         baseURL,
		PublicBaseURL:   publicBaseURL,
		EnabledChannels: enabledChannels,
		Email: EmailConfig{
			Enabled:  emailEnabled,
			Host:     os.Getenv("NOTIFY_SMTP_HOST"),
			User:     os.Getenv("NOTIFY_SMTP_USER"),
			Password: os.Getenv("NOTIFY_SMTP_PASSWORD"),
			From:     envutil.String("NOTIFY_SMTP_FROM", "MadHatter Rota <noreply@example.com>"),
			Identity: os.Getenv("NOTIFY_SMTP_IDENTITY"),
		},
		Outbox: OutboxConfig{
			PollInterval: envutil.Duration("NOTIFY_OUTBOX_POLL_INTERVAL", defaultOutboxPollInterval),
			MaxAttempts:  envutil.Int("NOTIFY_OUTBOX_MAX_ATTEMPTS", defaultOutboxMaxAttempts),
			BackoffBase:  envutil.Duration("NOTIFY_OUTBOX_BACKOFF_BASE", defaultOutboxBackoffBase),
		},
	}
}

// Validate returns an error if the configuration cannot be used to
// build a working notifier. The error is human-readable so it can be
// surfaced at server startup.
func (c Config) Validate() error {
	// An empty channel list writes no outbox row at all: the
	// notification is not sent, not logged and not reported, and the
	// server still starts clean. NOTIFY_CHANNELS="," produces exactly
	// this list — the variable is set, so the default is not applied,
	// and every name it holds is empty. Refuse it here, where the
	// operator sees it, instead of dropping every notification on the
	// floor.
	if len(c.EnabledChannels) == 0 {
		return errors.New("notify: no channels enabled — set NOTIFY_CHANNELS to at least one of email,log")
	}
	for _, ch := range c.EnabledChannels {
		switch ch {
		case ChannelEmail:
			if err := c.validateEmail(); err != nil {
				return err
			}
		case ChannelLog:
			// The log channel writes to the server log; it needs no
			// configuration.
		default:
			return errors.New("notify: unknown channel in NOTIFY_CHANNELS: " + ch)
		}
	}
	if c.Outbox.PollInterval <= 0 {
		return errors.New("notify: NOTIFY_OUTBOX_POLL_INTERVAL must be > 0")
	}
	if c.Outbox.MaxAttempts < 1 {
		return errors.New("notify: NOTIFY_OUTBOX_MAX_ATTEMPTS must be >= 1")
	}
	if c.Outbox.BackoffBase <= 0 {
		return errors.New("notify: NOTIFY_OUTBOX_BACKOFF_BASE must be > 0")
	}
	return nil
}

// validateEmail checks the SMTP settings the email channel needs.
// Split out of Validate so the channel list and the SMTP settings do
// not push the function over the complexity limit.
func (c Config) validateEmail() error {
	if !c.Email.Enabled {
		return errors.New("notify: 'email' channel enabled but NOTIFY_EMAIL_ENABLED is false")
	}
	if c.Email.Host == "" {
		return errors.New("notify: 'email' channel requires NOTIFY_SMTP_HOST")
	}
	if c.Email.From == "" {
		return errors.New("notify: 'email' channel requires NOTIFY_SMTP_FROM")
	}
	return nil
}
