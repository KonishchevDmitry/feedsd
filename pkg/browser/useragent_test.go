package browser

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/KonishchevDmitry/feedsd/pkg/test/testutil"
	"github.com/KonishchevDmitry/feedsd/pkg/url"
)

func TestUserAgent(t *testing.T) {
	t.Parallel()

	ctx, stop, err := Configure(testutil.Context(t))
	require.NoError(t, err)
	defer stop()

	var userAgent string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		userAgent = r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", "text/plain")
	}))
	defer server.Close()

	_, err = Get(ctx, url.MustParse(server.URL))
	require.NoError(t, err)

	matches := userAgentRe.FindStringSubmatch(userAgent)
	require.NotEmpty(t, matches, userAgent)
	require.Equal(t, "Chrome", matches[2])
}

func TestUserAgentRegex(t *testing.T) {
	t.Parallel()

	for _, userAgent := range []string{
		"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.7339.186 Safari/537.36",
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36",
	} {
		t.Run(userAgent, func(t *testing.T) {
			matches := userAgentRe.FindStringSubmatch(userAgent)
			require.NotEmpty(t, matches)
			require.Equal(t, "Chrome", matches[2])
		})
	}
}
