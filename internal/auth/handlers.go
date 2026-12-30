package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/inful/madhatter/internal/notify"
	"github.com/inful/madhatter/internal/ratelimit"
)

const (
	// OAuthStateCookieMaxAge is the max age in seconds for the OAuth state cookie (5 minutes).
	oAuthStateCookieMaxAge = 300
)

// AuthManager coordinates authentication operations.
type AuthManager struct {
	providerFactory *ProviderFactory
	userService     *UserService
	sessionManager  *SessionManager
	notifier        notify.Notifier
	providers       map[string]Provider
}

// NewAuthManager creates a new authentication manager.
func NewAuthManager(
	providerFactory *ProviderFactory,
	userService *UserService,
	sessionManager *SessionManager,
) *AuthManager {
	return &AuthManager{
		providerFactory: providerFactory,
		userService:     userService,
		sessionManager:  sessionManager,
		providers:       make(map[string]Provider),
	}
}

// SetNotifier wires the application notifier so the auth callback
// can fan out user-pending-approval emails. nil disables that path
// (e.g. in tests that don't care about admin notification).
func (am *AuthManager) SetNotifier(n notify.Notifier) {
	am.notifier = n
}

// RegisterProvider registers an OAuth provider.
func (am *AuthManager) RegisterProvider(provider Provider) {
	am.providers[provider.Name()] = provider
}

// GetProvider returns a registered provider by name.
func (am *AuthManager) GetProvider(name string) (Provider, error) {
	provider, exists := am.providers[name]
	if !exists {
		return nil, ErrProviderNotFound
	}
	return provider, nil
}

// GetSessionManager returns the session manager.
func (am *AuthManager) GetSessionManager() *SessionManager {
	return am.sessionManager
}

// GetDevelopmentUsers returns selectable users for development-mode login.
func (am *AuthManager) GetDevelopmentUsers(ctx context.Context) ([]DevelopmentLoginUser, error) {
	provider, err := am.GetProvider("fake")
	if err != nil {
		if errors.Is(err, ErrProviderNotFound) {
			return nil, nil
		}

		return nil, err
	}

	type developmentUserLister interface {
		ListDevelopmentUsers(context.Context) ([]DevelopmentLoginUser, error)
	}

	lister, ok := provider.(developmentUserLister)
	if !ok {
		return nil, nil
	}

	return lister.ListDevelopmentUsers(ctx)
}

// HandleLogin initiates the OAuth2 flow.
func (am *AuthManager) HandleLogin(w http.ResponseWriter, r *http.Request) {
	providerName := chi.URLParam(r, "provider")
	if providerName == "" {
		http.Error(w, "Provider required", http.StatusBadRequest)
		return
	}

	provider, err := am.GetProvider(providerName)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Generate state parameter for CSRF protection
	state, err := generateStateToken()
	if err != nil {
		http.Error(w, "Failed to generate state", http.StatusInternalServerError)
		return
	}

	// Determine if the current request is using HTTPS (directly or via proxy)
	secure := IsSecureRequest(r)

	// Store state in cookie (short-lived). The cookie carries the
	// provider name next to the token: the callback takes the
	// provider from the query string, and a state minted for one
	// provider must not be usable to complete a callback for
	// another.
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // G124 false positive: cookie has all required security attributes (HttpOnly, Secure, SameSite); gosec source analysis cannot see through AddCookie call site
		Name:     "oauth_state",
		Value:    oauthStateCookieValue(providerName, state),
		Path:     "/auth/callback",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   oAuthStateCookieMaxAge,
	})

	// Redirect to provider
	authURL := provider.GetAuthURL(state)
	http.Redirect(w, r, authURL, http.StatusSeeOther)
}

