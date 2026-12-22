package email

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/notify/channels"
	"github.com/stretchr/testify/require"
)

// TestEmailChannel_Send_CancelledDuringTheConversation_StillSucceeds
// pins that a message the relay accepted is not a failure.
//
// The context is cancelled while the conversation is still going — a
// deploy's SIGTERM, say. The channel checked the context after the
// relay had taken the message and called it a failure, and the worker
// treated it as a transient one: the row stayed pending and the same
// mail went out again on the next start.
func TestEmailChannel_Send_CancelledDuringTheConversation_StillSucceeds(t *testing.T) {
	addr, backend, cleanup := startTestServer(t, false)
	defer cleanup()
	// The server holds the message before it answers, so the
	// cancellation lands while the client is still in the
	// conversation.
	backend.delay = 50 * time.Millisecond

	ch := New(addr, "x@y.z", "", "", "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// The relay has the message: the client is still in the
	// conversation, and the cancellation lands before it finishes.
	go func() {
		for range 200 {
			if len(backend.snapshot()) > 0 {
				cancel()
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()

	err := ch.Send(ctx, channels.OutboundMessage{
		Recipient: testRecipient,
		Subject:   "S",
		Body:      "B",
	})
	require.NoError(t, err, "a message the relay accepted is not a failure")
}
