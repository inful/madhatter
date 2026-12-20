package web

import (
	"context"
	"net/http"

	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
)

// pendingLeaveCountKey is the context key for the number of leave
// requests waiting for a decision.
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
			// The badge needs the size of the queue, not its
			// contents: counting in SQL avoids loading every
			// proposed row on every admin page view.
			count, err := db.CountLeaveProposalsByStatus(ctx, database.LeaveProposalStatusProposed)
			if err != nil {
				next.ServeHTTP(w, r)
				return
			}
			ctx = context.WithValue(ctx, pendingLeaveCountKey{}, int(count))
			r = r.WithContext(ctx)
			// The template layer reads the count from the writer the
			// middleware carries, so the count has to travel there.
			if rw, ok := w.(*requestWriter); ok {
				rw.pendingLeaveCount = int(count)
			}
			next.ServeHTTP(w, r)
		})
	}
}

// pendingLeaveCount returns the number of leave requests waiting for
// a decision, or zero when the count is not known. The count is in
// the page's data map, which the template layer fills with the values
// of the request being rendered.
func pendingLeaveCount(data map[string]any) int {
	count, _ := data["PendingLeaveCount"].(int)
	return count
}
