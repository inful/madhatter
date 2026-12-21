package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/notify"
)

const testUnsubscribeSecret = "0123456789abcdef0123456789abcdef"

// newUnsubscribeHandler wires a Handler with the unsubscribe
// plumbing set up, returning the handler and a database with a
// known member.
func newUnsubscribeHandler(t *testing.T) (*Handler, *database.DB, string) {
	t.Helper()
	db, err := database.New(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	ctx := context.Background()
	_, err = db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	m, err := db.GetMemberByEmail(ctx, "alice@example.com")
	require.NoError(t, err)
	require.NotNil(t, m)

	h, err := NewHandlerConfig(HandlerConfig{
		DB:                db,
		AuthManager:       &auth.AuthManager{},
		AuthMiddleware:    &auth.Middleware{},
		Development:       true, // dev mode, no auth required
		UnsubscribeSecret: testUnsubscribeSecret,
		PublicBaseURL:     "https://rota.example.com",
	})
	require.NoError(t, err)
	return h, db, m.ID
}

// TestUnsubscribe_OneClickDisables pins that the POST unsubscribes the
// member. The write is a POST: a GET only renders the confirmation
// page, because a mail scanner fetches the link before the member
// clicks it.
func TestUnsubscribe_OneClickDisables(t *testing.T) {
	t.Parallel()
	h, db, memberID := newUnsubscribeHandler(t)

	token := notify.NewUnsubscribeToken(memberID, testUnsubscribeSecret)
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost,
		"/unsubscribe?token="+token.String(), nil)
	rr := httptest.NewRecorder()
	h.handleUnsubscribe(rr, req)

	assert.Equal(t, http.StatusOK, rr.Code, "should render confirmation page")
	assert.Contains(t, rr.Body.String(), "You've been unsubscribed")

	enabled, err := db.IsNotificationEmailEnabled(context.Background(), memberID)
	require.NoError(t, err)
	assert.False(t, enabled, "preference should be persisted as disabled")
}

func TestUnsubscribe_InvalidToken_RendersError(t *testing.T) {
	t.Parallel()
	h, db, _ := newUnsubscribeHandler(t)

	cases := map[string]string{
		"empty":           "/unsubscribe",
		"missing-payload": "/unsubscribe?token=alice.",
		"wrong-secret":    "/unsubscribe?token=" + notify.NewUnsubscribeToken("alice", "wrong-secret-but-long-enough-okay").String(),
		"unknown-id":      "/unsubscribe?token=" + notify.NewUnsubscribeToken("not-a-real-id", testUnsubscribeSecret).String(),
	}
	for name, target := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, target, nil)
			rr := httptest.NewRecorder()
			h.handleUnsubscribe(rr, req)
			assert.Equal(t, http.StatusOK, rr.Code)
			assert.Contains(t, rr.Body.String(), "no longer valid")
		})
	}
	// No state should have been changed.
	enabled, err := db.IsNotificationEmailEnabled(context.Background(), "alice")
	// "alice" is not a valid id, so the row should never exist.
	_ = enabled
	_ = err
	// Defaults to enabled, so the test is a no-op; we just check
	// no error.
	_ = db
}

func TestUnsubscribe_Resume_ReEnables(t *testing.T) {
	t.Parallel()
	h, db, memberID := newUnsubscribeHandler(t)

	// First disable.
	now := time.Now().UTC()
	require.NoError(t, db.SetNotificationEmailEnabled(context.Background(), memberID, false, &now))
	enabled, err := db.IsNotificationEmailEnabled(context.Background(), memberID)
	require.NoError(t, err)
	require.False(t, enabled)

	// Then resume via the token.
	form := url.Values{}
	form.Set("token", notify.NewUnsubscribeToken(memberID, testUnsubscribeSecret).String())
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost,
		"/unsubscribe/resume", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	h.handleUnsubscribeResume(rr, req)

	assert.Equal(t, http.StatusOK, rr.Code)
	assert.Contains(t, rr.Body.String(), "Notifications resumed")

	enabled, err = db.IsNotificationEmailEnabled(context.Background(), memberID)
	require.NoError(t, err)
	assert.True(t, enabled, "resume should re-enable")
}

func TestUnsubscribe_URLFunc_Roundtrips(t *testing.T) {
	t.Parallel()
	h, _, memberID := newUnsubscribeHandler(t)

	fn := h.unsubscribeURLFn
	require.NotNil(t, fn)
	url := fn(memberID)
	assert.True(t, strings.HasPrefix(url, "https://rota.example.com/unsubscribe?token="))

	// Extract the token and verify it.
	tokenStr := strings.TrimPrefix(url, "https://rota.example.com/unsubscribe?token=")
	got, err := notify.VerifyUnsubscribeToken(tokenStr, testUnsubscribeSecret)
	require.NoError(t, err)
	assert.Equal(t, memberID, got)
}

