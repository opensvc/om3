package daemonauth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
)

// benchCluster is the jwt strategy of a cluster with the authorities of the
// dev cluster, a ca and 3 former ones, of 4096 bit keys, and the openid
// strategy next to it.
func benchCluster(b *testing.B) (Union, []*rsa.PrivateKey, *rsa.PrivateKey) {
	b.Helper()
	keys := make([]*rsa.PrivateKey, 4)
	for i := range keys {
		key, err := rsa.GenerateKey(rand.Reader, 4096)
		require.NoError(b, err)
		keys[i] = key
	}
	_, jwtStrategy, err := initJWT(context.Background(), newTestJWTFiler(b, keys...))
	require.NoError(b, err)
	b.Cleanup(func() { jwtSignKey.Store(nil) })

	// The key of the provider is of the size of the keys of the cluster,
	// as on the dev cluster: a signature of another size is refused by
	// each key before the rsa operation.
	provider, err := rsa.GenerateKey(rand.Reader, 4096)
	require.NoError(b, err)
	var set atomic.Value
	set.Store([]jsonWebKey{{Kid: "k1", Kty: "RSA", Alg: "RS256", Use: "sig",
		N: b64(provider.PublicKey.N.Bytes()), E: b64(big.NewInt(int64(provider.PublicKey.E)).Bytes())}})
	srv := benchJWKSServer(b, &set)
	return Union{jwtStrategy, &openIDStrategy{jwks: newJWKS(srv), issuer: testIssuer, clientID: testClientID}}, keys, provider
}

// BenchmarkOpenIDTokenRequest is the authentication of a request of an
// openid user: the jwt strategy first, which refuses the token, then the
// openid one. cached is the request of a client polling, the token accepted
// less than cacheTTL ago; uncached is its first.
//
// The requests are of 16 users: what a key that did not sign a token costs
// to say so depends on the signature, refused before the rsa operation when
// it is not below the modulus of the key.
func BenchmarkOpenIDTokenRequest(b *testing.B) {
	union, _, provider := benchCluster(b)
	requests := make([]*http.Request, 16)
	for i := range requests {
		claims := validClaims()
		claims["exp"] = time.Now().Add(time.Hour).Unix()
		claims["preferred_username"] = fmt.Sprintf("user%d", i)
		tk := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
		tk.Header["kid"] = "k1"
		s, err := tk.SignedString(provider)
		require.NoError(b, err)
		requests[i] = benchRequest(b, s)
	}

	b.Run("cached", func(b *testing.B) {
		authCache = newCache()
		b.ReportAllocs()
		i := 0
		for b.Loop() {
			if _, err := union.AuthenticateRequest(requests[i%len(requests)]); err != nil {
				b.Fatal(err)
			}
			i++
		}
	})
	b.Run("uncached", func(b *testing.B) {
		b.ReportAllocs()
		i := 0
		for b.Loop() {
			authCache = newCache()
			if _, err := union.AuthenticateRequest(requests[i%len(requests)]); err != nil {
				b.Fatal(err)
			}
			i++
		}
	})
}

// BenchmarkClusterTokenRequest is the first request with a token of the
// cluster, signed with the key of its ca, or of the last of its former
// authorities.
func BenchmarkClusterTokenRequest(b *testing.B) {
	union, keys, _ := benchCluster(b)
	for name, key := range map[string]*rsa.PrivateKey{"ca": keys[0], "former": keys[len(keys)-1]} {
		jwtSignKey.Store(key)
		s, _, err := (&JWTCreator{}).CreateToken(time.Hour, map[string]any{"sub": "alice"})
		require.NoError(b, err)
		r := benchRequest(b, s)
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				authCache = newCache()
				if _, err := union.AuthenticateRequest(r); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkCreateToken is the signature of a token.
func BenchmarkCreateToken(b *testing.B) {
	key, err := rsa.GenerateKey(rand.Reader, 4096)
	require.NoError(b, err)
	jwtSignKey.Store(key)
	b.Cleanup(func() { jwtSignKey.Store(nil) })
	b.ReportAllocs()
	for b.Loop() {
		if _, _, err := (&JWTCreator{}).CreateToken(time.Hour, map[string]any{"sub": "alice"}); err != nil {
			b.Fatal(err)
		}
	}
}

func b64(b []byte) string {
	return base64.RawURLEncoding.EncodeToString(b)
}

func benchJWKSServer(b *testing.B, keys *atomic.Value) string {
	b.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": keys.Load()})
	}))
	b.Cleanup(srv.Close)
	return srv.URL
}

func benchRequest(b *testing.B, tk string) *http.Request {
	b.Helper()
	r, err := http.NewRequest(http.MethodGet, "https://localhost/api/whoami", nil)
	if err != nil {
		b.Fatal(err)
	}
	r.Header.Set("Authorization", "Bearer "+tk)
	return r
}
