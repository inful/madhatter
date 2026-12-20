package web

import (
	"bytes"
	"context"
	"database/sql"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHandleDatabaseBackup_NonAdmin_Forbidden(t *testing.T) {
	db, err := database.New(":memory:")
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/admin/database/backup", nil)
	req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, &sqlc.GetSessionByTokenRow{
		Email:   "user@example.com",
		Name:    "User",
		IsAdmin: sql.NullInt64{Int64: 0, Valid: true},
	}))

	rec := httptest.NewRecorder()
	h.handleDatabaseBackup(rec, req)

	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), "Admin access required")
}

func TestHandleDatabaseBackup_Admin_DownloadsSQLiteFile(t *testing.T) {
	db, err := database.New(":memory:")
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	_, err = db.AddTeamMember(context.Background(), "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/admin/database/backup", nil)
	req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, &sqlc.GetSessionByTokenRow{
		Email:   "admin@example.com",
		Name:    "Admin",
		IsAdmin: sql.NullInt64{Int64: 1, Valid: true},
	}))

	rec := httptest.NewRecorder()
	h.handleDatabaseBackup(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "application/vnd.sqlite3", rec.Header().Get("Content-Type"))
	assert.Contains(t, rec.Header().Get("Content-Disposition"), "attachment; filename=")
	assert.True(t, strings.HasPrefix(rec.Body.String(), "SQLite format 3\x00"))
}

func TestHandleDatabaseRestore_NonAdmin_Forbidden(t *testing.T) {
	db, err := database.New(":memory:")
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/admin/database/restore", nil)
	req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, &sqlc.GetSessionByTokenRow{
		Email:   "user@example.com",
		Name:    "User",
		IsAdmin: sql.NullInt64{Int64: 0, Valid: true},
	}))

	rec := httptest.NewRecorder()
	h.handleDatabaseRestore(rec, req)

	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), "Admin access required")
}

func TestHandleDatabaseRestore_GetAdmin_RendersForm(t *testing.T) {
	db, err := database.New(":memory:")
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/admin/database/restore", nil)
	req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, &sqlc.GetSessionByTokenRow{
		Email:   "admin@example.com",
		Name:    "Admin",
		IsAdmin: sql.NullInt64{Int64: 1, Valid: true},
	}))

	rec := httptest.NewRecorder()
	h.handleDatabaseRestore(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "Validate Restore File")
}

func TestHandleDatabaseRestore_PostAdmin_ValidBackup(t *testing.T) {
	db, err := database.New(":memory:")
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	_, err = db.AddTeamMember(context.Background(), "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	backupBytes, err := db.CreateBackup(context.Background())
	require.NoError(t, err)

	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	part, err := writer.CreateFormFile("backup_file", "backup.db")
	require.NoError(t, err)
	_, err = part.Write(backupBytes)
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/admin/database/restore", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, &sqlc.GetSessionByTokenRow{
		Email:   "admin@example.com",
		Name:    "Admin",
		IsAdmin: sql.NullInt64{Int64: 1, Valid: true},
	}))

	rec := httptest.NewRecorder()
	h.handleDatabaseRestore(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "Validation succeeded")
}

func TestHandleDatabaseRestore_PostAdmin_InvalidBackup(t *testing.T) {
	db, err := database.New(":memory:")
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	part, err := writer.CreateFormFile("backup_file", "bad.db")
	require.NoError(t, err)
	_, err = part.Write([]byte("invalid-file"))
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/admin/database/restore", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, &sqlc.GetSessionByTokenRow{
		Email:   "admin@example.com",
		Name:    "Admin",
		IsAdmin: sql.NullInt64{Int64: 1, Valid: true},
	}))

	rec := httptest.NewRecorder()
	h.handleDatabaseRestore(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "Validation failed")
}