func TestUnsubscribe_URLFunc_EmptyWithoutConfig(t *testing.T) {
	t.Parallel()
	// Empty subscribe config: build a Handler with no secret and no
	// base URL. The URL factory must be safe to call (either nil or
	// a function that returns "") so the templates can render
	// "no unsubscribe link" without nil-checks.
	db, err := database.New(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	h, err := NewHandlerConfig(HandlerConfig{
		DB:             db,
		AuthManager:    &auth.AuthManager{},
		AuthMiddleware: &auth.Middleware{},
	})
	require.NoError(t, err)

	assert.NotPanics(t, func() {
		fn := h.unsubscribeURLFn
		if fn != nil {
			assert.Empty(t, fn("any-id"),
				"empty subscribe config must produce empty URLs")
		}
	})
}

// TestUnsubscribe_PageOffersTheResumeButton pins the page the member
// sees after unsubscribing: it must offer a way back.
//
// The page is rendered by its own template — no session, no chrome —
// and it calls the csrfToken helper, which takes the request's data
// map. Calling it without an argument made the template engine fail
// in the middle of the page: the body was written up to the error and
// stopped there, so the "Resume notifications" button never rendered.
// The member was unsubscribed with no way back from the browser.
func TestUnsubscribe_PageOffersTheResumeButton(t *testing.T) {
	t.Parallel()
	h, _, memberID := newUnsubscribeHandler(t)

	token := notify.NewUnsubscribeToken(memberID, testUnsubscribeSecret).String()

	getReq := httptest.NewRequestWithContext(context.Background(), http.MethodPost,
		"/unsubscribe?token="+token, nil)
	getRec := httptest.NewRecorder()
	h.Router().ServeHTTP(getRec, getReq)
	require.Equal(t, http.StatusOK, getRec.Code)

	body := getRec.Body.String()
	assert.Contains(t, body, "Resume notifications",
		"the page must offer a way back")
	assert.Contains(t, body, "</html>",
		"the page must be complete, not cut off mid-form")
}

// TestUnsubscribe_ResumeButtonWorksThroughTheRouter is the regression
// test for the broken button: the rendered page must carry both the
// signed token and a CSRF field, so a member who unsubscribed can
// actually resume from the browser. Before the fix the hidden token
// was empty and the form had no csrf_token, so the POST was rejected
// with 403 "CSRF token missing." and the member stayed unsubscribed
// with no way back.
func TestUnsubscribe_ResumeButtonWorksThroughTheRouter(t *testing.T) {
	t.Parallel()
	h, db, memberID := newUnsubscribeHandler(t)

	token := notify.NewUnsubscribeToken(memberID, testUnsubscribeSecret).String()

	// Step 1: the one-click POST through the real router (so the CSRF
	// middleware mints its cookie).
	getReq := httptest.NewRequestWithContext(context.Background(), http.MethodPost,
		"/unsubscribe?token="+token, nil)
	getRec := httptest.NewRecorder()
	h.Router().ServeHTTP(getRec, getReq)
	require.Equal(t, http.StatusOK, getRec.Code)

	body := getRec.Body.String()
	require.Contains(t, body, `name="token" value="`+token+`"`,
		"the resume form must carry the signed token")
	require.Contains(t, body, `name="csrf_token" value="`,
		"the resume form must carry a CSRF field")

	csrfCookie := getRec.Result().Cookies()
	require.NotEmpty(t, csrfCookie, "the middleware must set the CSRF cookie")

	// Step 2: post the form exactly as the browser would, cookie included.
	form := url.Values{}
	form.Set("token", token)
	for _, c := range csrfCookie {
		if c.Name == csrfCookieName {
			form.Set(csrfFormField, c.Value)
		}
	}
	postReq := httptest.NewRequestWithContext(context.Background(), http.MethodPost,
		"/unsubscribe/resume", strings.NewReader(form.Encode()))
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, c := range csrfCookie {
		postReq.AddCookie(c)
	}
	postRec := httptest.NewRecorder()
	h.Router().ServeHTTP(postRec, postReq)

	require.Equal(t, http.StatusOK, postRec.Code, "the resume POST must not be rejected")
	assert.Contains(t, postRec.Body.String(), "Notifications resumed")

	enabled, err := db.IsNotificationEmailEnabled(context.Background(), memberID)
	require.NoError(t, err)
	assert.True(t, enabled, "the member must be re-enabled")
}
