package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
)

// TestGitLabProvider_GetUserInfo_FallsBackToTheUsername pins the
// name fallback.
//
// GitLab's name is optional too, and the app refuses a member with
// an empty name (normalizeUserIdentity) — so without the fallback
// that person could never sign in.
func TestGitLabProvider_GetUserInfo_FallsBackToTheUsername(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		user := map[string]any{
			"id":         int64(9),
			"username":   "gitlabname",
			"name":       "",
			"email":      "user@example.com",
			"avatar_url": "https://example.com/avatar.jpg",
		}
		if err := json.NewEncoder(w).Encode(user); err != nil {
			t.Errorf("encode the user: %v", err)
		}
	}))
	defer server.Close()

	provider := NewGitLabProvider(ProviderConfig{
		ClientID:     "test-client",
		ClientSecret: "test-secret",
		RedirectURL:  "http://localhost/callback",
		AuthURL:      server.URL + "/oauth/authorize",
		TokenURL:     server.URL + "/oauth/token",
		UserInfoURL:  server.URL + "/api/v4/user",
		Scope:        "read_user",
	})

	userInfo, err := provider.GetUserInfo(context.Background(), &oauth2.Token{AccessToken: "test-token"})
	require.NoError(t, err)
	require.NotNil(t, userInfo)
	assert.Equal(t, "gitlabname", userInfo.Name,
		"a user with no display name falls back to the username")
	assert.Equal(t, "user@example.com", userInfo.Email)
}
