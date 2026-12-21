package api

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/inful/madhatter/internal/errreport"
)

// The API's error responses carry the internal failure out of the
// body and into the log.
//
// huma's variadic error argument lands in the response: every
// `huma.Error4xx/5xx(msg, err)` turns err into an ErrorDetail whose
// Message is err.Error(), and the details are written into the
// `errors` array of the problem+json body. A raw SQLite error
// therefore told any authenticated caller the schema — "UNIQUE
// constraint failed: leave_proposals.member_id,
// leave_proposals.start_date (2067)" — which is the same fingerprint
// surface the web layer already closed (see web.httpError). The
// helpers below keep the message the operator wrote and drop the
// error from the body.
//
// The internal error is not lost: it is logged server-side and
// reported to the error tracker, so the operator sees the constraint
// name and the query in the tracker and in the log, and the client
// sees only the message.

// internalError logs a server-side failure and returns the 500 the
// client gets. The body carries the message and nothing else.
func internalError(ctx context.Context, msg string, err error) huma.StatusError {
	if err != nil {
		slog.ErrorContext(ctx, msg, "status", http.StatusInternalServerError, "error", err)
		// The event carries the real cause — the constraint name, the
		// query — which the public response deliberately does not. The
		// middleware's status check sees the flag this sets and does
		// not report the same failure twice.
		errreport.Capture(ctx, err)
	}
	return huma.Error500InternalServerError(msg)
}

// badRequest logs a caller-fixable failure and returns the 400 the
// client gets. The body carries the message and nothing else: the
// detail behind it is a validation error, and echoing it would put
// the caller's own input (or the shape of the parser that rejected
// it) into the response.
func badRequest(ctx context.Context, msg string, err error) huma.StatusError {
	if err != nil {
		slog.WarnContext(ctx, msg, "status", http.StatusBadRequest, "error", err)
	}
	return huma.Error400BadRequest(msg)
}
