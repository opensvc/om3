package daemonauth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/console"
	"github.com/opensvc/om3/v3/core/vsockauth"
)

func testKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	return key
}

// signedToken returns a token signed with key, from the claims as they
// would be written by CreateToken.
func signedToken(t *testing.T, key *rsa.PrivateKey, claims jwt.MapClaims) string {
	t.Helper()
	s, err := jwt.NewWithClaims(jwt.SigningMethodRS256, claims).SignedString(key)
	require.NoError(t, err)
	return s
}

func bearerRequest(t *testing.T, tk string) *http.Request {
	t.Helper()
	r, err := http.NewRequest(http.MethodGet, "https://localhost/api/whoami", nil)
	require.NoError(t, err)
	if tk != "" {
		r.Header.Set("Authorization", "Bearer "+tk)
	}
	return r
}

func TestBearerToken(t *testing.T) {
	for name, tc := range map[string]struct {
		header string
		want   string
	}{
		"a bearer token":            {"Bearer abc", "abc"},
		"padded":                    {"  Bearer abc  ", "abc"},
		"no header":                 {"", ""},
		"another scheme":            {"Basic abc", ""},
		"the wrong case":            {"bearer abc", ""},
		"a scheme and nothing else": {"Bearer", ""},
		"an empty token":            {"Bearer ", ""},
	} {
		t.Run(name, func(t *testing.T) {
			r, err := http.NewRequest(http.MethodGet, "https://localhost/", nil)
			require.NoError(t, err)
			if tc.header != "" {
				r.Header.Set("Authorization", tc.header)
			}
			tk, err := bearerToken(r)
			if tc.want == "" {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tc.want, tk)
			}
		})
	}
}

func TestJWTStrategyAcceptsATokenThisClusterIssued(t *testing.T) {
	authCache = newCache()
	key := testKey(t)
	s := newJWTStrategy(&key.PublicKey, nil)
	tk := signedToken(t, key, jwt.MapClaims{
		"sub":      "alice",
		"iss":      "node1",
		"grant":    []string{"root"},
		TkUseClaim: TkUseAccess,
		"exp":      time.Now().Add(time.Minute).Unix(),
	})

	info, err := s.Authenticate(context.Background(), bearerRequest(t, tk))
	require.NoError(t, err)
	assert.Equal(t, "alice", info.Username)
	assert.Equal(t, "node1", info.Issuer)
	assert.Equal(t, StrategyJWT, info.Strategy)
	assert.Equal(t, TkUseAccess, info.TokenUse)
	assert.Equal(t, []string{"root"}, info.Grants)

	// The second request is answered from the cache, with the same
	// decision.
	again, err := s.Authenticate(context.Background(), bearerRequest(t, tk))
	require.NoError(t, err)
	assert.Same(t, info, again)
}

func TestJWTStrategyRefusals(t *testing.T) {
	key := testKey(t)
	other := testKey(t)

	hs256 := func(t *testing.T) string {
		s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
			"sub": "alice",
			"exp": time.Now().Add(time.Minute).Unix(),
		}).SignedString([]byte("secret"))
		require.NoError(t, err)
		return s
	}

	for name, tc := range map[string]struct {
		token func(t *testing.T) string
	}{
		"a token signed by someone else": {func(t *testing.T) string {
			return signedToken(t, other, jwt.MapClaims{"sub": "alice", "exp": time.Now().Add(time.Minute).Unix()})
		}},
		"an expired token": {func(t *testing.T) string {
			return signedToken(t, key, jwt.MapClaims{"sub": "alice", "exp": time.Now().Add(-time.Minute).Unix()})
		}},
		"a token that never expires": {func(t *testing.T) string {
			return signedToken(t, key, jwt.MapClaims{"sub": "alice"})
		}},
		// The signing method is checked before the key is asked for: an
		// hmac token must not be verified with a public key, whether or
		// not that happens to fail on its own.
		"a token signed with an hmac": {hs256},
		"not a token at all": {func(t *testing.T) string {
			return "hello"
		}},
	} {
		t.Run(name, func(t *testing.T) {
			authCache = newCache()
			s := newJWTStrategy(&key.PublicKey, nil)
			_, err := s.Authenticate(context.Background(), bearerRequest(t, tc.token(t)))
			assert.Error(t, err)
		})
	}
}

func TestJWTStrategyNeedsABearerToken(t *testing.T) {
	authCache = newCache()
	key := testKey(t)
	s := newJWTStrategy(&key.PublicKey, nil)
	_, err := s.Authenticate(context.Background(), bearerRequest(t, ""))
	assert.Error(t, err)
}

func TestCreateTokenWithoutASignKey(t *testing.T) {
	// The daemon that failed to load its sign key must say so here,
	// rather than hand out an empty token for a peer to reject.
	jwtSignKey.Store(nil)
	_, _, err := (&JWTCreator{}).CreateToken(time.Minute, map[string]any{"sub": "alice"})
	assert.Error(t, err)
}

func TestCreateNodeTokenIsAcceptedByTheJWTStrategy(t *testing.T) {
	authCache = newCache()
	key := testKey(t)
	jwtSignKey.Store(key)
	defer jwtSignKey.Store(nil)

	tk, err := CreateNodeToken()
	require.NoError(t, err)

	s := newJWTStrategy(&key.PublicKey, nil)
	info, err := s.Authenticate(context.Background(), bearerRequest(t, tk))
	require.NoError(t, err)
	assert.Equal(t, []string{"root"}, info.Grants)
	assert.NotEmpty(t, info.Username)
	assert.Equal(t, info.Username, info.Issuer, "a node token is issued by the node it is about")
}

