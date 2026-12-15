package daemonauth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A token that says another issuer or another audience is refused before
// its key id is looked for: the key set of the provider is not fetched.
func TestOpenIDChecksTheIssuerAndTheAudienceBeforeTheKeySet(t *testing.T) {
	nobody, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	for name, tc := range map[string]struct {
		edit func(jwt.MapClaims)
		want error
	}{
		"another issuer":   {func(c jwt.MapClaims) { c["iss"] = "https://idp.example.org/" }, jwt.ErrTokenInvalidIssuer},
		"no issuer":        {func(c jwt.MapClaims) { delete(c, "iss") }, jwt.ErrTokenInvalidIssuer},
		"another audience": {func(c jwt.MapClaims) { c["aud"] = "another-client" }, jwt.ErrTokenInvalidAudience},
		"no audience":      {func(c jwt.MapClaims) { delete(c, "aud") }, jwt.ErrTokenInvalidAudience},
	} {
		t.Run(name, func(t *testing.T) {
			authCache = newCache()
			s, key, fetches := issuerFixture(t)
			claims := validClaims()
			tc.edit(claims)

			// Of a key the provider never published.
			_, err := s.Authenticate(context.Background(), bearerRequest(t, tokenOfNobody(t, nobody, "x1", claims)))
			assert.ErrorIs(t, err, tc.want)
			// And signed by the provider, for someone else.
			_, err = s.Authenticate(context.Background(), bearerRequest(t, tokenOfNobody(t, key, "k1", claims)))
			assert.ErrorIs(t, err, tc.want)
			assert.EqualValues(t, 0, atomic.LoadInt64(fetches))
		})
	}

	// One of several audiences is enough, as once the signature is
	// verified.
	authCache = newCache()
	s, key, _ := issuerFixture(t)
	claims := validClaims()
	claims["aud"] = []string{"another-client", testClientID}
	_, err = s.Authenticate(context.Background(), bearerRequest(t, tokenOfNobody(t, key, "k1", claims)))
	assert.NoError(t, err)
}

// issuerFixture is a provider counting the fetches of its key set, and the
// strategy trusting it.
func issuerFixture(t *testing.T) (*openIDStrategy, *rsa.PrivateKey, *int64) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	var keys atomic.Value
	keys.Store([]jsonWebKey{rsaJWK(t, "k1", key)})
	srv, fetches := jwksServer(t, &keys)
	return &openIDStrategy{jwks: newJWKS(srv.URL), issuer: testIssuer, clientID: testClientID}, key, fetches
}

// tokenOfNobody is a token anyone can write: the claims given, a key id the
// provider never published, a signature of a key of its own.
func tokenOfNobody(t *testing.T, key *rsa.PrivateKey, kid string, claims jwt.MapClaims) string {
	t.Helper()
	tk := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tk.Header["kid"] = kid
	s, err := tk.SignedString(key)
	require.NoError(t, err)
	return s
}

// The issuer and the audience are public, so a client with no credential
// can say them, with a key id of its own at each request: the first is
// answered by a fetch, which does not bring the key, and the next ones by
// none, until the interval is over.
func TestJWKSDoesNotRefetchForEachUnknownKeyID(t *testing.T) {
	authCache = newCache()
	nobody, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	s, key, fetches := issuerFixture(t)
	for i := 0; i < 20; i++ {
		_, err := s.Authenticate(context.Background(), bearerRequest(t, tokenOfNobody(t, nobody, fmt.Sprintf("x%d", i), validClaims())))
		require.Error(t, err)
	}
	assert.EqualValues(t, 1, atomic.LoadInt64(fetches))

	// The users of the provider are not refused meanwhile.
	_, err = s.Authenticate(context.Background(), bearerRequest(t, tokenOfNobody(t, key, "k1", validClaims())))
	assert.NoError(t, err)
	assert.EqualValues(t, 1, atomic.LoadInt64(fetches))
}

// A key the provider publishes during the interval is found once it is
// over, and a fetch that brings the key asked for starts no interval.
func TestJWKSRefetchesForAnUnknownKeyIDAfterTheMissInterval(t *testing.T) {
	first, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	second, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	var keys atomic.Value
	keys.Store([]jsonWebKey{rsaJWK(t, "k1", first)})
	srv, fetches := jwksServer(t, &keys)
	j := newJWKS(srv.URL)
	j.missInterval = 200 * time.Millisecond

	_, err = j.get(context.Background(), "k1")
	require.NoError(t, err)
	_, err = j.get(context.Background(), "x1")
	require.Error(t, err)
	require.EqualValues(t, 2, atomic.LoadInt64(fetches))

	keys.Store([]jsonWebKey{rsaJWK(t, "k1", first), rsaJWK(t, "k2", second)})
	_, err = j.get(context.Background(), "k2")
	assert.Error(t, err, "the interval is not over")
	assert.EqualValues(t, 2, atomic.LoadInt64(fetches))

	time.Sleep(250 * time.Millisecond)
	got, err := j.get(context.Background(), "k2")
	require.NoError(t, err)
	assert.Equal(t, &second.PublicKey, got.key)
	assert.EqualValues(t, 3, atomic.LoadInt64(fetches))

	// The fetch brought the key: the next unknown key id fetches.
	_, err = j.get(context.Background(), "x2")
	assert.Error(t, err)
	assert.EqualValues(t, 4, atomic.LoadInt64(fetches))
}

// A set fetched because it was stale is not fetched again for the key id
// it does not hold.
func TestJWKSFetchesAStaleSetOnceForAnUnknownKeyID(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	var keys atomic.Value
	keys.Store([]jsonWebKey{rsaJWK(t, "k1", key)})
	srv, fetches := jwksServer(t, &keys)
	_, err = newJWKS(srv.URL).get(context.Background(), "x1")
	assert.Error(t, err)
	assert.EqualValues(t, 1, atomic.LoadInt64(fetches))
}

// A provider whose discovery document names no issuer would have the issuer
// of its tokens compared to nothing.
func TestInitJWTOpenIDRefusesAProviderWithNoIssuer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jwks_uri": "http://%s/jwks"}`, r.Host)
	}))
	t.Cleanup(srv.Close)
	_, s, err := initJWTOpenID(context.Background(), testOpenIDSettings{issuer: srv.URL, clientID: testClientID})
	assert.ErrorContains(t, err, "issuer is empty")
	assert.Nil(t, s)
}

type testOpenIDSettings struct {
	issuer   string
	clientID string
}

func (s testOpenIDSettings) OpenIDIssuer() string   { return s.issuer }
func (s testOpenIDSettings) OpenIDClientID() string { return s.clientID }
