package rota

import (
	"context"

	"github.com/inful/madhatter/internal/notify"
)

// CoverSink is the one method of the production notifier the engine
// needs: the cover event. It is a narrow interface so the caller can
// pass any notifier that can emit the event — the ChannelNotifier, or
// a handler that resolves its notifier at call time.
type CoverSink interface {
	CoverAssigned(ctx context.Context, e notify.CoverEvent)
}

// CoverNotifierAdapter bridges the engine's local CoverEvent to the
// production notify.CoverEvent. The two event types live in different
// packages to keep the import graph acyclic, so this adapter is the
// seam where the fields are translated.
type CoverNotifierAdapter struct {
	sink CoverSink
}

// NewCoverNotifier returns a CoverNotifier that forwards the engine's
// cover events to the production notifier.
func NewCoverNotifier(sink CoverSink) *CoverNotifierAdapter {
	return &CoverNotifierAdapter{sink: sink}
}

// CoverAssigned implements CoverNotifier.
func (a *CoverNotifierAdapter) CoverAssigned(ctx context.Context, e CoverEvent) {
	a.sink.CoverAssigned(ctx, notify.CoverEvent{
		LeaveID:         e.LeaveID,
		LeaveMemberID:   e.LeaveMemberID,
		LeaveMemberName: e.LeaveMemberName,
		CoverMemberID:   e.CoverMemberID,
		CoverMemberName: e.CoverMemberName,
		StartDate:       e.StartDate,
		EndDate:         e.EndDate,
		ResolvedBy:      e.ResolvedBy,
	})
}
