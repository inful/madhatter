package web

import (
	"errors"
	"testing"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
)

// TestErrorMessages_CarryNoDatabaseDetail pins that a failure shown on
// a page carries the message a reader can act on, not the database's
// own words.
//
// The raw error would put the schema on the page — "UNIQUE
// constraint failed: leave_proposals.member_id,
// leave_proposals.start_date (2067)" — which tells the reader nothing
// about what to do next.
func TestErrorMessages_CarryNoDatabaseDetail(t *testing.T) {
	raw := errors.New("UNIQUE constraint failed: leave_proposals.member_id, leave_proposals.start_date (2067)")

	proposal := leaveProposalCreateMessage(raw)
	assert.NotContains(t, proposal, "UNIQUE constraint failed")
	assert.NotContains(t, proposal, "leave_proposals")
	assert.NotContains(t, proposal, "constraint")
	assert.NotEmpty(t, proposal, "the reader still gets a message")

	sick := sickLeaveMessage(raw)
	assert.NotContains(t, sick, "UNIQUE constraint failed")
	assert.NotContains(t, sick, "leave_proposals")
	assert.NotEmpty(t, sick, "the reader still gets a message")

	// The member that is not on file has its own message.
	missing := leaveProposalCreateMessage(database.ErrMemberNotFound)
	assert.Equal(t, "The team member is not on file.", missing)
}
