// Package log provides a Channel implementation that records every
// outbound message to the structured logger and returns nil. It is
// the delivery channel for deployments that run without email
// (--development mode, or NOTIFY_EMAIL_ENABLED=false), and for tests
// that want to assert on what the notifier tried to send.
package log

import (
	"context"
	"log/slog"
	"regexp"

	"github.com/inful/madhatter/internal/notify/channels"
)

// unsubscribeTokenPattern matches the query string of the one-click
// unsubscribe URL the body templates append. The token in it is a
// live credential (it unsubscribes the member, and it stays valid for
// 30 days), and the log channel is the default channel when email is
// off — so the body is written to the server log, where anybody with
// read access to the journal can use it.
var unsubscribeTokenPattern = regexp.MustCompile(`([?&]token=)\S+`)

// redactUnsubscribeTokens blanks the token of every unsubscribe URL
// in the body, leaving the link itself visible for the operator.
func redactUnsubscribeTokens(body string) string {
	return unsubscribeTokenPattern.ReplaceAllString(body, "${1}[redacted]")
}

// Channel writes each message to slog at info level and returns nil.
type Channel struct {
	logger *slog.Logger
}

// New returns a Channel that uses the provided logger. A nil logger
// falls back to slog.Default().
func New(logger *slog.Logger) *Channel {
	if logger == nil {
		logger = slog.Default()
	}
	return &Channel{logger: logger}
}

// Name implements channels.Channel.
func (c *Channel) Name() string { return "log" }

// Send implements channels.Channel. It never returns an error.
func (c *Channel) Send(_ context.Context, msg channels.OutboundMessage) error {
	c.logger.Info(
		"notification (log channel)",
		slog.String("event_kind", msg.EventKind),
		slog.String("recipient", msg.Recipient),
		slog.String("recipient_name", msg.RecipientName),
		slog.String("subject", msg.Subject),
		slog.String("body", redactUnsubscribeTokens(msg.Body)),
	)
	return nil
}
