package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func doJSONRequest(t *testing.T, server *Server, method, path string, body any, headers map[string]string, cookies []*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()

	var bodyReader *bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		require.NoError(t, err)
		bodyReader = bytes.NewReader(b)
	} else {
		bodyReader = bytes.NewReader(nil)
	}

	req := httptest.NewRequestWithContext(context.Background(), method, path, bodyReader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}

	w := httptest.NewRecorder()
	server.router.ServeHTTP(w, req)
	return w
}

func findOperationSecurity(t *testing.T, openAPIDoc map[string]any, path, method string) []any {
	t.Helper()

	paths, ok := openAPIDoc["paths"].(map[string]any)
	require.True(t, ok, "openapi doc missing paths")

	pathItem, ok := paths[path].(map[string]any)
	require.True(t, ok, "openapi doc missing path %q", path)

	op, ok := pathItem[method].(map[string]any)
	require.True(t, ok, "openapi doc missing method %q for path %q", method, path)

	sec, _ := op["security"].([]any)
	return sec
}

func securityDeclaresScheme(security []any, scheme string) bool {
	for _, item := range security {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if _, ok := m[scheme]; ok {
			return true
		}
	}
	return false
}

type openAPIOperation struct {
	ID       string
	Method   string
	Path     string
	Security []any
}

func listOpenAPIOperations(t *testing.T, openAPIDoc map[string]any) []openAPIOperation {
	t.Helper()

	paths, ok := openAPIDoc["paths"].(map[string]any)
	require.True(t, ok, "openapi doc missing paths")

	methods := []string{"get", "post", "put", "delete", "patch"}
	var ops []openAPIOperation

	for p, rawPathItem := range paths {
		pathItem, ok := rawPathItem.(map[string]any)
		if !ok {
			continue
		}
		for _, m := range methods {
			rawOp, ok := pathItem[m]
			if !ok {
				continue
			}
			op, ok := rawOp.(map[string]any)
			if !ok {
				continue
			}
			id, ok := op["operationId"].(string)
			if !ok || id == "" {
				continue
			}
			sec, _ := op["security"].([]any)
			ops = append(ops, openAPIOperation{ID: id, Method: strings.ToUpper(m), Path: p, Security: sec})
		}
	}

	return ops
}

type actorCreds struct {
	Cookie *http.Cookie
	Bearer string
}

func createUserAndSession(t *testing.T, server *Server, email, name string, isAdmin bool) string {
	t.Helper()
	require.NotNil(t, server.sessionManager)

	ctx := context.Background()
	queries := server.db.GetQueries()

	user, err := queries.GetUserByEmail(ctx, email)
	if err != nil {
		adminFlag := int64(0)
		if isAdmin {
			adminFlag = 1
		}
		user, err = queries.CreateActiveUser(ctx, sqlc.CreateActiveUserParams{
			ID:         uuid.New().String(),
			Email:      email,
			Name:       name,
			Provider:   "fake",
			ProviderID: uuid.New().String(),
			IsAdmin:    sql.NullInt64{Int64: adminFlag, Valid: true},
		})
		require.NoError(t, err)
	}

	sessionToken, err := server.sessionManager.CreateSession(ctx, user.ID)
	require.NoError(t, err)
	return sessionToken
}

func generateBearerToken(t *testing.T, server *Server, sessionCookie *http.Cookie, name string) string {
	t.Helper()

	w := doJSONRequest(t, server, http.MethodPost, "/api/v1/tokens/generate", map[string]any{"name": name}, nil, []*http.Cookie{sessionCookie})
	require.Equal(t, http.StatusOK, w.Code)

	var tokenResp struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &tokenResp))
	require.NotEmpty(t, tokenResp.Token)
	return tokenResp.Token
}

type requestSpec struct {
	Method        string
	Path          string
	Body          any
	RequiresAdmin bool
}

