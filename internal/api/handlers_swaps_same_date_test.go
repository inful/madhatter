package api

import (
	"net/http"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSwapDomainToHumaError_SameDate pins that a swap naming two
// rows on the same date is refused with a 422 and not a 500: the
// request is wrong, not the server.
func TestSwapDomainToHumaError_SameDate(t *testing.T) {
	err := swapDomainToHumaError(t.Context(), database.ErrSwapSameDate)
	require.Error(t, err)

	var statusErr huma.StatusError
	require.ErrorAs(t, err, &statusErr)
	assert.Equal(t, http.StatusUnprocessableEntity, statusErr.GetStatus())
}
