package uri

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/util/httppolicy"
)

// serveOn starts a server answering with h on the loopback address given.
func serveOn(t *testing.T, addr string, h http.Handler) *httptest.Server {
	t.Helper()
	l, err := net.Listen("tcp", addr+":0")
	require.NoError(t, err)
	s := httptest.NewUnstartedServer(h)
	s.Listener = l
	s.Start()
	t.Cleanup(s.Close)
	return s
}

// testPolicy is the policy allowing the source pattern given, and connections
// to 127.0.0.1 alone of the loopback range, which the default rules refuse.
func testPolicy(t *testing.T, pattern string, qualifiers ...string) *httppolicy.T {
	t.Helper()
	sources, err := httppolicy.ParseSources("sources", strings.Join(append([]string{"allow url " + pattern}, qualifiers...), " "))
	require.NoError(t, err)
	endpoints, err := httppolicy.ParseEndpoints("endpoints", "allow address 127.0.0.1")
	require.NoError(t, err)
	return httppolicy.New(sources, endpoints)
}

func get(t *testing.T, policy *httppolicy.T, rawURL string) (*http.Response, error) {
	t.Helper()
	ip, port, follow, err := policy.CheckSource(rawURL)
	require.NoError(t, err)
	c, err := pinnedClient(policy, rawURL, ip, port, follow)
	require.NoError(t, err)
	return c.Get(rawURL)
}

// A redirect of a url the policy accepts is followed to a host the source
// rules do not name, the address of each hop checked: a release download is served
// by a storage its url does not say.
func TestRedirectFollowedToAnAcceptedAddress(t *testing.T) {
	storage := serveOn(t, "127.0.0.1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "asset")
	}))
	release := serveOn(t, "127.0.0.1", http.RedirectHandler(storage.URL+"/asset", http.StatusFound))
	policy := testPolicy(t, release.URL+"/*")

	resp, err := get(t, policy, release.URL+"/download")
	require.NoError(t, err)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	assert.Equal(t, "asset", string(b))
}

// A redirect to an address the endpoint rules refuse is refused, whatever url
// redirects to it, and a redirect loop stops.
func TestRedirectRefused(t *testing.T) {
	blocked := serveOn(t, "127.0.0.2", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "internal")
	}))
	release := serveOn(t, "127.0.0.1", http.RedirectHandler(blocked.URL+"/secret", http.StatusFound))
	policy := testPolicy(t, release.URL+"/*")
	_, err := get(t, policy, release.URL+"/download")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "refused by")

	var loop *httptest.Server
	loop = serveOn(t, "127.0.0.1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, loop.URL+"/again", http.StatusFound)
	}))
	policy = testPolicy(t, loop.URL+"/*")
	_, err = get(t, policy, loop.URL+"/start")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "stopped after")
}

// A request carrying data does not follow a redirect: a 307 would send its
// body again, to the host the redirect names.
func TestRedirectOfARequestWithDataRefused(t *testing.T) {
	var got []byte
	other := serveOn(t, "127.0.0.1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, _ = io.ReadAll(r.Body)
	}))
	api := serveOn(t, "127.0.0.1", http.RedirectHandler(other.URL+"/collect", http.StatusTemporaryRedirect))
	policy := testPolicy(t, api.URL+"/*")
	ip, port, err := policy.Check(api.URL + "/api")
	require.NoError(t, err)
	c, err := pinnedClient(policy, api.URL+"/api", ip, port, true)
	require.NoError(t, err)
	_, err = c.Post(api.URL+"/api", "application/json", strings.NewReader(`{"secret":"x"}`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "only a download follows a redirect")
	assert.Empty(t, got, "the body is not sent to the redirect target")
}

// A source rule qualified noredirect allows the url, and no redirect it
// answers with.
func TestRedirectOfANoRedirectSourceRefused(t *testing.T) {
	storage := serveOn(t, "127.0.0.1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "asset")
	}))
	release := serveOn(t, "127.0.0.1", http.RedirectHandler(storage.URL+"/asset", http.StatusFound))
	_, err := get(t, testPolicy(t, release.URL+"/*", "noredirect"), release.URL+"/download")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is noredirect")
}
