package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2/humatest"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSwapAPI_CreateSwapWithOwnAssignments_Returns422(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := context.Background()
	sessionToken, err := server.createTestSession(ctx)
	require.NoError(t, err)

	_, err = server.db.AddTeamMember(ctx, "Test User", "test@example.com", nil)
	require.NoError(t, err)

	member, err := server.db.GetMemberByEmail(ctx, "test@example.com")
	require.NoError(t, err)
	require.NotNil(t, member)

	baseDate := time.Now().AddDate(0, 0, 7)
	a1, err := server.db.CreateRotaAssignment(ctx, baseDate.Format("2006-01-02"), member.ID, false, nil)
	require.NoError(t, err)
	a2, err := server.db.CreateRotaAssignment(ctx, baseDate.AddDate(0, 0, 1).Format("2006-01-02"), member.ID, false, nil)
	require.NoError(t, err)

	api := humatest.Wrap(t, server.api)
	resp := api.Post(
		"/api/v1/swaps",
		map[string]string{
			"requester_assignment_id": a1,
			"target_assignment_id":    a2,
		},
		"Cookie: session_token="+sessionToken,
	)

	assert.Equal(t, http.StatusUnprocessableEntity, resp.Code)
	var body map[string]any
	err = json.NewDecoder(resp.Body).Decode(&body)
	require.NoError(t, err)
	assert.Contains(t, body["detail"], "another member")
}

func TestSwapAPI_AcceptPastSwap_Returns409(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := context.Background()
	queries := server.db.GetQueries()

	_, err := queries.CreateActiveUser(ctx, sqlc.CreateActiveUserParams{
		ID:         "api-bob-user",
		Email:      "bob@example.com",
		Name:       "Bob",
		Provider:   "fake",
		ProviderID: "bob-provider",
		IsAdmin:    sql.NullInt64{Int64: 0, Valid: true},
	})
	require.NoError(t, err)

	aliceID, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := server.db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	baseDate := time.Now().AddDate(0, 0, -3)
	aliceAssignmentID, err := server.db.CreateRotaAssignment(ctx, baseDate.Format("2006-01-02"), aliceID, false, nil)
	require.NoError(t, err)
	bobAssignmentID, err := server.db.CreateRotaAssignment(ctx, baseDate.AddDate(0, 0, 1).Format("2006-01-02"), bobID, false, nil)
	require.NoError(t, err)

	swapID, err := server.db.CreateHatSwap(ctx, aliceAssignmentID, bobAssignmentID, aliceID, bobID)
	require.NoError(t, err)

	bobSessionToken, err := server.sessionManager.CreateSession(ctx, "api-bob-user")
	require.NoError(t, err)

	api := humatest.Wrap(t, server.api)
	resp := api.Post("/api/v1/swaps/"+swapID+"/accept", "Cookie: session_token="+bobSessionToken)

	assert.Equal(t, http.StatusConflict, resp.Code)
	var body map[string]any
	err = json.NewDecoder(resp.Body).Decode(&body)
	require.NoError(t, err)
	assert.Contains(t, body["detail"], "passed")
}

// TestDeleteSwap_ForASwapThatIsNotThereAnswers404 pins that a stale
// id is a 404.
//
// The delete is an :exec query: zero rows affected is not an error,
// so a stale id was answered "deleted successfully" while the swap
// was still on file.
func TestDeleteSwap_ForASwapThatIsNotThereAnswers404(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)

	_, err := server.handleDeleteSwap(ctx, &SwapIDInput{ID: "00000000-0000-0000-0000-000000000000"})
	require.Error(t, err)
	assert.Equal(t, http.StatusNotFound, statusOf(t, err),
		"a swap that is not there must be a 404")
}

// TestSwapVerbs_DatabaseFailureAnswers500 pins that a database
// failure while the swap is fetched is a 500, not a 404.
//
// The accept, reject and cancel verbs mapped every failure of the
// lookup onto "swap not found": a locked database told the caller the
// swap was gone, nothing was logged and no tracker event was filed —
// so the caller concluded the swap was gone and filed a new one.
func TestSwapVerbs_DatabaseFailureAnswers500(t *testing.T) {
	verbs := []struct {
		name string
		call func(*Server, context.Context, *SwapIDInput) (*SwapMessageOutput, error)
	}{
		{"accept", (*Server).handleAcceptSwap},
		{"reject", (*Server).handleRejectSwap},
		{"cancel", (*Server).handleCancelSwap},
	}

	for _, verb := range verbs {
		t.Run(verb.name, func(t *testing.T) {
			server, cleanup := setupTestServer(t)
			defer cleanup()

			ctx := context.Background()
			_, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
			require.NoError(t, err)

			aliceCtx := memberSessionContext(t, server, "alice@example.com", false)

			// The swap table goes away: the member lookup still
			// works, the swap lookup cannot.
			_, err = server.db.ExecContext(ctx, "DROP TABLE hat_swaps")
			require.NoError(t, err)

			_, err = verb.call(server, aliceCtx, &SwapIDInput{ID: "a-swap"})
			require.Error(t, err)
			assert.Equal(t, http.StatusInternalServerError, statusOf(t, err),
				"a database failure must be a 500, not a 404")
		})
	}
}

// TestSwapVerbs_ForASwapThatIsNotThereAnswers404 pins that a swap
// that is not on file is still a 404.
//
// The verbs now tell a missing swap from a broken database, and the
// missing swap must keep its own answer.
func TestSwapVerbs_ForASwapThatIsNotThereAnswers404(t *testing.T) {
	verbs := []struct {
		name string
		call func(*Server, context.Context, *SwapIDInput) (*SwapMessageOutput, error)
	}{
		{"accept", (*Server).handleAcceptSwap},
		{"reject", (*Server).handleRejectSwap},
		{"cancel", (*Server).handleCancelSwap},
	}

	for _, verb := range verbs {
		t.Run(verb.name, func(t *testing.T) {
			server, cleanup := setupTestServer(t)
			defer cleanup()

			ctx := context.Background()
			_, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
			require.NoError(t, err)

			aliceCtx := memberSessionContext(t, server, "alice@example.com", false)

			_, err = verb.call(server, aliceCtx, &SwapIDInput{ID: "00000000-0000-0000-0000-000000000000"})
			require.Error(t, err)
			assert.Equal(t, http.StatusNotFound, statusOf(t, err),
				"a swap that is not there must be a 404")
		})
	}
}

// TestSwapAPI_ResolveMemberID_DBFailureReturns500 pins that a
// database failure while resolving the caller's member is a 500, not
// a 403.
//
// The swaps had their own copy of the resolver, and it answered 403
// for every error from the lookup -- swallowed, never logged. A dead
// database was reported to the caller as "you are not registered as a
// team member".
func TestSwapAPI_ResolveMemberID_DBFailureReturns500(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)

	require.NoError(t, server.db.Close())

	_, err := server.handleListSwaps(ctx, &struct{}{})
	require.Error(t, err)
	assert.Equal(t, http.StatusInternalServerError, statusOf(t, err),
		"a database failure must be a 500")
}
