package web

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/inful/madhatter/internal/auth"
)

const (
	// databaseRestorePath is the route the database restore is posted
	// to. It is the only route with a body bigger than a form, so
	// the CSRF middleware's body limit is keyed on it.
	databaseRestorePath = "/admin/database/restore"

	// maxRestoreUploadBytes is the largest database file the restore
	// page accepts.
	maxRestoreUploadBytes = 50 << 20
	// maxMultipartMemoryLimit is how much of a multipart upload is
	// kept in memory before the rest spills to disk.
	maxMultipartMemoryLimit = 32 << 10
)

// handleDatabaseBackup serves the database backup file.
func (h *Handler) handleDatabaseBackup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	user := mustGetUser(r.Context())
	if !auth.IsAdminSession(user) {
		http.Error(w, "Admin access required", http.StatusForbidden)
		return
	}

	backup, err := h.db.CreateBackup(r.Context())
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Failed to create backup.", err)
		return
	}

	fileName := fmt.Sprintf("madhatter-backup-%s.db", time.Now().UTC().Format("20060102-150405"))
	w.Header().Set("Content-Type", "application/vnd.sqlite3")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", fileName))
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(backup)
}

// handleDatabaseRestore serves the restore page.
//
// The page validates a backup file; it does not apply one. A restore
// rewrites every table of the live database — the sessions, the
// notification outbox, the WFH requests, the assignments — so it can
// only be done with the server stopped, from the CLI. The server
// holds a lock file while it runs, and the CLI refuses to restore
// while that lock is held.
//
// This handler runs inside the running server, so applying it here
// would log everybody out, lose the queued notifications and race the
// background jobs that keep writing into the database.
func (h *Handler) handleDatabaseRestore(w http.ResponseWriter, r *http.Request) {
	user := mustGetUser(r.Context())
	if !auth.IsAdminSession(user) {
		http.Error(w, "Admin access required", http.StatusForbidden)
		return
	}

	switch r.Method {
	case http.MethodGet:
		h.renderDatabaseRestore(w, r, "", false)
	case http.MethodPost:
		h.handleDatabaseRestorePost(w, r)
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

// handleDatabaseRestorePost validates an uploaded backup file.
func (h *Handler) handleDatabaseRestorePost(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxRestoreUploadBytes)
	//nolint:gosec // G120: the body is bounded by the MaxBytesReader above
	if err := r.ParseMultipartForm(maxMultipartMemoryLimit); err != nil {
		httpError(w, r, http.StatusBadRequest, "Invalid restore upload.", err)
		return
	}

	// The CSRF token is checked here rather than in the middleware:
	// the middleware runs before this route's admin check, and reading
	// the body there would parse up to 50 MB for a request that is not
	// even authenticated yet.
	if !csrfTokenValid(r) {
		httpError(w, r, http.StatusForbidden, "CSRF token mismatch.", nil)
		return
	}

	if mode := r.FormValue("mode"); mode == "apply" {
		h.renderDatabaseRestore(w, r,
			"Applying a restore is a command-line operation: stop the server and run "+
				"`support-rota restore <file> --apply`.", false)
		return
	}

	content, err := h.readRestoreUpload(w, r)
	if err != nil {
		return
	}

	if validateErr := h.db.ValidateRestoreCandidate(r.Context(), content); validateErr != nil {
		h.renderDatabaseRestore(w, r, "Validation failed: "+validateErr.Error(), false)
		return
	}

	h.renderDatabaseRestore(w, r,
		"Validation succeeded. To apply it: stop the server and run "+
			"`support-rota restore <file> --apply`.", true)
}

func (h *Handler) readRestoreUpload(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	file, _, err := r.FormFile("backup_file")
	if err != nil {
		http.Error(w, "backup_file is required", http.StatusBadRequest)
		return nil, err
	}
	defer func() {
		_ = file.Close()
	}()

	content, err := io.ReadAll(io.LimitReader(file, maxRestoreUploadBytes+1))
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Failed to read restore upload.", err)
		return nil, err
	}

	if int64(len(content)) > maxRestoreUploadBytes {
		http.Error(w, "uploaded file exceeds maximum allowed size", http.StatusRequestEntityTooLarge)
		return nil, errors.New("uploaded file exceeds maximum allowed size")
	}

	return content, nil
}

func (h *Handler) renderDatabaseRestore(w http.ResponseWriter, r *http.Request, message string, ok bool) {
	ctx := r.Context()
	data := map[string]any{
		"Template": "database_restore",
	}

	if user, hasUser := auth.GetUserFromContext(ctx); hasUser {
		data["User"] = user
		data["IsAdmin"] = auth.IsAdminSession(user)
	}

	if message != "" {
		data["ValidationMessage"] = message
		data["ValidationOK"] = ok
	}

	if err := h.tmpl.ExecuteTemplate(w, "database_restore.html", data); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Failed to render restore page.", err)
	}
}
