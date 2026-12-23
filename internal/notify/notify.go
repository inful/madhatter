package notify

import (
	"context"
)

// Notifier is the public API producer code uses. Every method is
// non-blocking from the caller's perspective: the production
// implementation (ChannelNotifier) writes to the outbox, and the
// worker dispatches the rows later.
//
// Methods NEVER return an error. Failures land in the outbox, the worker
// retries, and any unrecoverable situation is logged. This keeps swap
// accept / WFH approve / leave cover flows from failing just because
// SMTP is down.
type Notifier interface {
	SwapRequested(ctx context.Context, e SwapEvent)
	SwapAccepted(ctx context.Context, e SwapEvent)
	SwapRejected(ctx context.Context, e SwapEvent)
	SwapCancelled(ctx context.Context, e SwapEvent)
	WFHStateChanged(ctx context.Context, e WFHEvent)
	CoverAssigned(ctx context.Context, e CoverEvent)
	UserPendingApproval(ctx context.Context, e UserPendingApprovalEvent)
	LeaveApproved(ctx context.Context, e LeaveEvent)
	LeaveDenied(ctx context.Context, e LeaveEvent)
}

// CoverSink is the one method of the Notifier interface the rota
// engine needs: the cover event. It is a narrow interface so the
// engine can be wired to a handler that emits only that event — the
// web layer's handler, for one.
type CoverSink interface {
	CoverAssigned(ctx context.Context, e CoverEvent)
}

// RecipientResolver turns a member_id into a recipient. The production
// resolver looks up team_members.email; the test resolver can return
// canned values.
//
// EmailEnabled is a separate hook so the production resolver can
// consult notification_preferences (a small per-event cache cost)
// without the test resolver having to implement the lookup. The
// zero-value behavior is "enabled" so resolvers that only implement
// ResolveByID continue to work.
//
// ListActiveAdmins returns the (id, name) of every active admin.
// It is used by events that fan out to the admin group rather
// than to a single recipient (e.g. a new user awaiting approval).
// Resolvers that don't model admins can return an empty slice.
type RecipientResolver interface {
	ResolveByID(ctx context.Context, memberID string) (email, name string, err error)
	// EmailEnabled returns false when the member has unsubscribed
	// from email notifications. Implementations that don't track
	// preferences can leave this at the default (return true).
	EmailEnabled(ctx context.Context, memberID string) (bool, error)
	ListActiveAdmins(ctx context.Context) ([]AdminRef, error)
}

// AdminRef identifies an active admin for fan-out events.
type AdminRef struct {
	ID   string
	Name string
}
