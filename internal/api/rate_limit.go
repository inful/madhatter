package api

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/ratelimit"
)

// tokenRateLimitMiddleware is a huma middleware that enforces the
// server's rate limit on the token-mint and token-revoke
// endpoints. Requests over the limit short-circuit with
// 429 Too Many Requests; other requests fall through to the
// next middleware in the chain.
func (s *Server) tokenRateLimitMiddleware(ctx huma.Context, next func(huma.Context)) {
	if s.tokenRateLimit == nil {
		next(ctx)
		return
	}
	key := s.tokenRateLimitKey(ctx)
	ok, _ := s.tokenRateLimit.Allow(key)
	if !ok {
		ctx.SetHeader("Retry-After", "60")
		ctx.SetStatus(http.StatusTooManyRequests)
		_, _ = ctx.BodyWriter().Write([]byte(`{"error":"rate limited"}`))
		return
	}
	next(ctx)
}

// tokenRateLimitKey is the bucket key for the token endpoints: the
// authenticated user.
//
// The bucket used to be keyed on the socket peer, and the app runs
// behind the TLS-terminating proxy it documents — so every request
// arrived from the proxy's address and one burst of 30 token mints
// locked out the whole team. A user has their own bucket.
func (s *Server) tokenRateLimitKey(ctx huma.Context) string {
	if user, ok := auth.GetUserFromContext(ctx.Context()); ok && user.UserID != "" {
		return "user:" + user.UserID
	}
	// No authenticated user (the endpoint refuses the request anyway):
	// fall back to the client the proxy reports.
	if r := requestFromContext(ctx.Context()); r != nil {
		return "client:" + ratelimit.ClientKeyFromRequest(r)
	}
	return "client:" + ratelimit.ClientKeyFromAddr(ctx.RemoteAddr())
}
