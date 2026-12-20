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

	"github.com/inful/madhatter/internal/notify"
)

// TestUnsubscribe_OneClickPostIsNotRefused pins the RFC 8058 one-click
// path. Every email carries `List-Unsubscribe-Post:
// List-Unsubscribe=One-Click`, and a mail client that honors it POSTs
// to the URL instead of opening a browser. That POST carries no CSRF
// cookie and no form field, so the CSRF middleware refused it with 403
// "CSRF token missing." — the client ignored the 403, the member
// believed they had unsubscribed, and the mail kept coming.
//
// The HMAC token in the query string is the only auth on this path and
// there is no session to forge, so the check is skipped for it.
func TestUnsubscribe_OneClickPostIsNotRefused(t *testing.T) {
	t.Parallel()
	h, db, memberID := newUnsubscribeHandler(t)

	token := notify.NewUnsubscribeToken(memberID, testUnsubscribeSecret).String()

	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost,
		"/unsubscribe?token="+token, nil)
	rr := httptest.NewRecorder()
	h.Router().ServeHTTP(rr, req)

	require.Equal(t, http.StatusOK, rr.Code,
		"the one-click POST must not be refused; body: %s", rr.Body.String())
	assert.Contains(t, rr.Body.String(), "You've been unsubscribed")

	enabled, err := db.IsNotificationEmailEnabled(context.Background(), memberID)
	require.NoError(t, err)
	assert.False(t, enabled, "the member must be unsubscribed")
}

// TestUnsubscribe_ResumePostStillNeedsCSRF is the other half of the
// exemption: /unsubscribe/resume is a POST and a state change (it
// re-enables the notifications), so it keeps its CSRF protection. The
// exemption is for the one-click path only.
func TestUnsubscribe_ResumePostStillNeedsCSRF(t *testing.T) {
	t.Parallel()
	h, db, memberID := newUnsubscribeHandler(t)

	// The member is unsubscribed: the resume POST would flip them back.
	now := time.Now().UTC()
	require.NoError(t, db.SetNotificationEmailEnabled(context.Background(), memberID, false, &now))

	token := notify.NewUnsubscribeToken(memberID, testUnsubscribeSecret).String()
	form := url.Values{}
	form.Set("token", token)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost,
		"/unsubscribe/resume", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	h.Router().ServeHTTP(rr, req)

	require.Equal(t, http.StatusForbidden, rr.Code,
		"the resume POST must keep its CSRF protection; body: %s", rr.Body.String())

	enabled, err := db.IsNotificationEmailEnabled(context.Background(), memberID)
	require.NoError(t, err)
	assert.False(t, enabled, "a refused resume must not re-enable the member")
}