func buildRequestBuilders(
	memberA, memberToUpdate, memberToDelete, leaveToUpdate, leaveToDelete, calToken, revokeTokenID string,
) map[string]func() requestSpec {
	return map[string]func() requestSpec{
		"get-presence-today": func() requestSpec {
			return requestSpec{Method: http.MethodGet, Path: "/api/v1/presence/today"}
		},
		"add-team-member": func() requestSpec {
			return requestSpec{Method: http.MethodPost, Path: "/api/v1/team", Body: map[string]any{"name": "New Person", "email": "new@example.com"}, RequiresAdmin: true}
		},
		"list-team-members": func() requestSpec {
			return requestSpec{Method: http.MethodGet, Path: "/api/v1/team"}
		},
		"update-team-member": func() requestSpec {
			return requestSpec{Method: http.MethodPut, Path: "/api/v1/team/" + memberToUpdate, Body: map[string]any{"name": "Updated", "email": "updated@example.com"}, RequiresAdmin: true}
		},
		"delete-team-member": func() requestSpec {
			return requestSpec{Method: http.MethodDelete, Path: "/api/v1/team/" + memberToDelete, RequiresAdmin: true}
		},
		"report-leave": func() requestSpec {
			// A request, not leave: the dates have to be in the future
			// and inside the planning horizon, or the endpoint refuses
			// them before the auth behavior under test can be seen.
			day := time.Now().UTC().AddDate(0, 0, 7).Format("2006-01-02")
			return requestSpec{Method: http.MethodPost, Path: "/api/v1/leave", Body: map[string]any{"member_id": memberA, "start_date": day, "end_date": day}}
		},
		"list-leave": func() requestSpec {
			return requestSpec{Method: http.MethodGet, Path: "/api/v1/leave"}
		},
		"list-leave-proposals": func() requestSpec {
			return requestSpec{Method: http.MethodGet, Path: "/api/v1/leave/proposals"}
		},
		"cancel-leave-proposal": func() requestSpec {
			return requestSpec{Method: http.MethodPost, Path: "/api/v1/leave/proposals/00000000-0000-0000-0000-000000000001/cancel"}
		},
		"update-leave": func() requestSpec {
			return requestSpec{Method: http.MethodPut, Path: "/api/v1/leave/" + leaveToUpdate, Body: map[string]any{"member_id": memberA, "start_date": "2024-01-17", "end_date": "2024-01-17"}, RequiresAdmin: true}
		},
		"delete-leave": func() requestSpec {
			return requestSpec{Method: http.MethodDelete, Path: "/api/v1/leave/" + leaveToDelete, RequiresAdmin: true}
		},
		"generate-schedule": func() requestSpec {
			return requestSpec{Method: http.MethodPost, Path: "/api/v1/schedule/generate", Body: map[string]any{"start_date": "2024-02-01", "end_date": "2024-02-07"}, RequiresAdmin: true}
		},
		"subscribe-calendar": func() requestSpec {
			return requestSpec{Method: http.MethodPost, Path: "/api/v1/calendar/subscribe", Body: map[string]any{"member_id": memberA}}
		},
		"get-holidays": func() requestSpec {
			return requestSpec{Method: http.MethodGet, Path: "/api/v1/holidays"}
		},
		"get-holiday-status": func() requestSpec {
			return requestSpec{Method: http.MethodGet, Path: "/api/v1/holidays/status"}
		},
		"refresh-holidays": func() requestSpec {
			return requestSpec{Method: http.MethodPost, Path: "/api/v1/holidays/refresh", RequiresAdmin: true}
		},
		"generate-api-token": func() requestSpec {
			return requestSpec{Method: http.MethodPost, Path: "/api/v1/tokens/generate", Body: map[string]any{"name": "extra"}}
		},
		"list-api-tokens": func() requestSpec {
			return requestSpec{Method: http.MethodGet, Path: "/api/v1/tokens"}
		},
		"revoke-api-token": func() requestSpec {
			return requestSpec{Method: http.MethodDelete, Path: "/api/v1/tokens/" + revokeTokenID}
		},
		"cleanup-expired-tokens": func() requestSpec {
			return requestSpec{Method: http.MethodPost, Path: "/api/v1/tokens/cleanup", RequiresAdmin: true}
		},
		// Non-Huma token-based ICS feed is tested separately.
		"calendar-ics-public": func() requestSpec {
			return requestSpec{Method: http.MethodGet, Path: "/api/v1/calendar/" + calToken + "/ics"}
		},
		// Swap Operations (non-existent IDs — auth checks run before DB lookups).
		"create-swap": func() requestSpec {
			return requestSpec{
				Method: http.MethodPost,
				Path:   "/api/v1/swaps",
				Body: map[string]any{
					"requester_assignment_id": "00000000-0000-0000-0000-000000000001",
					"target_assignment_id":    "00000000-0000-0000-0000-000000000002",
				},
			}
		},
		"list-swaps": func() requestSpec {
			return requestSpec{Method: http.MethodGet, Path: "/api/v1/swaps"}
		},
		"accept-swap": func() requestSpec {
			return requestSpec{Method: http.MethodPost, Path: "/api/v1/swaps/00000000-0000-0000-0000-000000000001/accept"}
		},
		"reject-swap": func() requestSpec {
			return requestSpec{Method: http.MethodPost, Path: "/api/v1/swaps/00000000-0000-0000-0000-000000000001/reject"}
		},
		"cancel-swap": func() requestSpec {
			return requestSpec{Method: http.MethodPost, Path: "/api/v1/swaps/00000000-0000-0000-0000-000000000001/cancel"}
		},
		"delete-swap": func() requestSpec {
			return requestSpec{Method: http.MethodDelete, Path: "/api/v1/swaps/00000000-0000-0000-0000-000000000001", RequiresAdmin: true}
		},
		// WFH Operations.
		"request-wfh": func() requestSpec {
			return requestSpec{Method: http.MethodPost, Path: "/api/v1/wfh", Body: map[string]any{"date": "2099-01-15"}}
		},
		"report-wfh-today": func() requestSpec {
			return requestSpec{Method: http.MethodPost, Path: "/api/v1/wfh/report-today"}
		},
		"list-wfh": func() requestSpec {
			return requestSpec{Method: http.MethodGet, Path: "/api/v1/wfh"}
		},
		"cancel-wfh": func() requestSpec {
			return requestSpec{Method: http.MethodDelete, Path: "/api/v1/wfh/00000000-0000-0000-0000-000000000001"}
		},
		"withdraw-wfh": func() requestSpec {
			return requestSpec{Method: http.MethodPost, Path: "/api/v1/wfh/00000000-0000-0000-0000-000000000001/withdraw", RequiresAdmin: true}
		},
		"settle-wfh": func() requestSpec {
			return requestSpec{Method: http.MethodPost, Path: "/api/v1/wfh/settle", RequiresAdmin: true}
		},
		"get-wfh-quota": func() requestSpec {
			return requestSpec{Method: http.MethodGet, Path: "/api/v1/wfh/quota"}
		},
		"get-wfh-by-date": func() requestSpec {
			return requestSpec{Method: http.MethodGet, Path: "/api/v1/wfh/date/2099-01-15", RequiresAdmin: true}
		},
	}
}

