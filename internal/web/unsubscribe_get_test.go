package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/inful/madhatter/internal/notify"
)

// TestUnsubscribe_GetDoesNotUnsubscribe pins the other half of the
// GET/POST split: a GET changes nothing.
//
// Outlook Safe Links and Gmail's scanner fetch every URL in a message
// before the user clicks it. A GET that wrote unsubscribed the member
// with no click and no notice — and anyone who could read the mail (a
// shared mailbox, a forwarded message, an archive) could do the same.
func TestUnsubscribe_GetDoesNotUnsubscribe(t *testing.T) {
	t.Parallel()
	h, db, memberID := newUnsubscribeHandler(t)

	token := notify.NewUnsubscribeToken(memberID, testUnsubscribeSecret)
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/unsubscribe?token="+token.String(), nil)
	rr := httptest.NewRecorder()
	h.handleUnsubscribe(rr, req)

	require.Equal(t, http.StatusOK, rr.Code)
	assert.Contains(t, rr.Body.String(), "Unsubscribe me",
		"the GET must offer the confirmation, not perform the write")

	enabled, err := db.IsNotificationEmailEnabled(context.Background(), memberID)
	require.NoError(t, err)
	assert.True(t, enabled, "a GET must not change the member's preference")
}

// TestUnsubscribe_PostUnsubscribes pins the write: the POST is the
// RFC 8058 one-click path (the mail client POSTs to the URL in the
// List-Unsubscribe header) and the confirmation form's button.
func TestUnsubscribe_PostUnsubscribes(t *testing.T) {
	t.Parallel()
	h, db, memberID := newUnsubscribeHandler(t)

	token := notify.NewUnsubscribeToken(memberID, testUnsubscribeSecret)
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost,
		"/unsubscribe?token="+token.String(), nil)
	rr := httptest.NewRecorder()
	h.handleUnsubscribe(rr, req)

	require.Equal(t, http.StatusOK, rr.Code)
	assert.Contains(t, rr.Body.String(), "You've been unsubscribed")

	enabled, err := db.IsNotificationEmailEnabled(context.Background(), memberID)
	require.NoError(t, err)
	assert.False(t, enabled, "the POST must persist the preference as disabled")
}