// HandleCallback handles the OAuth2 callback.
//
//nolint:cyclop // Complex but necessary for OAuth2 flow
func (am *AuthManager) HandleCallback(w http.ResponseWriter, r *http.Request) {
	// Get state from cookie and query
	stateCookie, err := r.Cookie("oauth_state")
	if err != nil {
		http.Error(w, "Invalid state", http.StatusBadRequest)
		return
	}

	// The state cookie is single-use: clear it on every attempt, not
	// only on the successful one. Before this, a callback that failed
	// (a wrong code, a provider error) left the cookie in place, so
	// one captured state stayed valid for the whole cookie lifetime
	// and the callback could be replayed — or hammered — with it.
	am.clearOAuthStateCookie(w, r)

	// The state cookie carries the provider the state was minted for
	// next to the token itself.
	cookieProvider, cookieState, ok := splitOAuthStateCookie(stateCookie.Value)
	if !ok {
		http.Error(w, "Invalid state", http.StatusBadRequest)
		return
	}

	queryState := r.URL.Query().Get("state")
	if !validateState(cookieState, queryState) {
		http.Error(w, "State mismatch", http.StatusBadRequest)
		return
	}

	providerName := r.URL.Query().Get("provider")
	if providerName == "" {
		http.Error(w, "Provider required", http.StatusBadRequest)
		return
	}

	// The state was minted for one provider, and the provider is
	// named in the query string — so the two must agree. Without this
	// check a state captured for one provider could complete a
	// callback for another, and the code would be exchanged against
	// the wrong provider's token endpoint.
	if providerName != cookieProvider {
		http.Error(w, "State mismatch", http.StatusBadRequest)
		return
	}

	provider, err := am.GetProvider(providerName)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// The provider reports its own failures in the query string
	// ("error=access_denied&error_description=..."). Without this the
	// user who declined consent was told "Authorization code
	// required", which says nothing about what happened. Only the
	// error CODE is shown: the description is text the provider (or
	// anyone crafting a callback URL) controls.
	if providerErr := r.URL.Query().Get("error"); providerErr != "" {
		code := safeProviderErrorCode(providerErr)
		slog.WarnContext(r.Context(), "OAuth callback: the provider reported an error",
			"provider", providerName, "error", code)
		if code == "" {
			http.Error(w, "Authorization failed. Please try again.", http.StatusBadRequest)
			return
		}
		http.Error(w, "Authorization failed: "+code, http.StatusBadRequest)
		return
	}

	// Exchange code for token
	code := r.URL.Query().Get("code")
	if code == "" {
		http.Error(w, "Authorization code required", http.StatusBadRequest)
		return
	}

	ctx := r.Context()
	token, err := provider.ExchangeCode(ctx, code)
	if err != nil {
		// Security review finding #6: the upstream OAuth provider's
		// error message can include URLs, internal state, or stack
		// details an attacker can fingerprint. Log the full error
		// server-side and respond with a generic message; the
		// 502 status reflects "upstream service failed".
		slog.ErrorContext(ctx, "OAuth token exchange failed",
			"provider", providerName, "error", err)
		http.Error(w, "Authentication failed. Please try again later.", http.StatusBadGateway)
		return
	}

	// Get user info
	userInfo, err := provider.GetUserInfo(ctx, token)
	if err != nil {
		// Same hardening as ExchangeCode: log full, return generic.
		slog.ErrorContext(ctx, "OAuth user-info fetch failed",
			"provider", providerName, "error", err)
		http.Error(w, "Authentication failed. Please try again later.", http.StatusBadGateway)
		return
	}

	// Get or create user
	user, err := am.userService.GetOrCreateUser(ctx, userInfo, providerName)
	if err != nil {
		// DB errors: log full, return generic 500. Same principle
		// as the upstream-error branches — don't let schema names,
		// constraint names, or query fragments leak.
		slog.ErrorContext(ctx, "OAuth callback: failed to upsert user",
			"provider", providerName, "error", err)
		http.Error(w, "Internal server error.", http.StatusInternalServerError)
		return
	}

	// Pending or deactivated users are silently rejected. We do
	// NOT issue a session cookie, do NOT store the OAuth token
	// (no point caching credentials for a user who can't log in),
	// and clear the OAuth state cookie before rendering the
	// pending-approval page. The team's team_member row is
	// already created so the admin can see the user on the team
	// page; reactivating an existing team member is intentionally
	// skipped for pending users.
	if !IsUserActive(user) {
		// A deactivated account is not waiting for a decision: an
		// admin switched it off on purpose. The colleague gets the
		// truth, and the admins are NOT told a new user is waiting —
		// the mail pointed at a queue the person is not in.
		if user.DeactivatedAt.Valid {
			am.renderDeactivated(w, userInfo.Email, providerName, am.baseURL(r))
			return
		}
		if ensureErr := am.userService.EnsureTeamMember(ctx, user, userInfo, false); ensureErr != nil {
			if errors.Is(ensureErr, ErrAccountAddressConflict) {
				am.renderAccountConflict(w, userInfo.Email, providerName, am.baseURL(r))
				return
			}
			slog.ErrorContext(ctx, "OAuth callback: failed to ensure team member for pending user",
				"provider", providerName, "error", ensureErr)
			http.Error(w, "Internal server error.", http.StatusInternalServerError)
			return
		}
		am.notifyPendingApproval(ctx, user, providerName)
		am.renderPendingApproval(w, userInfo.Email, providerName, am.baseURL(r), pendingAwaitingApproval)
		return
	}

	if ensureErr := am.userService.EnsureTeamMember(ctx, user, userInfo, true); ensureErr != nil {
		if errors.Is(ensureErr, ErrAccountAddressConflict) {
			am.renderAccountConflict(w, userInfo.Email, providerName, am.baseURL(r))
			return
		}
		slog.ErrorContext(ctx, "OAuth callback: failed to ensure team member",
			"provider", providerName, "error", ensureErr)
		http.Error(w, "Internal server error.", http.StatusInternalServerError)
		return
	}

	// The provider's token is NOT stored.
	//
	// The app authenticated with it, read the user's profile with it
	// and issued a session from it. It never refreshed the token and
	// never called the provider with it again, so a stored token was a
	// credential for every member that nothing read: with
	// TOKEN_ENCRYPTION_KEY set, a copy of the database was a full
	// OAuth takeover of the team, and without it the key is random
	// per start, so the stored tokens were unreadable anyway.
	//
	// A feature that needs the token -- reading the user's groups, say
	// -- stores it then, and the key comes back with it.

	// Create session
	sessionToken, err := am.sessionManager.CreateSession(ctx, user.ID)
	if err != nil {
		slog.ErrorContext(ctx, "OAuth callback: failed to create session",
			"provider", providerName, "user_id", user.ID, "error", err)
		http.Error(w, "Internal server error.", http.StatusInternalServerError)
		return
	}

	// Set session cookie
	am.sessionManager.SetSessionCookie(w, sessionToken, IsSecureRequest(r))

	// Redirect to dashboard
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// clearOAuthStateCookie invalidates the OAuth state cookie. The
// callback calls it on every attempt, so a stale cookie from a
// different OAuth attempt can't satisfy a future callback and a
// captured state can't be replayed.
func (am *AuthManager) clearOAuthStateCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // G124 false positive: cookie has all required security attributes
		Name:     "oauth_state",
		Value:    "",
		Path:     "/auth/callback",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   IsSecureRequest(r),
		SameSite: http.SameSiteLaxMode,
	})
}

