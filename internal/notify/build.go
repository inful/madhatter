package notify

import (
	"fmt"
	"os"

	"github.com/inful/madhatter/internal/database"
)

// BuildChannelNotifier builds the outbox-backed notifier that producer
// code calls.
//
// It is the ONE construction for both the server and the CLI, so the
// two cannot drift. The drift is not hypothetical: the channel list
// decides which outbox rows are written, and the server's worker
// delivers a row only to a channel it has registered. A CLI that wrote
// rows for a channel the server does not have produced rows that went
// straight to dead — the member was told nothing.
//
// The unsubscribe URL factory is wired when SESSION_SECRET is set; with
// no secret the renderer drops the link (the templates guard the
// footer on .UnsubscribeURL being non-empty).
func BuildChannelNotifier(db *database.DB, cfg Config) (*ChannelNotifier, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	secret := os.Getenv("SESSION_SECRET")
	var unsubFn func(string) string
	if secret != "" {
		unsubFn = UnsubscribeURLFactory(cfg.PublicBaseURL, secret)
	}

	r, err := NewRenderer(cfg.BaseURL, unsubFn)
	if err != nil {
		return nil, fmt.Errorf("build renderer: %w", err)
	}

	return NewChannelNotifier(db, NewDBResolver(db), r, nil, cfg.EnabledChannels, nil), nil
}
