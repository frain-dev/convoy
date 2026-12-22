package services

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestFetchGoogleJWKSHasATimeout(t *testing.T) {
	original := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = original })

	var hasDeadline bool
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		_, hasDeadline = r.Context().Deadline()
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"keys": [{"kid": "key-1"}]}`)),
		}, nil
	})

	jwks, err := (&GoogleOAuthService{}).fetchGoogleJWKS()
	require.NoError(t, err)
	require.Len(t, jwks.Keys, 1)
	require.True(t, hasDeadline, "the request to Google must have a deadline")
}