// TestHandleDatabaseRestore_PostAdmin_ApplyRefusedWhileTheServerRuns
// pins the guard on the web restore. The handler runs inside the
// running server, and a restore rewrites every table of the live
// database — so it would log everybody out, lose the queued
// notifications and race the background jobs. The server holds the
// lock, so the apply is refused and the database is left alone.
//
// The fixture uses a database on disk (not the in-memory one) because
// the lock file lives next to the database file.
func TestHandleDatabaseRestore_PostAdmin_ApplyRefusedWhileTheServerRuns(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "rota.db")
	db, err := database.New(dbPath)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	ctx := context.Background()
	_, err = db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	backupBytes, err := db.CreateBackup(ctx)
	require.NoError(t, err)

	_, err = db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	// The server holds the lock for its lifetime.
	lock, err := database.AcquireServerLock(db.Path())
	require.NoError(t, err)
	defer func() { _ = lock.Release() }()

	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	part, err := writer.CreateFormFile("backup_file", "backup.db")
	require.NoError(t, err)
	_, err = part.Write(backupBytes)
	require.NoError(t, err)
	require.NoError(t, writer.WriteField("mode", "apply"))
	require.NoError(t, writer.WriteField("confirm_overwrite", "on"))
	require.NoError(t, writer.Close())

	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/admin/database/restore", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, &sqlc.GetSessionByTokenRow{
		Email:   "admin@example.com",
		Name:    "Admin",
		IsAdmin: sql.NullInt64{Int64: 1, Valid: true},
	}))

	rec := httptest.NewRecorder()
	h.handleDatabaseRestore(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "Restore refused",
		"the restore must be refused while the server runs")

	members, err := db.GetActiveTeamMembers(ctx)
	require.NoError(t, err)
	assert.Len(t, members, 2,
		"a refused restore must leave the live database untouched")
}

func TestHandleDatabaseRestore_PostAdmin_ApplyWithoutConfirmation(t *testing.T) {
	db, err := database.New(":memory:")
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	_, err = db.AddTeamMember(context.Background(), "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	backupBytes, err := db.CreateBackup(context.Background())
	require.NoError(t, err)

	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	part, err := writer.CreateFormFile("backup_file", "backup.db")
	require.NoError(t, err)
	_, err = part.Write(backupBytes)
	require.NoError(t, err)
	require.NoError(t, writer.WriteField("mode", "apply"))
	require.NoError(t, writer.Close())

	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/admin/database/restore", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, &sqlc.GetSessionByTokenRow{
		Email:   "admin@example.com",
		Name:    "Admin",
		IsAdmin: sql.NullInt64{Int64: 1, Valid: true},
	}))

	rec := httptest.NewRecorder()
	h.handleDatabaseRestore(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "must confirm overwrite")
}

func TestHandleDatabaseRestore_PostAdmin_ApplyWithConfirmation(t *testing.T) {
	db, err := database.New(":memory:")
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	_, err = db.AddTeamMember(context.Background(), "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	backupBytes, err := db.CreateBackup(context.Background())
	require.NoError(t, err)

	_, err = db.AddTeamMember(context.Background(), "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	part, err := writer.CreateFormFile("backup_file", "backup.db")
	require.NoError(t, err)
	_, err = part.Write(backupBytes)
	require.NoError(t, err)
	require.NoError(t, writer.WriteField("mode", "apply"))
	require.NoError(t, writer.WriteField("confirm_overwrite", "on"))
	require.NoError(t, writer.Close())

	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/admin/database/restore", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, &sqlc.GetSessionByTokenRow{
		Email:   "admin@example.com",
		Name:    "Admin",
		IsAdmin: sql.NullInt64{Int64: 1, Valid: true},
	}))

	rec := httptest.NewRecorder()
	h.handleDatabaseRestore(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "Restore applied successfully")

	members, err := db.GetActiveTeamMembers(context.Background())
	require.NoError(t, err)
	require.Len(t, members, 1)
	require.Equal(t, "Alice", members[0].Name)
}

