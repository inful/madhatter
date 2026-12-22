package api

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/web"
)

// apiBirthdateLayout is the wire format for #60's optional
// birthdate field. Mirrors the form-input parser in the web
// layer (parseOptionalBirthdate) so the API and form stay
// in lockstep.
const apiBirthdateLayout = "2006-01-02"

// parseAPIBirthdate mirrors web.parseOptionalBirthdate. Kept as
// a package-local helper rather than shared so the API layer
// doesn't pull in net/http. Returns the same (nil, nil) on
// empty / (nil, err) on malformed / (*time.Time, nil) on
// success contract.
func parseAPIBirthdate(raw string) (*time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil //nolint:nilnil // empty input is a valid "no birthdate" signal.
	}
	t, err := time.Parse(apiBirthdateLayout, raw)
	if err != nil {
		return nil, err
	}
	today := time.Now().UTC().Truncate(24 * time.Hour) //nolint:mnd // 24h = 1 day; constant mirrors time.Hour convention.
	if t.After(today) {
		return nil, huma.Error400BadRequest("birthdate cannot be in the future.")
	}
	// pre-1900 dates are almost certainly typos; sanity check.
	if t.Year() < 1900 { //nolint:mnd // year-of-birth sanity floor; not a derived value.
		return nil, huma.Error400BadRequest("birthdate year must be 1900 or later.")
	}
	return &t, nil
}

type AddTeamInput struct {
	Body struct {
		Name      string `json:"name" minLength:"1"`
		Email     string `format:"email" json:"email"`
		Birthdate string `description:"Optional YYYY-MM-DD birthdate (#60)." json:"birthdate,omitempty"`
	}
}

type AddTeamOutput struct {
	Body struct {
		ID      string `json:"id"`
		Message string `json:"message"`
	}
}

func (s *Server) handleAddTeam(ctx context.Context, input *AddTeamInput) (*AddTeamOutput, error) {
	// Check authentication
	if s.authMiddleware == nil {
		return nil, huma.Error503ServiceUnavailable("Authentication not available")
	}

	// Get user from context using middleware's context key
	userSession, ok := auth.GetUserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("Authentication required")
	}

	// Check admin privileges
	if !auth.IsAdminSession(userSession) {
		return nil, huma.Error403Forbidden("Admin privileges required")
	}

	if err := web.ValidateTeamMemberInput(input.Body.Name, input.Body.Email); err != nil {
		return nil, badRequest(ctx, "Invalid team member.", err)
	}

	bday, err := parseAPIBirthdate(input.Body.Birthdate)
	if err != nil {
		return nil, badRequest(ctx, "Invalid birthdate.", err)
	}

	id, err := s.db.AddTeamMember(ctx, input.Body.Name, input.Body.Email, bday)
	if err != nil {
		// The email is the member's identity and it is unique: a
		// second member with the same address is a mistake the caller
		// can correct, not a server fault.
		if errors.Is(err, database.ErrTeamMemberExists) {
			return nil, badRequest(ctx, "A team member with that email already exists.", err)
		}
		return nil, internalError(ctx, "Failed to add team member", err)
	}

	resp := &AddTeamOutput{}
	resp.Body.ID = id
	resp.Body.Message = "Team member added successfully"
	return resp, nil
}

type ListTeamOutput struct {
	Body struct {
		Members []database.TeamMember `json:"members"`
	}
}

func (s *Server) handleListTeam(ctx context.Context, input *struct{}) (*ListTeamOutput, error) {
	_ = input

	// Check authentication
	if s.authMiddleware == nil {
		return nil, huma.Error503ServiceUnavailable("Authentication not available")
	}

	// Get user from context using middleware's context key
	_, ok := auth.GetUserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("Authentication required")
	}

	members, err := s.db.GetActiveTeamMembers(ctx)
	if err != nil {
		return nil, internalError(ctx, "Failed to get team members", err)
	}

	resp := &ListTeamOutput{}
	resp.Body.Members = members
	return resp, nil
}