// validateState reports whether the OAuth callback's state
// query parameter matches the state cookie. The comparison uses
// crypto/subtle.ConstantTimeCompare so an attacker can't
// recover the cookie value byte-by-byte from response timing.
//
// Security review finding #5: the previous inline `!=` compare
// short-circuited on the first differing byte, leaking the
// position of the first mismatch in network timing. The
// constant-time fix wraps the comparison in subtle, but the
// helper also has to handle the length-mismatch case before
// reaching the compare — subtle.ConstantTimeCompare returns 0
// for different-length inputs (a length-based timing leak of
// its own), so we check the lengths first and only then run the
// content compare. Both checks together close the timing
// channel.
func validateState(cookie, query string) bool {
	if len(cookie) != len(query) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(cookie), []byte(query)) == 1
}

// oauthStateCookieValue builds the value stored in the OAuth state
// cookie: the provider the state was minted for and the random
// token, separated by a colon.
//
// The callback reads the provider from the query string, so the
// cookie has to carry the provider it was minted for — otherwise a
// state captured for one provider completes a callback for another.
// The token is base64url (no colon) and the provider name is a
// configured slug (no colon), so the first colon separates them.
func oauthStateCookieValue(provider, state string) string {
	return provider + ":" + state
}

// splitOAuthStateCookie splits the state cookie value back into the
// provider name and the token. It reports ok=false when the value
// does not have the expected shape — a cookie from an older version,
// or a forged one.
func splitOAuthStateCookie(value string) (provider, state string, ok bool) {
	provider, state, found := strings.Cut(value, ":")
	if !found || provider == "" || state == "" {
		return "", "", false
	}
	return provider, state, true
}

