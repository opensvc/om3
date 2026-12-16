package daemonauth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"math/big"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// signedTokenWithKeyID returns a token signed with key, its kid header set
// to kid, whatever the key.
func signedTokenWithKeyID(t *testing.T, key *rsa.PrivateKey, kid any, claims jwt.MapClaims) string {
	t.Helper()
	tk := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tk.Header["kid"] = kid
	s, err := tk.SignedString(key)
	require.NoError(t, err)
	return s
}

func testKeyID(t *testing.T, key *rsa.PrivateKey) string {
	t.Helper()
	id, err := keyID(&key.PublicKey)
	require.NoError(t, err)
	return id
}

func tokenHeader(t *testing.T, tk string) map[string]any {
	t.Helper()
	token, _, err := jwt.NewParser().ParseUnverified(tk, jwt.MapClaims{})
	require.NoError(t, err)
	return token.Header
}

// A token says the key it is signed with, as the digest of the key in the
// certificate of the cluster ca, which an operator computes with openssl.
func TestCreateTokenNamesItsSignKey(t *testing.T) {
	key := testKey(t)
	jwtSignKey.Store(key)
	t.Cleanup(func() { jwtSignKey.Store(nil) })

	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	sum := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	want := "osvc:" + base64.RawURLEncoding.EncodeToString(sum[:])

	tk, _, err := (&JWTCreator{}).CreateToken(time.Minute, map[string]any{"sub": "alice"})
	require.NoError(t, err)
	header := tokenHeader(t, tk)
	assert.Equal(t, want, header["kid"])
	assert.Equal(t, "RS256", header["alg"])
	assert.Len(t, want, 48)

	// So does the token of a node for its peers, and a console ticket,
	// which are created the same way.
	tk, err = CreateNodeToken()
	require.NoError(t, err)
	assert.Equal(t, want, tokenHeader(t, tk)["kid"])

	// The id is of the key: another key has another id.
	assert.NotEqual(t, want, testKeyID(t, testKey(t)))
}

// A token naming its key is verified with that key and no other.
func TestJWTStrategyVerifiesWithTheKeyATokenNames(t *testing.T) {
	authCache = newCache()
	current, former := testKey(t), testKey(t)
	s := newJWTStrategy(&current.PublicKey, []*rsa.PublicKey{&former.PublicKey})
	claims := func() jwt.MapClaims {
		return jwt.MapClaims{"sub": "alice", "exp": time.Now().Add(time.Hour).Unix()}
	}

	for name, key := range map[string]*rsa.PrivateKey{"the cluster ca": current, "a former ca": former} {
		t.Run(name, func(t *testing.T) {
			tk := signedTokenWithKeyID(t, key, testKeyID(t, key), claims())
			token, _, err := jwt.NewParser().ParseUnverified(tk, &apiClaims{})
			require.NoError(t, err)
			got, err := s.keyFunc(token)
			require.NoError(t, err)
			assert.Same(t, &key.PublicKey, got, "the verifier is handed one key, the one named")

			info, err := s.Authenticate(context.Background(), bearerRequest(t, tk))
			require.NoError(t, err)
			assert.Equal(t, "alice", info.Username)
		})
	}

	// A token of the former ca naming the key of the current one is
	// verified with the key it names, and refused: the others are not
	// tried.
	tk := signedTokenWithKeyID(t, former, testKeyID(t, current), claims())
	_, err := s.Authenticate(context.Background(), bearerRequest(t, tk))
	assert.ErrorIs(t, err, jwt.ErrTokenSignatureInvalid)
}

// A token whose kid is not of a cluster authority is refused before any
// signature is verified. The tokens here are signed with the key of the
// cluster ca: verified, with any of the keys, they would be accepted.
func TestJWTStrategyRefusesAKeyIDWithNoSignatureCheck(t *testing.T) {
	current, former, unknown := testKey(t), testKey(t), testKey(t)
	s := newJWTStrategy(&current.PublicKey, []*rsa.PublicKey{&former.PublicKey})

	for name, kid := range map[string]any{
		"the kid of an openid provider": "k1",
		"the id of an unknown key":      testKeyID(t, unknown),
		"an id that is not a digest":    "osvc:",
		"an empty kid":                  "",
		"a kid that is not a string":    42,
		"the prefix in another case":    "OSVC:" + testKeyID(t, current)[len(keyIDPrefix):],
	} {
		t.Run(name, func(t *testing.T) {
			authCache = newCache()
			tk := signedTokenWithKeyID(t, current, kid, jwt.MapClaims{"sub": "alice", "exp": time.Now().Add(time.Hour).Unix()})
			token, _, err := jwt.NewParser().ParseUnverified(tk, &apiClaims{})
			require.NoError(t, err)
			got, err := s.keyFunc(token)
			assert.Error(t, err)
			assert.Nil(t, got, "the verifier is handed no key")

			_, err = s.Authenticate(context.Background(), bearerRequest(t, tk))
			require.Error(t, err)
			assert.ErrorIs(t, err, jwt.ErrTokenUnverifiable)
			assert.NotErrorIs(t, err, jwt.ErrTokenSignatureInvalid)
		})
	}
}

