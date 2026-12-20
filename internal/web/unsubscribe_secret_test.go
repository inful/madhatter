package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/notify"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestUnsubscribe_AnEmptySecretAcceptsNothing pins that a server
// without a signing secret accepts no unsubscribe token at all.
//
// The token is an HMAC. With no secret the key is the empty string,
// and an empty-key HMAC is one anybody can reproduce: a forged token
// unsubscribes any member. The endpoint is public and needs no
// session, so an empty secret must mean "no token is valid".
func TestUnsubscribe_AnEmptySecretAcceptsNothing(t *testing.T) {
	t.Parallel()

	db, err := database.New(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	ctx := context.Background()
	_, err = db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	m, err := db.GetMemberByEmail(ctx, "alice@example.com")
	require.NoError(t, err)
	require.NotNil(t, m)

	// A handler with no unsubscribe secret — the development default.
	h, err := NewHandlerConfig(HandlerConfig{
		DB:             db,
		AuthManager:    &auth.AuthManager{},
		AuthMiddleware: &auth.Middleware{},
		Development:    true,
	})
	require.NoError(t, err)

	// A token signed with the empty key — what an attacker can forge.
	forged := notify.NewUnsubscribeToken(m.ID, "").String()

	getReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "/unsubscribe?token="+forged, nil)
	getRec := httptest.NewRecorder()
	h.Router().ServeHTTP(getRec, getReq)
	require.Equal(t, http.StatusOK, getRec.Code)
	assert.NotContains(t, getRec.Body.String(), "You've been unsubscribed",
		"a token signed with an empty key must not unsubscribe anybody")

	enabled, err := db.IsNotificationEmailEnabled(ctx, m.ID)
	require.NoError(t, err)
	assert.True(t, enabled, "the member must still be subscribed")

	// The resume half of the same endpoint: a forged token must not
	// re-enable (or disable) anything either.
	postReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/unsubscribe/resume",
		nil)
	postRec := httptest.NewRecorder()
	h.Router().ServeHTTP(postRec, postReq)
	assert.NotContains(t, postRec.Body.String(), "Notifications resumed",
		"a token signed with an empty key must not resume anybody")

	enabled, err = db.IsNotificationEmailEnabled(ctx, m.ID)
	require.NoError(t, err)
	assert.True(t, enabled, "the member must still be subscribed")
}
