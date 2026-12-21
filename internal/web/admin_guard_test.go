package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAdminHandlers_RefuseANonAdmin pins the guard on the admin
// handlers.
//
// The admin routes sit under the admin middleware, but the handler
// checks again: the middleware is one wiring change away from being
// dropped, and a handler that mutates per-user data must not depend
// on that. A non-admin gets a 403 and the row on disk is unchanged.
func TestAdminHandlers_RefuseANonAdmin(t *testing.T) {
	ctx := context.Background()
	db, err := database.New(":memory:")
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	cases := []struct {
		name    string
		handler http.HandlerFunc
		path    string
		body    string
	}{
		{
			name:    "delete a member",
			handler: h.handleTeamMemberDelete,
			path:    "/team/members/" + memberID + "/delete",
		},
		{
			name:    "flip the permanent-WFH flag",
			handler: h.handleTeamMemberPermanentWFHUpdate,
			path:    "/team/members/" + memberID + "/permanent-wfh",
			body:    "recurring_wfh_monday=1",
		},
		{
			name:    "flip the exempt flag",
			handler: h.handleTeamMemberExemptUpdate,
			path:    "/team/members/" + memberID + "/exempt",
			body:    "exempt=1",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req = withChiParam(req, memberID)
			req = withUser(req, "mallory@example.com", "Mallory", false)
			rr := httptest.NewRecorder()

			tc.handler(rr, req)

			assert.Equal(t, http.StatusForbidden, rr.Code)

			// The member is untouched.
			member, err := db.GetMemberByID(ctx, memberID)
			require.NoError(t, err)
			assert.False(t, member.IsPermanentWFH)
			assert.False(t, member.RecurringWFHMonday)
		})
	}
}

// TestAdminHandlers_MissingSessionIs401 pins the other half of the
// guard: a request with no session at all is a 401, not a 403 and
// not a write.
func TestAdminHandlers_MissingSessionIs401(t *testing.T) {
	ctx := context.Background()
	db, err := database.New(":memory:")
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/team/members/"+memberID+"/delete", nil)
	req = withChiParam(req, memberID)
	rr := httptest.NewRecorder()

	h.handleTeamMemberDelete(rr, req)

	assert.Equal(t, http.StatusUnauthorized, rr.Code)

	// The member is untouched.
	member, err := db.GetMemberByID(ctx, memberID)
	require.NoError(t, err)
	assert.Equal(t, "Alice", member.Name)
}
