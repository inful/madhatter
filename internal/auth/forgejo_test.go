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

// TestForgejoProvider_GetUserInfo_FallsBackToTheLogin pins the name
// fallback.
//
// Forgejo's full_name is optional: a user who never filled the field
// in has an empty one. The app refuses a member with an empty name
// (normalizeUserIdentity), so without the fallback that person could
// never sign in — the callback answered 500 every time.
func TestForgejoProvider_GetUserInfo_FallsBackToTheLogin(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		user := map[string]any{
			"id":         int64(7),
			"login":      "loginname",
			"full_name":  "",
			"email":      "user@example.com",
			"avatar_url": "https://example.com/avatar.png",
		}
		if err := json.NewEncoder(w).Encode(user); err != nil {
			t.Errorf("encode the user: %v", err)
		}
	}))
	defer server.Close()

	provider := NewForgejoProvider(ProviderConfig{
		ClientID:     "test-client",
		ClientSecret: "test-secret",
		RedirectURL:  "http://localhost/callback",
		AuthURL:      server.URL + "/login/oauth/authorize",
		TokenURL:     server.URL + "/login/oauth/access_token",
		UserInfoURL:  server.URL + "/api/v1/user",
		Scope:        "read:user",
	})

	userInfo, err := provider.GetUserInfo(context.Background(), &oauth2.Token{AccessToken: "test-token"})
	require.NoError(t, err)
	require.NotNil(t, userInfo)
	assert.Equal(t, "loginname", userInfo.Name,
		"a user with no display name falls back to the login")
	assert.Equal(t, "user@example.com", userInfo.Email)
}