func TestHandleDatabaseRestore_ValidateThenApply_WithoutReupload(t *testing.T) {
	db, err := database.New(":memory:")
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	_, err = db.AddTeamMember(context.Background(), "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	backupBytes, err := db.CreateBackup(context.Background())
	require.NoError(t, err)

	_, err = db.AddTeamMember(context.Background(), "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	validateBody := &bytes.Buffer{}
	validateWriter := multipart.NewWriter(validateBody)
	validatePart, err := validateWriter.CreateFormFile("backup_file", "backup.db")
	require.NoError(t, err)
	_, err = validatePart.Write(backupBytes)
	require.NoError(t, err)
	require.NoError(t, validateWriter.WriteField("mode", "validate"))
	require.NoError(t, validateWriter.Close())

	validateReq := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/admin/database/restore", validateBody)
	validateReq.Header.Set("Content-Type", validateWriter.FormDataContentType())
	validateReq = validateReq.WithContext(context.WithValue(validateReq.Context(), auth.UserContextKey, &sqlc.GetSessionByTokenRow{
		Email:   "admin@example.com",
		Name:    "Admin",
		IsAdmin: sql.NullInt64{Int64: 1, Valid: true},
	}))

	validateRec := httptest.NewRecorder()
	h.handleDatabaseRestore(validateRec, validateReq)

	assert.Equal(t, http.StatusOK, validateRec.Code)
	assert.Contains(t, validateRec.Body.String(), "Validation succeeded")

	tokenRe := regexp.MustCompile(`name="validated_token" value="([^"]+)"`)
	matches := tokenRe.FindStringSubmatch(validateRec.Body.String())
	require.Len(t, matches, 2)
	validatedToken := matches[1]

	applyBody := &bytes.Buffer{}
	applyWriter := multipart.NewWriter(applyBody)
	require.NoError(t, applyWriter.WriteField("mode", "apply"))
	require.NoError(t, applyWriter.WriteField("confirm_overwrite", "on"))
	require.NoError(t, applyWriter.WriteField("validated_token", validatedToken))
	require.NoError(t, applyWriter.Close())

	applyReq := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/admin/database/restore", applyBody)
	applyReq.Header.Set("Content-Type", applyWriter.FormDataContentType())
	applyReq = applyReq.WithContext(context.WithValue(applyReq.Context(), auth.UserContextKey, &sqlc.GetSessionByTokenRow{
		Email:   "admin@example.com",
		Name:    "Admin",
		IsAdmin: sql.NullInt64{Int64: 1, Valid: true},
	}))

	applyRec := httptest.NewRecorder()
	h.handleDatabaseRestore(applyRec, applyReq)

	assert.Equal(t, http.StatusOK, applyRec.Code)
	assert.Contains(t, applyRec.Body.String(), "Restore applied successfully")

	members, err := db.GetActiveTeamMembers(context.Background())
	require.NoError(t, err)
	require.Len(t, members, 1)
	require.Equal(t, "Alice", members[0].Name)
}

func TestHandleDatabaseRestore_PostAdmin_Apply_WhenRestoreBusy_ReturnsConflict(t *testing.T) {
	db, err := database.New(":memory:")
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	_, err = db.AddTeamMember(context.Background(), "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	backupBytes, err := db.CreateBackup(context.Background())
	require.NoError(t, err)

	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)
	h.restoreBusy.Store(true)

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	part, err := writer.CreateFormFile("backup_file", "backup.db")
	require.NoError(t, err)
	_, err = part.Write(backupBytes)
	require.NoError(t, err)
	require.NoError(t, writer.WriteField("mode", "apply"))
	require.NoError(t, writer.WriteField("confirm_overwrite", "on"))
	require.NoError(t, writer.Close())

	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/admin/database/restore", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, &sqlc.GetSessionByTokenRow{
		Email:   "admin@example.com",
		Name:    "Admin",
		IsAdmin: sql.NullInt64{Int64: 1, Valid: true},
	}))

	rec := httptest.NewRecorder()
	h.handleDatabaseRestore(rec, req)

	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Contains(t, rec.Body.String(), "already in progress")
}