func assertOperationHasBuilder(t *testing.T, ops []openAPIOperation, builders map[string]func() requestSpec) {
	t.Helper()
	for _, op := range ops {
		_, ok := builders[op.ID]
		require.True(t, ok, "missing request builder for operationId %q (%s %s)", op.ID, op.Method, op.Path)
	}
}

func assertOperationAuthBehavior(
	t *testing.T,
	server *Server,
	op openAPIOperation,
	spec requestSpec,
	admin actorCreds,
	user actorCreds,
) {
	t.Helper()

	hasSecurity := len(op.Security) > 0
	hasBearer := securityDeclaresScheme(op.Security, "apiTokenAuth")
	hasSession := securityDeclaresScheme(op.Security, "sessionAuth")

	w := doJSONRequest(t, server, spec.Method, spec.Path, spec.Body, nil, nil)
	if hasSecurity {
		assert.Equal(t, http.StatusUnauthorized, w.Code, "%s %s should be 401 when unauthenticated", spec.Method, spec.Path)
	} else {
		assert.NotEqual(t, http.StatusUnauthorized, w.Code, "%s %s should not require auth", spec.Method, spec.Path)
		return
	}

	if spec.RequiresAdmin {
		w = doJSONRequest(t, server, spec.Method, spec.Path, spec.Body, nil, []*http.Cookie{user.Cookie})
		assert.Equal(t, http.StatusForbidden, w.Code)

		if hasBearer {
			w = doJSONRequest(t, server, spec.Method, spec.Path, spec.Body, map[string]string{"Authorization": "Bearer " + user.Bearer}, nil)
			assert.Equal(t, http.StatusForbidden, w.Code)
		}

		if hasSession {
			w = doJSONRequest(t, server, spec.Method, spec.Path, spec.Body, nil, []*http.Cookie{admin.Cookie})
			assert.NotEqual(t, http.StatusUnauthorized, w.Code)
			assert.NotEqual(t, http.StatusForbidden, w.Code)
		}
		if hasBearer {
			w = doJSONRequest(t, server, spec.Method, spec.Path, spec.Body, map[string]string{"Authorization": "Bearer " + admin.Bearer}, nil)
			assert.NotEqual(t, http.StatusUnauthorized, w.Code)
			assert.NotEqual(t, http.StatusForbidden, w.Code)
		}
		return
	}

	if hasSession {
		w = doJSONRequest(t, server, spec.Method, spec.Path, spec.Body, nil, []*http.Cookie{user.Cookie})
		assert.NotEqual(t, http.StatusUnauthorized, w.Code)
	}
	if hasBearer {
		w = doJSONRequest(t, server, spec.Method, spec.Path, spec.Body, map[string]string{"Authorization": "Bearer " + user.Bearer}, nil)
		assert.NotEqual(t, http.StatusUnauthorized, w.Code)
	}
}