// safeProviderErrorCode returns the provider's OAuth error code when
// it is safe to put in a response body, and the empty string
// otherwise.
//
// The code arrives in the query string, so it is text the caller
// controls: only letters, digits, underscore, dash and dot are let
// through, and only up to 64 characters. The provider's
// error_description is never shown — it is free text that would end
// up verbatim in the browser.
func safeProviderErrorCode(code string) string {
	const maxLen = 64

	code = strings.TrimSpace(code)
	if code == "" || len(code) > maxLen {
		return ""
	}
	for _, r := range code {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '_', r == '-', r == '.':
		default:
			return ""
		}
	}
	return code
}

// baseURL derives the request's base URL (scheme + host) for use
// in the pending-approval page and notification emails. The scheme
// comes from the shared rule (RequestScheme), so a link names the
// origin the user is on.
//
// The host is the request's own host, unless the request came from a
// peer the deployment trusts as a proxy: the forwarded host is a
// claim, and a client that reaches the app directly can send one.
// The rule is the rate limiter's — TRUSTED_PROXY_CIDRS, and by default
// the loopback and the private network — so the app answers the same
// question the same way everywhere.
func (am *AuthManager) baseURL(r *http.Request) string {
	scheme := RequestScheme(r)
	host := r.Host
	if ratelimit.TrustedProxyPeer(r.RemoteAddr) {
		if forwarded := strings.TrimSpace(r.Header.Get("X-Forwarded-Host")); forwarded != "" {
			host = forwarded
		}
	}
	return scheme + "://" + host
}

// renderPendingApproval writes the pending-approval page to w.
// Always uses the embedded template (kept as a single source of truth
// for the user-facing copy). Errors are surfaced as a 500 so the user
// still gets a response rather than a blank screen.
func (am *AuthManager) renderPendingApproval(w http.ResponseWriter, email, provider, baseURL string, state pendingState) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusForbidden)
	if err := renderPendingApproval(nil, w, email, provider, baseURL, state); err != nil {
		http.Error(w, "failed to render pending approval page: "+err.Error(), http.StatusInternalServerError)
	}
}

// renderAccountConflict writes the "this person already has an
// account" page.
//
// The sign-in was refused because the member's address belongs to
// another login account — the same person signing in through a second
// provider, or the provider's user id changing. The colleague is told
// so, and told which address works.
func (am *AuthManager) renderAccountConflict(w http.ResponseWriter, email, provider, baseURL string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusForbidden)
	if err := renderPendingApproval(nil, w, email, provider, baseURL, pendingAccountConflict); err != nil {
		http.Error(w, "failed to render the account conflict page: "+err.Error(), http.StatusInternalServerError)
	}
}

