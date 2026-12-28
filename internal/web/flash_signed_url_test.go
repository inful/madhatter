package web

import (
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// signedFlashURL builds the URL a redirect with this flash produces:
// the payload and the signature the server wrote.
//
// The flash's message is signed, so a URL somebody made up is not
// read. The tests that check a banner therefore have to build the
// URL the way the server does.
func signedFlashURL(t *testing.T, path string, f Flash) string {
	t.Helper()

	base, rawQuery, _ := strings.Cut(path, "?")
	q, err := url.ParseQuery(rawQuery)
	require.NoError(t, err)
	q.Set(string(f.Kind), kindValueFor(f))
	encodeExtras(&q, f)
	q.Set(flashSignatureKey, signFlash(flashPayload(q)))
	return base + "?" + q.Encode()
}
