package auth

import (
	"errors"
	"fmt"
	"os"

	"github.com/inful/madhatter/internal/envutil"
)

const (
	defaultSessionDuration = 24
)

// AuthConfig represents the authentication configuration.
type AuthConfig struct {
	Providers map[string]ProviderConfig
	Sessions  SessionConfig
}

// SessionConfig represents session-related settings.
type SessionConfig struct {
	DurationHours int
	CookieName    string
	SecretKey     string
}

// ProviderConfig represents OAuth provider configuration.
type ProviderConfig struct {
	ClientID     string
	ClientSecret string
	RedirectURL  string
	AuthURL      string
	TokenURL     string
	UserInfoURL  string
	Scope        string
	AllowedGroup string // Optional: For GitLab, restrict to group members
}

// LoadConfigFromEnv loads configuration from environment variables.
// This is useful for containerized deployments.
func LoadConfigFromEnv() *AuthConfig {
	config := &AuthConfig{
		Providers: make(map[string]ProviderConfig),
		Sessions: SessionConfig{
			DurationHours: defaultSessionDuration,
			CookieName:    "session_token",
			SecretKey:     os.Getenv("SESSION_SECRET"),
		},
	}

	// Load Forgejo config from env
	if clientID := os.Getenv("FORGEJO_CLIENT_ID"); clientID != "" {
		config.Providers["forgejo"] = ProviderConfig{
			ClientID:     clientID,
			ClientSecret: os.Getenv("FORGEJO_CLIENT_SECRET"),
			RedirectURL:  os.Getenv("FORGEJO_REDIRECT_URL"),
			AuthURL:      envutil.String("FORGEJO_AUTH_URL", "/login/oauth/authorize"),
			TokenURL:     envutil.String("FORGEJO_TOKEN_URL", "/login/oauth/access_token"),
			UserInfoURL:  envutil.String("FORGEJO_USERINFO_URL", "/api/v1/user"),
			Scope:        envutil.String("FORGEJO_SCOPE", "read:user"),
		}
	}

	// Load GitLab config from env
	if clientID := os.Getenv("GITLAB_CLIENT_ID"); clientID != "" {
		// Default scope is read_user, but if group restriction is used, read_api is also needed
		defaultScope := "read_user"
		if os.Getenv("GITLAB_ALLOWED_GROUP") != "" {
			defaultScope = "read_api read_user"
		}
		config.Providers["gitlab"] = ProviderConfig{
			ClientID:     clientID,
			ClientSecret: os.Getenv("GITLAB_CLIENT_SECRET"),
			RedirectURL:  os.Getenv("GITLAB_REDIRECT_URL"),
			AuthURL:      envutil.String("GITLAB_AUTH_URL", "https://gitlab.com/oauth/authorize"),
			TokenURL:     envutil.String("GITLAB_TOKEN_URL", "https://gitlab.com/oauth/token"),
			UserInfoURL:  envutil.String("GITLAB_USERINFO_URL", "https://gitlab.com/api/v4/user"),
			Scope:        envutil.String("GITLAB_SCOPE", defaultScope),
			AllowedGroup: os.Getenv("GITLAB_ALLOWED_GROUP"),
		}
	}

	return config
}

// Validate checks if the configuration is valid.
func (c *AuthConfig) Validate() error {
	if len(c.Providers) == 0 {
		return errors.New(
			"no OAuth providers configured. Please set at least one of the following environment variables:\n\n" +
				"For Forgejo:\n" +
				"  - FORGEJO_CLIENT_ID\n" +
				"  - FORGEJO_CLIENT_SECRET\n" +
				"  - FORGEJO_REDIRECT_URL\n\n" +
				"For GitLab:\n" +
				"  - GITLAB_CLIENT_ID\n" +
				"  - GITLAB_CLIENT_SECRET\n" +
				"  - GITLAB_REDIRECT_URL\n\n" +
				"Optional environment variables:\n" +
				"  - FORGEJO_AUTH_URL (default: /login/oauth/authorize)\n" +
				"  - FORGEJO_TOKEN_URL (default: /login/oauth/access_token)\n" +
				"  - FORGEJO_USERINFO_URL (default: /api/v1/user)\n" +
				"  - FORGEJO_SCOPE (default: read:user)\n" +
				"  - GITLAB_AUTH_URL (default: https://gitlab.com/oauth/authorize)\n" +
				"  - GITLAB_TOKEN_URL (default: https://gitlab.com/oauth/token)\n" +
				"  - GITLAB_USERINFO_URL (default: https://gitlab.com/api/v4/user)\n" +
				"  - GITLAB_SCOPE (default: read_user, or read_api read_user if GITLAB_ALLOWED_GROUP is set)\n" +
				"  - GITLAB_ALLOWED_GROUP (optional: restrict to group members, e.g., myorg/mygroup)\n\n" +
				"See AUTH_SETUP.md for detailed configuration instructions",
		)
	}

	for name := range c.Providers {
		provider := c.Providers[name]
		if provider.ClientID == "" {
			return fmt.Errorf("provider %s: client_id is required", name)
		}
		if provider.ClientSecret == "" {
			return fmt.Errorf("provider %s: client_secret is required", name)
		}
		if provider.RedirectURL == "" {
			return fmt.Errorf("provider %s: redirect_url is required", name)
		}
	}

	return nil
}