// A console ticket is signed with the key the access tokens are signed
// with, and is no credential of the api.
func TestConsoleTicketIsNoAPICredential(t *testing.T) {
	key := testKey(t)
	jwtSignKey.Store(key)
	t.Cleanup(func() { jwtSignKey.Store(nil) })
	ticket, err := console.NewTicket("alice", "n1", console.Target{Node: "n1", Path: "ns1/svc/web", Kind: console.KindTTY})
	require.NoError(t, err)
	tk, _, err := (&JWTCreator{}).CreateToken(console.TicketDuration, ticket.Claims())
	require.NoError(t, err)

	// The ticket is one the console accepts.
	_, err = console.ParseTicket(tk, &key.PublicKey)
	require.NoError(t, err)

	_, err = (newJWTStrategy(&key.PublicKey, nil)).Authenticate(context.Background(), bearerRequest(t, tk))
	assert.ErrorContains(t, err, "console ticket")
}

// A token of a hypervisor goes to a guest, which is not to use it on the api
// of the cluster signing it.
func TestHypervisorTokenIsNoAPICredential(t *testing.T) {
	key := testKey(t)
	tk, err := vsockauth.NewToken(key, "de857c8e-280f-49ba-a9e5-b488688f2c8e")
	require.NoError(t, err)
	_, err = (newJWTStrategy(&key.PublicKey, nil)).Authenticate(context.Background(), bearerRequest(t, tk))
	assert.ErrorContains(t, err, "hypervisor token")
}

// A token signed with the key of a former ca the verify file still holds,
// as after a rotation, is accepted, and one of a key it does not hold is not.
func TestJWTStrategyAcceptsATokenOfAFormerCA(t *testing.T) {
	authCache = newCache()
	current, former, other := testKey(t), testKey(t), testKey(t)
	certPEM := func(key *rsa.PrivateKey) []byte {
		tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
		require.NoError(t, err)
		return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	}
	bundle := append(certPEM(current), certPEM(former)...)
	s := newJWTStrategy(&current.PublicKey, otherRSAPublicKeys(bundle, &current.PublicKey))
	require.Len(t, s.otherKeys, 1)
	claims := func() jwt.MapClaims {
		return jwt.MapClaims{"sub": "alice", "exp": time.Now().Add(time.Hour).Unix()}
	}
	_, err := s.Authenticate(context.Background(), bearerRequest(t, signedToken(t, current, claims())))
	assert.NoError(t, err)
	_, err = s.Authenticate(context.Background(), bearerRequest(t, signedToken(t, former, claims())))
	assert.NoError(t, err)
	_, err = s.Authenticate(context.Background(), bearerRequest(t, signedToken(t, other, claims())))
	assert.Error(t, err)
}

// The 401 tells a client presenting a well-signed but expired token that it
// is expired, a client presenting another refused token that it is invalid,
// and a client presenting none the scheme alone, as RFC 6750 words it.
func TestChallenge(t *testing.T) {
	key := testKey(t)
	other := testKey(t)
	authenticate := func(t *testing.T, r *http.Request) error {
		authCache = newCache()
		s := Union{newJWTStrategy(&key.PublicKey, nil)}
		_, err := s.AuthenticateRequest(r)
		require.Error(t, err)
		return err
	}
	expired := bearerRequest(t, signedToken(t, key, jwt.MapClaims{"sub": "alice", "exp": time.Now().Add(-time.Minute).Unix()}))
	assert.Equal(t, `Bearer error="invalid_token", error_description="the token is expired"`, Challenge(expired, authenticate(t, expired)))

	// The expiry of a token signed by someone else is not told.
	foreign := bearerRequest(t, signedToken(t, other, jwt.MapClaims{"sub": "alice", "exp": time.Now().Add(-time.Minute).Unix()}))
	assert.Equal(t, `Bearer error="invalid_token"`, Challenge(foreign, authenticate(t, foreign)))

	none := bearerRequest(t, "")
	assert.Equal(t, "Bearer", Challenge(none, authenticate(t, none)))

	basic := bearerRequest(t, "")
	basic.SetBasicAuth("alice", "secret")
	assert.Equal(t, "Bearer", Challenge(basic, authenticate(t, basic)))
}

// testJWTFiler is what initJWT reads the keys of the cluster from.
type testJWTFiler struct {
	signKey    []byte
	verifyFile string
}

func (f testJWTFiler) SignKey() ([]byte, error) { return f.signKey, nil }
func (f testJWTFiler) VerifyKeyFile() string    { return f.verifyFile }

// newTestJWTFiler returns the files of a cluster whose ca has the first key,
// the others being the keys of its former authorities.
func newTestJWTFiler(t testing.TB, keys ...*rsa.PrivateKey) testJWTFiler {
	t.Helper()
	var bundle []byte
	for i, key := range keys {
		tmpl := &x509.Certificate{SerialNumber: big.NewInt(int64(i + 1)), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
		require.NoError(t, err)
		bundle = append(bundle, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})...)
	}
	verifyFile := filepath.Join(t.TempDir(), "ca_certificates")
	require.NoError(t, os.WriteFile(verifyFile, bundle, 0o600))
	return testJWTFiler{
		signKey:    pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(keys[0])}),
		verifyFile: verifyFile,
	}
}