// renderDeactivated writes the "your account has been deactivated"
// page to w. It is the same page as the pending-approval one, with
// the wording for an account an admin switched off.
func (am *AuthManager) renderDeactivated(w http.ResponseWriter, email, provider, baseURL string) {
	am.renderPendingApproval(w, email, provider, baseURL, pendingDeactivated)
}

// notifyPendingApproval fires the notifier event when a new
// pending user is created. Best-effort: failures are swallowed
// by the notifier (and ultimately the outbox), not propagated
// to the caller.
func (am *AuthManager) notifyPendingApproval(ctx context.Context, user *sqlc.User, providerName string) {
	if am.notifier == nil {
		return
	}
	createdAt := ""
	if user.CreatedAt.Valid {
		createdAt = user.CreatedAt.Time.Format(time.RFC3339)
	}
	am.notifier.UserPendingApproval(ctx, notify.UserPendingApprovalEvent{
		UserID:    user.ID,
		UserName:  user.Name,
		UserEmail: user.Email,
		Provider:  providerName,
		CreatedAt: createdAt,
	})
}

// HandleLogout handles user logout.
func (am *AuthManager) HandleLogout(w http.ResponseWriter, r *http.Request) {
	token, err := am.sessionManager.GetSessionCookie(r)
	if err == nil {
		_ = am.sessionManager.DestroySession(r.Context(), token)
	}
	am.sessionManager.ClearSessionCookie(w, IsSecureRequest(r))
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// HandleLoginView renders the login page.
func (am *AuthManager) HandleLoginView(w http.ResponseWriter, r *http.Request) {
	// Check if already logged in
	token, err := am.sessionManager.GetSessionCookie(r)
	if err == nil {
		_, err := am.sessionManager.ValidateSession(r.Context(), token)
		if err == nil {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
	}

	// Get available providers
	providers := am.providerFactory.ListProviders()

	// Simple HTML response
	w.Header().Set("Content-Type", "text/html")
	var html strings.Builder
	html.WriteString(`<!DOCTYPE html>
<html>
<head>
	   <title>Login - MadHatter</title>
	   <style>
	       body { font-family: system-ui; max-width: 600px; margin: 50px auto; padding: 20px; }
	       h1 { color: #333; }
	       .provider-list { list-style: none; padding: 0; }
	       .provider-item { margin: 10px 0; }
	       .provider-btn {
	           display: block;
	           width: 100%;
	           padding: 12px;
	           background: #0056b3;
	           color: white;
	           text-decoration: none;
	           border-radius: 4px;
	           text-align: center;
	       }
	       .provider-btn:hover { background: #004494; }
	   </style>
</head>
<body>
	   <h1>MadHatter Login</h1>
	   <p>Please select your authentication provider:</p>
	   <ul class="provider-list">
`)
	for _, provider := range providers {
		displayName := capitalizeProviderName(provider)
		fmt.Fprintf(&html, `        <li class="provider-item">
	           <a href="/auth/login/%s" class="provider-btn">Login with %s</a>
	       </li>
`, provider, displayName)
	}
	html.WriteString(`    </ul>
</body>
</html>`)
	_, _ = w.Write([]byte(html.String()))
}

// generateStateToken generates a cryptographically secure state token.
func generateStateToken() (string, error) {
	const tokenSize = 32
	bytes := make([]byte, tokenSize)
	if _, err := rand.Read(bytes); err != nil {
		return "", err
	}
	return base64.URLEncoding.EncodeToString(bytes), nil
}

// capitalizeProviderName returns a properly capitalised display name for a provider.
func capitalizeProviderName(provider string) string {
	switch strings.ToLower(provider) {
	case "forgejo":
		return "Forgejo"
	case "gitlab":
		return "GitLab"
	default:
		// Default: capitalise first letter
		if len(provider) == 0 {
			return provider
		}
		return strings.ToUpper(provider[:1]) + provider[1:]
	}
}
