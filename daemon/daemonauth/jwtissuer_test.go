package daemonauth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"sync/atomic"
	"testing"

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
