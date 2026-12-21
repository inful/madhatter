package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/errreport"
)

// maxBrowserErrorBody is the biggest body the browser endpoint
// accepts. A browser failure is a message and a stack; anything
// bigger is not one.
const maxBrowserErrorBody = 8 << 10 // 8 KB

// browserErrorPayload is what the browser posts.
//
// Only these fields are read. Everything else in the body is ignored
// and never forwarded, so a crafted payload cannot smuggle anything
// into the tracker — a cookie, a form value, a secret from the page.
type browserErrorPayload struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Message string `json:"message"`
	Source  string `json:"source"`
	Line    int    `json:"line"`
	Column  int    `json:"column"`
	URL     string `json:"url"`
	Stack   string `json:"stack"`
}

// handleBrowserError receives a failure the browser reported and
// forwards it to the error tracker.
//
// The endpoint is public: a failure on the login page happens before
// there is a session, and that is exactly the failure nobody would
// otherwise hear about. Being public, it is guarded by a per-client
// rate limit and a body size cap, and it forwards a fixed set of
// fields and nothing else.
//
// It answers 202: the browser must not wait for the tracker.
func (h *Handler) handleBrowserError(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBrowserErrorBody)

	var payload browserErrorPayload
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
			http.Error(w, "request body too large.", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "invalid request body.", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(payload.Message) == "" {
		http.Error(w, "invalid request body.", http.StatusBadRequest)
		return
	}

	// The user id, when the browser is signed in: it tells the
	// operator which colleague hit the failure. A failure on the
	// login page has no session, and says so by not having one.
	userID := ""
	if user, ok := auth.GetUserFromContext(r.Context()); ok && user != nil {
		userID = user.UserID
	}

	errreport.CaptureBrowserError(r.Context(), errreport.BrowserError{
		Kind:      payload.Kind,
		Name:      payload.Name,
		Message:   payload.Message,
		Source:    payload.Source,
		Line:      payload.Line,
		Column:    payload.Column,
		URL:       payload.URL,
		Stack:     payload.Stack,
		UserAgent: r.UserAgent(),
		UserID:    userID,
	})
	w.WriteHeader(http.StatusAccepted)
}