type UpdateTeamInput struct {
	ID   string `minLength:"1" path:"id"`
	Body struct {
		Name      string `json:"name" minLength:"1"`
		Email     string `format:"email" json:"email"`
		Birthdate string `description:"Optional YYYY-MM-DD birthdate (#60). Pass empty string to clear." json:"birthdate,omitempty"`
	}
}

type UpdateTeamOutput struct {
	Body struct {
		Message string `json:"message"`
	}
}

func (s *Server) handleUpdateTeam(ctx context.Context, input *UpdateTeamInput) (*UpdateTeamOutput, error) {
	// Check authentication
	if s.authMiddleware == nil {
		return nil, huma.Error503ServiceUnavailable("Authentication not available")
	}

	// Get user from context using middleware's context key
	userSession, ok := auth.GetUserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("Authentication required")
	}

	// Check admin privileges
	if !auth.IsAdminSession(userSession) {
		return nil, huma.Error403Forbidden("Admin privileges required")
	}

	// The row must be there. The update is an :exec query: zero rows
	// affected is not an error, so a stale id was answered "updated
	// successfully" while nothing changed.
	if _, err := s.db.GetMemberByID(ctx, input.ID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, huma.Error404NotFound("Team member not found")
		}
		return nil, internalError(ctx, "Failed to fetch team member", err)
	}

	if err := web.ValidateTeamMemberInput(input.Body.Name, input.Body.Email); err != nil {
		return nil, badRequest(ctx, "Invalid team member.", err)
	}

	bday, err := parseAPIBirthdate(input.Body.Birthdate)
	if err != nil {
		return nil, badRequest(ctx, "Invalid birthdate.", err)
	}

	err = s.db.UpdateTeamMember(ctx, input.ID, input.Body.Name, input.Body.Email, bday)
	if err != nil {
		return nil, teamMemberUpdateError(ctx, err)
	}

	resp := &UpdateTeamOutput{}
	resp.Body.Message = "Team member updated successfully"
	return resp, nil
}

// teamMemberUpdateError turns a failed member update into the answer
// the caller gets.
//
// The email is the member's identity and it is unique: a second
// member with the same address is a mistake the caller can correct,
// not a server fault. The address may also be another person's LOGIN
// account — no member has it, and saying so saves the caller a hunt
// for one that is not there.
func teamMemberUpdateError(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, database.ErrTeamMemberExists):
		return badRequest(ctx, "A team member with that email already exists.", err)
	case errors.Is(err, database.ErrAccountExists):
		return badRequest(ctx, "That address belongs to another login account.", err)
	default:
		return internalError(ctx, "Failed to update team member", err)
	}
}

type DeleteTeamInput struct {
	ID string `minLength:"1" path:"id"`
}

type DeleteTeamOutput struct {
	Body struct {
		Message string `json:"message"`
	}
}

func (s *Server) handleDeleteTeam(ctx context.Context, input *DeleteTeamInput) (*DeleteTeamOutput, error) {
	// Check authentication
	if s.authMiddleware == nil {
		return nil, huma.Error503ServiceUnavailable("Authentication not available")
	}

	// Get user from context using middleware's context key
	userSession, ok := auth.GetUserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("Authentication required")
	}

	// Check admin privileges
	if !auth.IsAdminSession(userSession) {
		return nil, huma.Error403Forbidden("Admin privileges required")
	}

	// The row must be there. The delete is an :exec query: zero rows
	// affected is not an error, so a stale id was answered "deleted
	// successfully" -- and the schedule rewrite below ran for a no-op.
	if _, err := s.db.GetMemberByID(ctx, input.ID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, huma.Error404NotFound("Team member not found")
		}
		return nil, internalError(ctx, "Failed to fetch team member", err)
	}

	err := s.db.DeleteTeamMember(ctx, input.ID)
	if err != nil {
		return nil, internalError(ctx, "Failed to delete team member", err)
	}

	// Update schedule after deletion
	maintenance := s.newScheduleMaintenance()
	if err := maintenance.HandleTeamChange(ctx); err != nil {
		return nil, internalError(ctx, "Failed to update schedule", err)
	}

	resp := &DeleteTeamOutput{}
	resp.Body.Message = "Team member deleted successfully"
	return resp, nil
}
