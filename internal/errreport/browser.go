package errreport

import (
	"context"

	"github.com/getsentry/sentry-go"
)

// BrowserError is a failure the browser reported.
//
// The browser's stack is not a Go stack, so it travels as text, and
// the location the browser gave — the file, the line and the column —
// becomes the event's frame. The tracker then groups the browser
// failures by where in the browser they happened, and the operator
// reads the browser's own stack in the event's context.
type BrowserError struct {
	// Kind is what the browser reported: "error",
	// "unhandledrejection", "htmx:sendError", "htmx:responseError"
	// or "htmx:timeout".
	Kind string
	// Message is the browser's own message, e.g. "TypeError: Cannot
	// read properties of undefined (reading 'id')".
	Message string
	// Source is the file the failure came from.
	Source string
	// Line and Column are where in that file it broke.
	Line   int
	Column int
	// URL is the page the failure happened on.
	URL string
	// Stack is the browser's stack, verbatim.
	Stack string
	// UserAgent is the browser's user agent.
	UserAgent string
	// UserID is the id of the signed-in colleague, when the browser
	// had a session. It tells the operator whose browser broke. The
	// name is not attached: the id is enough to find the colleague.
	UserID string
}

// CaptureBrowserError reports a failure the browser reported.
//
// It is a no-op when reporting is off. The event carries the tag
// "frontend", so a browser failure is distinguishable from a server
// failure at a glance, and it carries the browser's own details —
// nothing is taken from the request but the user agent.
func CaptureBrowserError(ctx context.Context, payload BrowserError) {
	if !Enabled() {
		return
	}
	hub := sentry.GetHubFromContext(ctx)
	if hub == nil {
		hub = sentry.CurrentHub()
	}
	if hub == nil {
		return
	}
	// A clone, so the tags and the context below land on this event
	// and not on every event that follows.
	hub = hub.Clone()
	hub.Scope().SetTag("source", "frontend")
	if payload.UserID != "" {
		hub.Scope().SetUser(sentry.User{ID: payload.UserID})
	}
	hub.Scope().SetContext("browser", sentry.Context{
		"kind":       payload.Kind,
		"source":     payload.Source,
		"line":       payload.Line,
		"column":     payload.Column,
		"url":        payload.URL,
		"stack":      payload.Stack,
		"user_agent": payload.UserAgent,
	})

	event := sentry.NewEvent()
	event.Level = sentry.LevelError
	event.Message = payload.Message
	event.Exception = []sentry.Exception{{
		Type:  "BrowserError",
		Value: payload.Message,
	}}
	if payload.Source != "" {
		event.Exception[0].Stacktrace = &sentry.Stacktrace{Frames: []sentry.Frame{{
			Filename: payload.Source,
			Lineno:   payload.Line,
			Colno:    payload.Column,
		}}}
	}
	hub.CaptureEvent(event)
}
