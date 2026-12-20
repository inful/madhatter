package auth

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

	usable, err := config.Validate()
	require.Error(t, err, "a provider without a client secret must not validate")
	assert.Empty(t, usable, "no provider is usable when the only one is incomplete")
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

	usable, err := config.Validate()
	require.NoError(t, err)
	assert.Len(t, usable, 1)
	assert.Contains(t, usable, "forgejo")
}

// TestValidate_OneBrokenProviderKeepsTheWorkingOne pins the rule that
// a misconfigured provider must not take the working ones down with
// it: one missing GITLAB_CLIENT_SECRET used to disable authentication
// for the whole app.
func TestValidate_OneBrokenProviderKeepsTheWorkingOne(t *testing.T) {
	config := &AuthConfig{
		Providers: map[string]ProviderConfig{
			"forgejo": {
				ClientID:     "id",
				ClientSecret: "secret",
				RedirectURL:  "http://localhost/auth/callback",
			},
			"gitlab": {ClientID: "id"},
		},
	}

	usable, err := config.Validate()
	require.Error(t, err, "the broken provider must be reported")
	assert.Contains(t, usable, "forgejo", "the complete provider stays usable")
	assert.NotContains(t, usable, "gitlab", "the incomplete provider is dropped")
}

// TestValidate_NoProvidersConfigured is the "this deployment has no
// OAuth at all" case. It is not a misconfiguration, so it has its own
// sentinel: the server starts without authentication, while a
// configured-but-broken provider refuses to start.
func TestValidate_NoProvidersConfigured(t *testing.T) {
	config := &AuthConfig{}

	usable, err := config.Validate()
	require.ErrorIs(t, err, ErrNoProvidersConfigured)
	assert.Empty(t, usable)
}

func TestSessionConfig_DefaultDuration(t *testing.T) {
	// The session duration the auth manager is built with is a day;
	// the constant is the single source of truth for it.
	assert.Equal(t, 24*time.Hour, time.Duration(defaultSessionDuration)*time.Hour)
}
