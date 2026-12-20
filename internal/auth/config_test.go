package auth

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestLoadConfigFromEnv_NoProviders(t *testing.T) {
	t.Setenv("FORGEJO_CLIENT_ID", "")
	t.Setenv("GITLAB_CLIENT_ID", "")

	config := LoadConfigFromEnv()

	assert.Empty(t, config.Providers)
	assert.Equal(t, defaultSessionDuration, config.Sessions.DurationHours)
	assert.Equal(t, "session_token", config.Sessions.CookieName)
}

func TestLoadConfigFromEnv_Forgejo(t *testing.T) {
	t.Setenv("FORGEJO_CLIENT_ID", "forgejo-id")
	t.Setenv("FORGEJO_CLIENT_SECRET", "forgejo-secret")
	t.Setenv("FORGEJO_REDIRECT_URL", "http://localhost/auth/callback")
	t.Setenv("GITLAB_CLIENT_ID", "")

	config := LoadConfigFromEnv()

	provider, ok := config.Providers["forgejo"]
	assert.True(t, ok, "the forgejo provider must be configured")
	assert.Equal(t, "forgejo-id", provider.ClientID)
	assert.Equal(t, "forgejo-secret", provider.ClientSecret)
	assert.Equal(t, "http://localhost/auth/callback", provider.RedirectURL)
	assert.Equal(t, "/login/oauth/authorize", provider.AuthURL)
	assert.Equal(t, "/login/oauth/access_token", provider.TokenURL)
	assert.Equal(t, "/api/v1/user", provider.UserInfoURL)
	assert.Equal(t, "read:user", provider.Scope)
}

func TestLoadConfigFromEnv_GitLab(t *testing.T) {
	t.Setenv("FORGEJO_CLIENT_ID", "")
	t.Setenv("GITLAB_CLIENT_ID", "gitlab-id")
	t.Setenv("GITLAB_CLIENT_SECRET", "gitlab-secret")
	t.Setenv("GITLAB_REDIRECT_URL", "http://localhost/auth/callback")

	config := LoadConfigFromEnv()

	provider, ok := config.Providers["gitlab"]
	assert.True(t, ok, "the gitlab provider must be configured")
	assert.Equal(t, "gitlab-id", provider.ClientID)
	assert.Equal(t, "https://gitlab.com/oauth/authorize", provider.AuthURL)
	assert.Equal(t, "https://gitlab.com/oauth/token", provider.TokenURL)
	assert.Equal(t, "https://gitlab.com/api/v4/user", provider.UserInfoURL)
}

func TestValidate_RequiresProviderCredentials(t *testing.T) {
	config := &AuthConfig{
		Providers: map[string]ProviderConfig{
			"forgejo": {ClientID: "id"},
		},
	}

	err := config.Validate()
	assert.Error(t, err, "a provider without a client secret must not validate")
}

func TestValidate_AcceptsCompleteProvider(t *testing.T) {
	config := &AuthConfig{
		Providers: map[string]ProviderConfig{
			"forgejo": {
				ClientID:     "id",
				ClientSecret: "secret",
				RedirectURL:  "http://localhost/auth/callback",
			},
		},
	}

	assert.NoError(t, config.Validate())
}

func TestSessionConfig_DefaultDuration(t *testing.T) {
	// The session duration the auth manager is built with is a day;
	// the constant is the single source of truth for it.
	assert.Equal(t, 24*time.Hour, time.Duration(defaultSessionDuration)*time.Hour)
}
