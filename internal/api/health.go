package api

import (
	"log/slog"
	"net/http"

	"github.com/inful/madhatter/internal/errreport"
)

// The two probe endpoints an orchestrator asks.
//
// /healthz is the liveness probe: it answers as long as the process
// can serve a request, and it deliberately does not look at the
// database. A broken database is not fixed by restarting the pod — the
// database is a file on a volume — so a liveness probe that failed on
// it would turn a bad afternoon into a restart loop.
//
// /readyz is the readiness probe: it answers 503 while the app cannot
// serve the rota, so the orchestrator stops routing traffic to it
// without killing the pod.
//
// Both answer without a session, a token or a CSRF token: the probes
// are the one caller that has none.
func (s *Server) registerHealthRoutes() {
	s.router.Get("/healthz", s.handleHealthz)
	s.router.Get("/readyz", s.handleReadyz)
}

// handleHealthz answers the liveness probe.
//
// It checks nothing on purpose. The answer itself is the check: a
// process that cannot serve a request does not answer at all, and the
// orchestrator's timeout is the restart.
func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeProbe(w, http.StatusOK, "ok")
}

// handleReadyz answers the readiness probe: 200 while the database
// answers, 503 while it does not.
//
// The reason is logged, not returned. The endpoint is public — it sits
// on the same port as the web UI — and an internal error string can
// carry the path of the database file. The operator gets the reason
// from the pod's log.
func (s *Server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	if err := s.db.Ping(r.Context()); err != nil {
		slog.Warn("readiness probe failed", "error", err)
		// The 503 is the probe working, not an incident: reporting it
		// would put one tracker event on every probe tick for as long
		// as the database is unreachable.
		errreport.SkipReport(r.Context())
		writeProbe(w, http.StatusServiceUnavailable, "not ready")
		return
	}
	writeProbe(w, http.StatusOK, "ready")
}

// writeProbe writes a probe's answer: a status code and a short line
// of text. The orchestrator reads the code; a human running curl
// reads the line.
func writeProbe(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body + "\n"))
}
