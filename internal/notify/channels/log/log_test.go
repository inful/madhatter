package log

import (
	"bytes"
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/inful/madhatter/internal/notify/channels"
)

// TestSend_RedactsTheUnsubscribeToken pins the redaction of the
// one-click unsubscribe URL.
//
// The log channel is the default delivery channel when email is off,
// and every body template ends with the unsubscribe URL. That URL
// carries a live HMAC token (member id, expiry, signature) that stays
// valid for 30 days: anyone who can read the server log can
// unsubscribe a member. The body is logged verbatim, so the token has
// to be redacted first.
func TestSend_RedactsTheUnsubscribeToken(t *testing.T) {
	var logged bytes.Buffer
	ch := New(slog.New(slog.NewTextHandler(&logged, nil)))

	body := "Hi Alice,\n\nYour leave request was approved.\n\n" +
		"To stop receiving these emails: https://rota.example.com/unsubscribe?token=member-1.1800000000.c2lnbmF0dXJl\n"

	require.NoError(t, ch.Send(context.Background(), channels.OutboundMessage{
		EventKind: "leave.approved",
		Recipient: "alice@example.com",
		Subject:   "Leave approved",
		Body:      body,
	}))

	out := logged.String()
	assert.NotContains(t, out, "c2lnbmF0dXJl", "the signature must never reach the log")
	assert.NotContains(t, out, "member-1.1800000000", "the token payload must never reach the log")
	assert.Contains(t, out, "leave.approved", "the notification itself is still logged")
	assert.Contains(t, out, "Your leave request was approved", "the body is still logged")
}

// TestSend_RedactsEveryTokenInTheBody is the belt to the braces: a
// body may carry more than one URL, and the redaction must not stop
// at the first one.
func TestSend_RedactsEveryTokenInTheBody(t *testing.T) {
	var logged bytes.Buffer
	ch := New(slog.New(slog.NewTextHandler(&logged, nil)))

	body := "https://rota.example.com/unsubscribe?token=member-1.1800000000.c2lnbmF0dXJl\n" +
		"and again https://rota.example.com/unsubscribe?token=member-2.1800000000.c2lnbmF0dXJl\n"

	require.NoError(t, ch.Send(context.Background(), channels.OutboundMessage{
		EventKind: "leave.approved",
		Recipient: "alice@example.com",
		Subject:   "Leave approved",
		Body:      body,
	}))

	out := logged.String()
	assert.NotContains(t, out, "member-1", "the first token must be redacted")
	assert.NotContains(t, out, "member-2", "the second token must be redacted")
}
