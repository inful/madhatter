package web

import (
	"context"
	"net/http"

	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
)

// pendingLeaveCountKey is the context key for the number of leave
// requests waiting for an admin's decision.
type pendingLeaveCountKey struct{}

// pendingLeaveCountMiddleware counts the leave requests that are
// waiting for a decision and puts the count in the request context,
// so the menu can show it next to the "Approve Leave" entry.
//
// The count is the size of the approval queue, so every admin sees
// the same number. The middleware is registered inside the
// authenticated route groups, after the auth middleware, so it can
// tell an admin from a member and only admins pay for the query.
//
// A page that cannot count the queue still renders — the badge is a
// nicety, and a failed count is not worth failing the page over.
func pendingLeaveCountMiddleware(db *database.DB) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			user, ok := auth.GetUserFromContext(ctx)
			if !ok || !auth.IsAdminSession(user) {
				next.ServeHTTP(w, r)
				return
			}
			proposals, err := db.ListLeaveProposalsByStatus(ctx, database.LeaveProposalStatusProposed)
			if err != nil {
				next.ServeHTTP(w, r)
				return
			}
			ctx = context.WithValue(ctx, pendingLeaveCountKey{}, len(proposals))
			r = r.WithContext(ctx)
			// The template helpers read the request the middleware
			// kept in flight, so the count has to travel on the
			// request they will read.
			setCurrentRequest(r)
			next.ServeHTTP(w, r)
		})
	}
}

// pendingLeaveCount returns the number of leave requests waiting for
// a decision, or zero when the count is not known.
func pendingLeaveCount() int {
	r := currentRequest.Load()
	if r == nil {
		return 0
	}
	count, _ := r.Context().Value(pendingLeaveCountKey{}).(int)
	return count
}
