package holiday

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestFetchError_DoesNotCarryTheFeedURL pins that a failed fetch does
// not name the feed it tried.
//
// HOLIDAY_URLS routinely carries a credential in the path or the query
// (a token, a signed URL). The error reached three places: the
// operator's log, the error tracker (a third-party system the app
// cannot delete from) and the PUBLIC /api/v1/holidays/status
// endpoint — where the URL was echoed twice.
func TestFetchError_DoesNotCarryTheFeedURL(t *testing.T) {
	fetcher := NewICalFetcher()

	// A feed URL with a credential in its path, pointing nowhere.
	const feedURL = "http://127.0.0.1:1/private/access-token/basic.ics"

	_, err := fetcher.FetchAndParse(context.Background(), feedURL)
	require.Error(t, err, "the fetch must fail")
	assert.NotContains(t, err.Error(), "access-token",
		"the error must not carry the feed URL: %s", err.Error())
	assert.NotContains(t, err.Error(), feedURL,
		"the error must not carry the feed URL: %s", err.Error())
	assert.Contains(t, err.Error(), "holiday feed",
		"the error must still say what failed: %s", err.Error())
}
