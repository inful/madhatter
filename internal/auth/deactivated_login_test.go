package auth

import (
	"bytes"
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/inful/madhatter/internal/notify"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// countingNotifier counts the pending-approval notifications. The
// interface is embedded so only the one method the callback uses
// needs a body: the rest would panic if they were ever called, and
// that is the point.
type countingNotifier struct {
	notify.Notifier
	pending int
}

func (n *countingNotifier) UserPendingApproval(_ context.Context, _ notify.UserPendingApprovalEvent) {
	n.pending++
}

// TestAuthManager_HandleCallback_PendingSignUpSeesThePendingPage pins
// that a new sign-up gets the "your account is awaiting approval"
// page.
//
// The page never rendered: the template was parsed under a name of
// its own, so it was empty, and every sign-up that waited for
// approval got a 500 error page instead. The admins were told, so the
// sign-up looked like it had worked.
func TestAuthManager_HandleCallback_PendingSignUpSeesThePendingPage(t *testing.T) {
	db := setupTestDB(t)
	queries := db.GetQueries()
	ctx := context.Background()

	// An admin exists, so the next sign-up is a pending one.
	_, err := queries.CreateActiveUser(ctx, sqlc.CreateActiveUserParams{
		ID:         "admin-1",
		Email:      "admin@example.com",
		Name:       "Admin",
		Provider:   "forgejo",
		ProviderID: "admin-1",
		IsAdmin:    sql.NullInt64{Int64: 1, Valid: true},
	})
	require.NoError(t, err)

	providerFactory := NewProviderFactory(map[string]ProviderConfig{
		"fake": {},
	})
	userService := NewUserService(queries)
	sessionManager := NewSessionManager(queries, 24*time.Hour)
	authManager := NewAuthManager(providerFactory, userService, sessionManager)
	counter := &countingNotifier{}
	authManager.SetNotifier(counter)
	authManager.RegisterProvider(NewFakeProviderWithUserStore(ProviderConfig{}, nil, nil))

	req := httptest.NewRequestWithContext(ctx, http.MethodGet,
		"/auth/callback?code=test-code&state=test-state&provider=fake", nil)
	req.AddCookie(&http.Cookie{ //nolint:gosec // G124 false positive: the cookie has the security attributes; gosec cannot see through AddCookie
		Name:     "oauth_state",
		Value:    oauthStateCookieValue("fake", "test-state"),
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	w := httptest.NewRecorder()
	authManager.HandleCallback(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Contains(t, w.Body.String(), "awaiting approval",
		"the page must say the account is waiting for approval")
	assert.Equal(t, 1, counter.pending,
		"a genuine new sign-up must still tell the admins")
}

// The callback showed the pending-approval page for both a new sign-up
// and a deactivated account, and told every admin that a new user was
// waiting for approval: a person they had deliberately removed, in a
// queue they are not in (the pending list hides deactivated users).
func TestAuthManager_HandleCallback_DeactivatedAccountIsNotAwaitingApproval(t *testing.T) {
	db := setupTestDB(t)
	queries := db.GetQueries()
	ctx := context.Background()

	// An admin exists, so the account below is a pending one: the
	// production query makes the first user an active admin.
	_, err := queries.CreateActiveUser(ctx, sqlc.CreateActiveUserParams{
		ID:         "admin-1",
		Email:      "admin@example.com",
		Name:       "Admin",
		Provider:   "fake",
		ProviderID: "admin-1",
		IsAdmin:    sql.NullInt64{Int64: 1, Valid: true},
	})
	require.NoError(t, err)

	// The account exists and an admin switched it off.
	_, err = queries.CreateUserAsFirstAdmin(ctx, sqlc.CreateUserAsFirstAdminParams{
		ID:         "user-1",
		Email:      DefaultDevelopmentUserEmail,
		Name:       DefaultDevelopmentUserName,
		Provider:   "fake",
		ProviderID: "dev-user-1",
	})
	require.NoError(t, err)
	_, err = queries.DeactivateUserUnlessLastAdmin(ctx, "user-1")
	require.NoError(t, err)

	providerFactory := NewProviderFactory(map[string]ProviderConfig{
		"fake": {},
	})
	userService := NewUserService(queries)
	sessionManager := NewSessionManager(queries, 24*time.Hour)
	authManager := NewAuthManager(providerFactory, userService, sessionManager)
	counter := &countingNotifier{}
	authManager.SetNotifier(counter)
	authManager.RegisterProvider(NewFakeProviderWithUserStore(ProviderConfig{}, nil, nil))

	req := httptest.NewRequestWithContext(ctx, http.MethodGet,
		"/auth/callback?code=test-code&state=test-state&provider=fake", nil)
	req.AddCookie(&http.Cookie{ //nolint:gosec // G124 false positive: the cookie has the security attributes; gosec cannot see through AddCookie
		Name:     "oauth_state",
		Value:    oauthStateCookieValue("fake", "test-state"),
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	w := httptest.NewRecorder()
	authManager.HandleCallback(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code,
		"a deactivated account must not get a session")
	assert.Contains(t, w.Body.String(), "deactivated",
		"the colleague must be told the account is deactivated")
	assert.Equal(t, 0, counter.pending,
		"the admins must not be told a new user is waiting for approval")

	for _, c := range w.Result().Cookies() {
		assert.NotEqual(t, "session_token", c.Name, "no session for a deactivated account")
	}
}

// TestRenderPendingApproval_AccountConflict pins the page a refused
// sign-in shows.
//
// The colleague is on the team under one address and signs in through
// a second provider, which reports another. The adoption refuses —
// creating a second member row would put one person on the rota twice
// — and the callback turns that refusal into this page: the colleague
// is told why, instead of being told the server is broken.
func TestRenderPendingApproval_AccountConflict(t *testing.T) {
	var buf bytes.Buffer
	err := renderPendingApproval(nil, &buf, "ann.smith@corp.example", "forgejo", "", pendingAccountConflict)
	require.NoError(t, err)

	body := buf.String()
	assert.Contains(t, body, "already has an account",
		"the colleague must be told why")
	assert.NotContains(t, body, "awaiting approval",
		"the page must not talk about an approval the colleague does not need")
}
