package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestTeamPage_PendingSignUpShowsTheAddressItCameFrom pins that the
// admin sees where a pending sign-up came from.
//
// The adoption links an account to the member whose display name
// matches the identity provider's, and moves the account onto that
// member's address. The pending card then showed the same name AND
// the same address as the active member above it — a verbatim
// duplicate, and the admin's approval was the only thing between a
// sign-up like that and a colleague's rota row.
//
// The address the provider reported is kept, and the card shows it:
// "Priya / priya@corp.example (signed in as ann.smith@corp.example)".
func TestTeamPage_PendingSignUpShowsTheAddressItCameFrom(t *testing.T) {
	ctx := context.Background()
	db, err := database.New(":memory:")
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	// A pending sign-up that adopted a colleague's row: the account
	// holds the member's address, and the address it came from is
	// kept beside it.
	_, err = db.GetQueries().CreateUserAsFirstAdmin(ctx, sqlc.CreateUserAsFirstAdminParams{
		ID:         "pending-1",
		Email:      "priya@corp.example",
		Name:       "Priya",
		Provider:   "forgejo",
		ProviderID: "provider-1",
	})
	require.NoError(t, err)
	_, err = db.ExecContext(ctx,
		"UPDATE users SET is_active = 0, original_email = ? WHERE id = ?",
		"ann.smith@corp.example", "pending-1")
	require.NoError(t, err)

	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/team", nil)
	req = withUser(req, "admin@example.com", "Admin", true)
	w := httptest.NewRecorder()

	h.handleTeam(w, req)

	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	body := w.Body.String()
	assert.Contains(t, body, "priya@corp.example",
		"the pending card shows the address the account holds")
	assert.Contains(t, body, "Signed in as ann.smith@corp.example",
		"the pending card must show the address the sign-up came from: it is the only thing that tells the admin this is not that colleague")
}
