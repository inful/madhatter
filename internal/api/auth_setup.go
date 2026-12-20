package api

import (
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
)

func setupAuth(db *database.DB, development bool) (*auth.AuthManager, *auth.Middleware, *auth.SessionManager, error) {
	if development {
		return setupDevelopmentAuth(db)
	}
	return setupProductionAuth(db)
}

// setupDevelopmentAuth wires the auth stack for --development mode.
// The fake provider lets the dev login page list every active user
// and pick one without going through a real OAuth round-trip.
//
// The user store lives in internal/auth, next to the fake provider it
// serves: it knows how to resolve a selection, and how to create the
// default development user on a fresh database.
func setupDevelopmentAuth(db *database.DB) (*auth.AuthManager, *auth.Middleware, *auth.SessionManager, error) {
	slog.Info("development mode: using fake OAuth provider")

	encryptor, err := auth.NewTokenEncryptor(false)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("failed to create token encryptor: %w", err)
	}

	fakeConfig := buildFakeProviderConfig()
	providerFactory := auth.NewProviderFactory(map[string]auth.ProviderConfig{
		"fake": fakeConfig,
	})
	userService := auth.NewUserService(db.GetQueries(), encryptor)
	sessionManager := auth.NewSessionManager(db.GetQueries(), auth.SessionExpiryDuration)
	authManager := auth.NewAuthManager(providerFactory, userService, sessionManager)
	authMiddleware := auth.NewMiddleware(sessionManager)

	store := auth.NewDevelopmentUserStore(db.GetQueries())
	fakeProvider := auth.NewFakeProviderWithUserStore(fakeConfig, store.Resolve, store.List)
	authManager.RegisterProvider(fakeProvider)

	return authManager, authMiddleware, sessionManager, nil
}

// buildFakeProviderConfig returns the static ProviderConfig used by
// the development fake OAuth provider. The values are meaningless —
// the dev login page bypasses the standard OAuth fields and reads
// the user's selection directly — but the provider still needs a
// valid config struct to register.
func buildFakeProviderConfig() auth.ProviderConfig {
	return auth.ProviderConfig{
		ClientID:     "dev-client-id",
		ClientSecret: "dev-client-secret", // #nosec G101
		RedirectURL:  "http://localhost:8080/auth/callback?provider=fake",
		AuthURL:      "/auth/fake/login",
		TokenURL:     "/auth/fake/token",
		UserInfoURL:  "/auth/fake/userinfo",
		Scope:        "read:user",
	}
}

func setupProductionAuth(db *database.DB) (*auth.AuthManager, *auth.Middleware, *auth.SessionManager, error) {
	authConfig := auth.LoadConfigFromEnv()

	usable, err := authConfig.Validate()
	switch {
	case err == nil:
		// Every configured provider is complete.
	case errors.Is(err, auth.ErrNoProvidersConfigured):
		// No OAuth at all: the server starts without authentication.
		// This is a deliberate, tested contract — a deployment that
		// has not set up OAuth yet still runs.
		slog.Warn("authentication disabled", "error", err)
		slog.Warn("the server will start without authentication; features requiring login will be unavailable")
		slog.Warn("to enable authentication, configure OAuth provider environment variables")
		return nil, nil, nil, nil
	case len(usable) == 0:
		// A provider is configured but broken, and none of them works.
		// Refuse to start: the alternative is serving the rota, the
		// team names and the birthdays to an anonymous visitor.
		return nil, nil, nil, fmt.Errorf("no usable OAuth provider configured: %w", err)
	default:
		// At least one provider is complete. Keep it, and say which
		// provider was dropped and why.
		slog.Warn("ignoring an incomplete OAuth provider", "error", err)
	}

	encryptor, err := auth.NewTokenEncryptor(true)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("failed to create token encryptor: %w", err)
	}

	providerFactory := auth.NewProviderFactory(usable)
	userService := auth.NewUserService(db.GetQueries(), encryptor)
	sessionManager := auth.NewSessionManager(db.GetQueries(), time.Duration(authConfig.Sessions.DurationHours)*time.Hour)

	authManager := auth.NewAuthManager(providerFactory, userService, sessionManager)
	authMiddleware := auth.NewMiddleware(sessionManager)

	for providerName := range usable {
		provider, err := providerFactory.Create(providerName)
		if err != nil {
			slog.Warn("failed to create auth provider", "provider", providerName, "error", err)
			continue
		}
		authManager.RegisterProvider(provider)
	}

	return authManager, authMiddleware, sessionManager, nil
}
