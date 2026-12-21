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
	// Name is the browser's error name — "TypeError", "ReferenceError"
	// — and becomes the event's exception type, so the tracker shows
	// the failure the way the browser named it.
	Name string
	// Message is the browser's own message, e.g. "Cannot read
	// properties of undefined (reading 'id')".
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
// "frontend" and the platform "javascript", so a browser failure is
// distinguishable from a server failure at a glance — the SDK would
// otherwise file it as a Go failure, and a tracker that keeps the two
// apart would put it in the wrong bucket.
//
// The event carries the browser's own details and nothing from the
// request but the user agent.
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
	scope := hub.Scope()
	scope.SetTag("source", "frontend")
	if payload.UserID != "" {
		scope.SetUser(sentry.User{ID: payload.UserID})
	}
	scope.SetContext("browser", sentry.Context{
		"kind":       payload.Kind,
		"source":     payload.Source,
		"line":       payload.Line,
		"column":     payload.Column,
		"url":        payload.URL,
		"stack":      payload.Stack,
		"user_agent": payload.UserAgent,
	})

	exceptionType := payload.Name
	if exceptionType == "" {
		exceptionType = "BrowserError"
	}

	event := sentry.NewEvent()
	event.Level = sentry.LevelError
	event.Message = payload.Message
	event.Exception = []sentry.Exception{{
		Type:  exceptionType,
		Value: payload.Message,
	}}
	if payload.Source != "" {
		event.Exception[0].Stacktrace = &sentry.Stacktrace{Frames: []sentry.Frame{{
			Filename: payload.Source,
			Lineno:   payload.Line,
			Colno:    payload.Column,
		}}}
	}
	// The scope is applied here rather than by the capture, because
	// the SDK sets the platform to "go" and only then applies the
	// scope — so the platform has to be corrected in the modifier,
	// after it.
	event = scope.ApplyToEvent(event, nil, hub.Client())
	hub.Client().CaptureEvent(event, nil, withPlatform("javascript"))
}

// withPlatform is an event modifier that sets the event's platform.
//
// The SDK sets the platform to "go" for every event and applies the
// scope afterwards, so a browser failure would be filed as a Go
// failure — and a tracker that keeps the two apart would put it in
// the wrong bucket.
type withPlatform string

// ApplyToEvent sets the platform and returns the event.
func (p withPlatform) ApplyToEvent(event *sentry.Event, _ *sentry.EventHint, _ *sentry.Client) *sentry.Event {
	event.Platform = string(p)
	return event
}