func TestAPIAuth_AllOperations(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	// Fetch OpenAPI.
	w := doJSONRequest(t, server, http.MethodGet, "/openapi.json", nil, nil, nil)
	require.Equal(t, http.StatusOK, w.Code)

	var doc map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &doc))

	// Create credentials.
	adminSession := createUserAndSession(t, server, "admin@example.com", "Admin User", true)
	userSession := createUserAndSession(t, server, "user@example.com", "Regular User", false)

	adminCookie := &http.Cookie{Name: "session_token", Value: adminSession, Path: "/", HttpOnly: true, Secure: false, SameSite: http.SameSiteLaxMode} //nolint:gosec // G124 false positive: cookie has all required security attributes
	userCookie := &http.Cookie{Name: "session_token", Value: userSession, Path: "/", HttpOnly: true, Secure: false, SameSite: http.SameSiteLaxMode}   //nolint:gosec // G124 false positive: cookie has all required security attributes

	adminBearer := generateBearerToken(t, server, adminCookie, "admin-bearer")
	userBearer := generateBearerToken(t, server, userCookie, "user-bearer")

	admin := actorCreds{Cookie: adminCookie, Bearer: adminBearer}
	user := actorCreds{Cookie: userCookie, Bearer: userBearer}

	// Seed data so operations can succeed past auth checks.
	ctx := context.Background()
	memberA, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	_, err = server.db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	_, err = server.db.AddTeamMember(ctx, "Charlie", "charlie@example.com", nil)
	require.NoError(t, err)

	memberToUpdate, err := server.db.AddTeamMember(ctx, "Update Me", "update@example.com", nil)
	require.NoError(t, err)
	memberToDelete, err := server.db.AddTeamMember(ctx, "Delete Me", "delete@example.com", nil)
	require.NoError(t, err)

	// Generate schedule so leave/ICS endpoints have data.
	_, err = server.maintenance.GenerateMissingDays(
		ctx,
		time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Date(2024, 1, 31, 0, 0, 0, 0, time.UTC),
	)
	require.NoError(t, err)

	leaveToUpdate, err := server.db.CreateLeaveRecord(ctx, memberA, "2024-01-17", "2024-01-17", database.LeaveTypeLeave)
	require.NoError(t, err)
	leaveToDelete, err := server.db.CreateLeaveRecord(ctx, memberA, "2024-01-18", "2024-01-18", database.LeaveTypeLeave)
	require.NoError(t, err)

	calToken, err := server.db.CreateCalendarSubscription(ctx, memberA)
	require.NoError(t, err)

	// Token ID for revoke-api-token (session-auth only). Create then read from DB.
	_ = generateBearerToken(t, server, userCookie, "revoke-me")
	userRow, err := server.db.GetQueries().GetUserByEmail(ctx, "user@example.com")
	require.NoError(t, err)
	tokens, err := server.db.GetQueries().GetAPITokensByUser(ctx, userRow.ID)
	require.NoError(t, err)
	require.NotEmpty(t, tokens)
	revokeTokenID := tokens[0].ID

	builders := buildRequestBuilders(memberA, memberToUpdate, memberToDelete, leaveToUpdate, leaveToDelete, calToken, revokeTokenID)

	ops := listOpenAPIOperations(t, doc)
	var apiOps []openAPIOperation
	for _, op := range ops {
		if strings.HasPrefix(op.Path, "/api/v1/") {
			apiOps = append(apiOps, op)
		}
	}
	require.NotEmpty(t, apiOps, "expected OpenAPI to include /api/v1 operations")
	assertOperationHasBuilder(t, apiOps, builders)

	for _, op := range apiOps {
		spec := builders[op.ID]()
		t.Run(op.ID, func(t *testing.T) {
			assertOperationAuthBehavior(t, server, op, spec, admin, user)
		})
	}

	spec := builders["calendar-ics-public"]()
	t.Run("calendar-ics-public", func(t *testing.T) {
		w := doJSONRequest(t, server, spec.Method, spec.Path, spec.Body, nil, nil)
		assert.NotEqual(t, http.StatusUnauthorized, w.Code)
		assert.Equal(t, http.StatusOK, w.Code)
	})
}