// A token of a node of a previous version has no kid header, and is verified
// with every key, as before.
func TestJWTStrategyVerifiesATokenWithNoKeyIDWithEveryKey(t *testing.T) {
	authCache = newCache()
	current, former, unknown := testKey(t), testKey(t), testKey(t)
	s := newJWTStrategy(&current.PublicKey, []*rsa.PublicKey{&former.PublicKey})
	claims := func() jwt.MapClaims {
		return jwt.MapClaims{"sub": "alice", "exp": time.Now().Add(time.Hour).Unix()}
	}

	tk := signedToken(t, former, claims())
	require.NotContains(t, tokenHeader(t, tk), "kid")
	token, _, err := jwt.NewParser().ParseUnverified(tk, &apiClaims{})
	require.NoError(t, err)
	got, err := s.keyFunc(token)
	require.NoError(t, err)
	set, ok := got.(jwt.VerificationKeySet)
	require.True(t, ok)
	assert.Len(t, set.Keys, 2)

	_, err = s.Authenticate(context.Background(), bearerRequest(t, tk))
	assert.NoError(t, err)
	_, err = s.Authenticate(context.Background(), bearerRequest(t, signedToken(t, current, claims())))
	assert.NoError(t, err)
	_, err = s.Authenticate(context.Background(), bearerRequest(t, signedToken(t, unknown, claims())))
	assert.ErrorIs(t, err, jwt.ErrTokenSignatureInvalid)
}

// The strategy initialized from the files knows the id of the key of each
// authority of the verify file, and verifies what CreateToken signs.
func TestInitJWTKnowsTheKeyIDOfEachAuthority(t *testing.T) {
	authCache = newCache()
	current, former := testKey(t), testKey(t)
	filer := newTestJWTFiler(t, current, former)
	t.Cleanup(func() { jwtSignKey.Store(nil) })

	_, strategy, err := initJWT(context.Background(), filer)
	require.NoError(t, err)
	s := strategy.(*jwtStrategy)
	assert.Len(t, s.keys, 2)
	assert.True(t, s.keys[testKeyID(t, current)].Equal(&current.PublicKey))
	assert.True(t, s.keys[testKeyID(t, former)].Equal(&former.PublicKey))

	tk, err := CreateNodeToken()
	require.NoError(t, err)
	_, err = s.Authenticate(context.Background(), bearerRequest(t, tk))
	assert.NoError(t, err)
}

// openIDFixtureWithFetches is newOpenIDFixture, with the count of the
// fetches of the key set of the provider.
func openIDFixtureWithFetches(t *testing.T) (*openIDFixture, *int64) {
	t.Helper()
	key := testKey(t)
	var keys atomic.Value
	keys.Store([]jsonWebKey{rsaJWK(t, "k1", key)})
	srv, fetches := jwksServer(t, &keys)
	return &openIDFixture{
		key: key,
		strategy: &openIDStrategy{
			jwks:     newJWKS(srv.URL),
			issuer:   testIssuer,
			clientID: testClientID,
		},
	}, fetches
}

// A token of the cluster the jwt strategy refused reaches the openid one,
// which must not ask the provider for a key the provider never had.
func TestOpenIDRefusesAClusterKeyIDWithoutAFetch(t *testing.T) {
	authCache = newCache()
	ca := testKey(t)
	jwtSignKey.Store(ca)
	t.Cleanup(func() { jwtSignKey.Store(nil) })
	f, fetches := openIDFixtureWithFetches(t)
	union := Union{newJWTStrategy(&ca.PublicKey, nil), f.strategy}

	expired, _, err := (&JWTCreator{}).CreateToken(-time.Minute, map[string]any{"sub": "alice"})
	require.NoError(t, err)
	r := bearerRequest(t, expired)
	for i := 0; i < 3; i++ {
		_, err = union.AuthenticateRequest(r)
		require.Error(t, err)
	}
	assert.ErrorContains(t, err, "strategies/openid: ")
	assert.ErrorContains(t, err, "token is signed with a cluster key")
	assert.EqualValues(t, 0, atomic.LoadInt64(fetches), "the key set of the provider was fetched for a cluster token")
	assert.Equal(t, `Bearer error="invalid_token", error_description="the token is expired"`, Challenge(r, err))

	// So with a key set loaded, where an unknown kid is what refetches.
	_, err = union.AuthenticateRequest(bearerRequest(t, f.idToken(t, validClaims())))
	require.NoError(t, err)
	require.EqualValues(t, 1, atomic.LoadInt64(fetches))
	_, err = union.AuthenticateRequest(r)
	require.Error(t, err)
	// A cluster token of a key no authority has, as after the former ca
	// left the cluster ca keyword.
	gone := signedTokenWithKeyID(t, testKey(t), testKeyID(t, testKey(t)), jwt.MapClaims{"sub": "alice", "exp": time.Now().Add(time.Hour).Unix()})
	_, err = union.AuthenticateRequest(bearerRequest(t, gone))
	require.Error(t, err)
	assert.EqualValues(t, 1, atomic.LoadInt64(fetches))
}

// The token of an openid user goes through the jwt strategy untouched: it
// is accepted, and when expired, said expired.
func TestOpenIDTokenThroughTheJWTStrategy(t *testing.T) {
	authCache = newCache()
	ca := testKey(t)
	f, _ := openIDFixtureWithFetches(t)
	union := Union{newJWTStrategy(&ca.PublicKey, nil), f.strategy}

	info, err := union.AuthenticateRequest(bearerRequest(t, f.idToken(t, validClaims())))
	require.NoError(t, err)
	assert.Equal(t, StrategyJWTOpenID, info.Strategy)

	claims := validClaims()
	claims["exp"] = time.Now().Add(-time.Minute).Unix()
	r := bearerRequest(t, f.idToken(t, claims))
	_, err = union.AuthenticateRequest(r)
	require.Error(t, err)
	assert.ErrorContains(t, err, "strategies/jwt: ")
	assert.ErrorContains(t, err, "the token key id is not of a cluster key")
	assert.Equal(t, `Bearer error="invalid_token", error_description="the token is expired"`, Challenge(r, err))
}