// TestAPICSRF_CookieWriteNeedsAToken pins the CSRF protection on the
// API's cookie-authenticated writes.
//
// The REST API is registered on the parent router, above the web
// router's own CSRF middleware, so the session cookie alone was
// enough: POST /api/v1/team with a session cookie and no CSRF token
// created a team member. Any same-site origin (a sibling subdomain of
// the app's own domain) could make a logged-in user's browser do it.
func TestAPICSRF_CookieWriteNeedsAToken(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	// The protection is on for this test (the shared test server turns
	// it off for the tests that POST without a cookie jar).
	t.Setenv("CSRF_ENABLED", "true")

	ctx := context.Background()
	sessionToken := sessionTokenFor(t, server, "csrf-admin@example.com", true)
	sessionCookie := &http.Cookie{Name: "session_token", Value: sessionToken, Path: "/", HttpOnly: true, Secure: false, SameSite: http.SameSiteLaxMode} //nolint:gosec // G124 false positive: cookie has all required security attributes

	body := map[string]any{"name": "Mallory", "email": "mallory@example.com"}

	// No CSRF token: the write is refused.
	w := doJSONRequest(t, server, http.MethodPost, "/api/v1/team", body, nil, []*http.Cookie{sessionCookie})
	require.Equal(t, http.StatusForbidden, w.Code,
		"a cookie-authenticated write without a CSRF token must be refused (body %q)", w.Body.String())

	members, err := server.db.GetActiveTeamMembers(ctx)
	require.NoError(t, err)
	assert.Empty(t, members, "the refused write must not have created a member")

	// With the matching cookie and token: the write goes through.
	const csrfValue = "test-csrf-value"
	csrfCookie := &http.Cookie{Name: "csrf", Value: csrfValue, Path: "/", HttpOnly: true, Secure: false, SameSite: http.SameSiteStrictMode} //nolint:gosec // G124 false positive: cookie has all required security attributes
	w = doJSONRequest(t, server, http.MethodPost, "/api/v1/team?csrf_token="+csrfValue, body, nil,
		[]*http.Cookie{sessionCookie, csrfCookie})
	require.Equal(t, http.StatusOK, w.Code,
		"a cookie-authenticated write with a CSRF token must go through (body %q)", w.Body.String())

	members, err = server.db.GetActiveTeamMembers(ctx)
	require.NoError(t, err)
	assert.Len(t, members, 1, "the member was created")
}

// TestAPICSRF_BearerWriteIsUnaffected pins that the bearer path is
// untouched: an API client carries a token in the Authorization header,
// which no foreign origin can set, so it needs no CSRF token.
func TestAPICSRF_BearerWriteIsUnaffected(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	sessionToken := sessionTokenFor(t, server, "csrf-bearer@example.com", true)
	sessionCookie := &http.Cookie{Name: "session_token", Value: sessionToken, Path: "/", HttpOnly: true, Secure: false, SameSite: http.SameSiteLaxMode} //nolint:gosec // G124 false positive: cookie has all required security attributes
	bearer := generateBearerToken(t, server, sessionCookie, "csrf-bearer")

	// The protection is on for the write under test.
	t.Setenv("CSRF_ENABLED", "true")

	w := doJSONRequest(t, server, http.MethodPost, "/api/v1/team",
		map[string]any{"name": "Bearer User", "email": "bearer@example.com"},
		map[string]string{"Authorization": "Bearer " + bearer}, nil)
	require.Equal(t, http.StatusOK, w.Code,
		"a bearer write needs no CSRF token (body %q)", w.Body.String())
}

func TestAPIAuthDocsVsRuntime_BearerTokenAccepted(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	// 1) OpenAPI declares Bearer auth for team endpoints.
	w := doJSONRequest(t, server, http.MethodGet, "/openapi.json", nil, nil, nil)
	require.Equal(t, http.StatusOK, w.Code)

	var doc map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &doc))

	sec := findOperationSecurity(t, doc, "/api/v1/team", "get")
	require.NotEmpty(t, sec, "expected /api/v1/team GET to declare security")
	assert.True(t, securityDeclaresScheme(sec, "sessionAuth"), "expected sessionAuth in OpenAPI security")
	assert.True(t, securityDeclaresScheme(sec, "apiTokenAuth"), "expected apiTokenAuth in OpenAPI security")

	// 2) Without auth, endpoint is denied.
	w = doJSONRequest(t, server, http.MethodGet, "/api/v1/team", nil, nil, nil)
	assert.Equal(t, http.StatusUnauthorized, w.Code)

	// 3) With a valid session cookie, endpoint is allowed.
	ctx := context.Background()
	sessionToken, err := server.createTestSession(ctx)
	require.NoError(t, err)

	sessionCookie := &http.Cookie{Name: "session_token", Value: sessionToken, Path: "/", HttpOnly: true, Secure: false, SameSite: http.SameSiteLaxMode} //nolint:gosec // G124 false positive: cookie has all required security attributes
	w = doJSONRequest(t, server, http.MethodGet, "/api/v1/team", nil, nil, []*http.Cookie{sessionCookie})
	assert.Equal(t, http.StatusOK, w.Code)

	// 4) Generate a real API token (requires session).
	w = doJSONRequest(t, server, http.MethodPost, "/api/v1/tokens/generate", map[string]any{"name": "test"}, nil, []*http.Cookie{sessionCookie})
	require.Equal(t, http.StatusOK, w.Code)

	var tokenResp struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &tokenResp))
	require.NotEmpty(t, tokenResp.Token)

	// 5) Using that token as Bearer auth authenticates requests.
	w = doJSONRequest(t, server, http.MethodGet, "/api/v1/team", nil, map[string]string{"Authorization": "Bearer " + tokenResp.Token}, nil)
	assert.Equal(t, http.StatusOK, w.Code)
}
