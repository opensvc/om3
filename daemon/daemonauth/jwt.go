package daemonauth

import (
	"context"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/ssh"

	"github.com/opensvc/om3/v3/core/console"
	"github.com/opensvc/om3/v3/core/vsockauth"
	"github.com/opensvc/om3/v3/daemon/rbac"
	"github.com/opensvc/om3/v3/util/hostname"
)

type (
	// JWTCreator implements CreateUserToken method
	JWTCreator struct{}

	// apiClaims defines api claims.
	//
	// RegisteredClaims is embedded by value: as a pointer it stays nil
	// for a token that carries none of the registered claims, and the
	// validator dereferences it to read the expiration.
	apiClaims struct {
		Grant    []string `json:"grant"`
		TokenUse string   `json:"token_use"`
		jwt.RegisteredClaims
	}

	// JWTFiler is the interface that groups the SignKey and VerifyKeyFile
	// methods for JWT auth: the sign key is read where it is kept, not
	// from a file, and the verify keys from the file of the trusted
	// certificates.
	JWTFiler interface {
		SignKey() ([]byte, error)
		VerifyKeyFile() string
	}
)

var (
	jwtSignKey atomic.Pointer[rsa.PrivateKey] // Stores the RSA private key for signing

	// jwtVerifyKeySign is the jwt verify key signature initialized during initAuthJWT
	jwtVerifyKeySign string
)

const (
	// TkUseClaim is a constant used as the key to identify the token usage type in claims or authentication context.
	TkUseClaim = "token_use"

	// TkUseAccess represents the token usage type for access tokens.
	TkUseAccess = "access"

	// TkUseRefresh represents the token usage type for refresh tokens.
	TkUseRefresh = "refresh"

	// TkUseProxy represents the token usage type for proxy tokens.
	TkUseProxy = "proxy"

	// keyIDPrefix starts the kid header of the tokens this cluster signs.
	// No strategy has to try its keys to know whose a token is: one with
	// this prefix is of a cluster ca, one with another kid is not.
	keyIDPrefix = "osvc:"
)

// keyID returns the kid header of the tokens signed with the private key of
// key: the prefix, then the sha256 of the key as a certificate holds it, the
// DER SubjectPublicKeyInfo, in unpadded url base64. It is what
//
//	openssl x509 -in ca.crt -noout -pubkey | openssl pkey -pubin -outform der | openssl dgst -sha256 -binary | basenc --base64url
//
// prints, less the padding.
func keyID(key *rsa.PublicKey) (string, error) {
	b, err := x509.MarshalPKIXPublicKey(key)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return keyIDPrefix + base64.RawURLEncoding.EncodeToString(sum[:]), nil
}

// bearerToken returns the token of an Authorization: Bearer header.
//
// The scheme is matched case sensitively, as the previous implementation
// did, and as every client of this api sends it.
func bearerToken(r *http.Request) (string, error) {
	header := strings.TrimSpace(r.Header.Get("Authorization"))
	scheme, tk, found := strings.Cut(header, " ")
	if !found || scheme != "Bearer" || tk == "" {
		return "", fmt.Errorf("request has no bearer token")
	}
	return tk, nil
}

// jwtStrategy authenticates the tokens this cluster issues itself, the
// ones signed with the cluster CA private key.
//
// The tokens are signed with the key of system/sec/ca, the first authority
// of the verify file, and verified with the keys of the others too: a token
// signed before a rotation of the key of the cluster ca stays valid until it
// expires, while the cluster ca keyword lists the former one.
//
// A token names the key it is signed with in its kid header, see keyID, and
// is verified with that one. A token of a node of a previous version names
// none, and is verified with each.
type jwtStrategy struct {
	verifyKey *rsa.PublicKey

	// otherKeys are the keys of the other authorities of the verify file.
	otherKeys []*rsa.PublicKey

	// keys are verifyKey and otherKeys, by the id a token names them with.
	keys map[string]*rsa.PublicKey
}

// newJWTStrategy returns the strategy verifying with the key of the cluster
// ca and the keys of the other authorities. A key that has no id is still
// tried on the tokens naming none.
func newJWTStrategy(verifyKey *rsa.PublicKey, otherKeys []*rsa.PublicKey) *jwtStrategy {
	t := &jwtStrategy{
		verifyKey: verifyKey,
		otherKeys: otherKeys,
		keys:      make(map[string]*rsa.PublicKey),
	}
	for _, key := range append([]*rsa.PublicKey{verifyKey}, otherKeys...) {
		if id, err := keyID(key); err == nil {
			t.keys[id] = key
		}
	}
	return t
}

// keyFunc returns the key a token is verified with, the one its kid header
// names, or the keys when it has no kid header.
//
// The header is read before the signature is verified, so it is what the
// sender chose: it chooses among the keys of the authorities, or a refusal.
// A kid that is not of this cluster is the one of a token of the openid
// provider, on its way to the next strategy: it is refused here with no
// signature verified, which was one rsa verification per authority at each
// request of an openid user. So is the id of a key that is not, or no
// longer, of an authority.
func (t *jwtStrategy) keyFunc(token *jwt.Token) (interface{}, error) {
	if v, ok := token.Header["kid"]; ok {
		kid, _ := v.(string)
		if !strings.HasPrefix(kid, keyIDPrefix) {
			return nil, fmt.Errorf("the token key id is not of a cluster key")
		}
		key, ok := t.keys[kid]
		if !ok {
			return nil, fmt.Errorf("the token key id %.64q is of no cluster authority", kid)
		}
		return key, nil
	}
	if len(t.otherKeys) == 0 {
		return t.verifyKey, nil
	}
	set := jwt.VerificationKeySet{Keys: []jwt.VerificationKey{t.verifyKey}}
	for _, k := range t.otherKeys {
		set.Keys = append(set.Keys, k)
	}
	return set, nil
}

func (t *jwtStrategy) Authenticate(_ context.Context, r *http.Request) (*Info, error) {
	tkString, err := bearerToken(r)
	if err != nil {
		return nil, fmt.Errorf("strategies/jwt: %w", err)
	}
	key := cacheKey(StrategyJWT, tkString)
	if info, ok := authCache.get(key); ok {
		return info, nil
	}
	claims := &apiClaims{}
	// Without WithValidMethods a token naming a signing method we never
	// issue is handed to that method's verifier with our rsa key, and
	// what happens next is that package's business rather than ours.
	// WithExpirationRequired refuses the token that has no exp claim,
	// which is the one that never stops being valid.
	if _, err := jwt.ParseWithClaims(tkString, claims,
		t.keyFunc,
		jwt.WithValidMethods([]string{jwt.SigningMethodRS256.Alg()}),
		jwt.WithExpirationRequired(),
	); err != nil {
		return nil, fmt.Errorf("strategies/jwt: %w", err)
	}
	if claims.TokenUse == console.TokenUse {
		// A console ticket is signed with the key the access tokens are
		// signed with, and opens a console session, nothing else.
		return nil, fmt.Errorf("strategies/jwt: a console ticket is no api credential")
	}
	if claims.TokenUse == vsockauth.TokenUse {
		// So is the token of a hypervisor, which a guest receives.
		return nil, fmt.Errorf("strategies/jwt: a hypervisor token is no api credential")
	}
	info := &Info{
		Username: claims.Subject,
		Strategy: StrategyJWT,
		Issuer:   claims.Issuer,
		TokenUse: claims.TokenUse,
		Grants:   claims.Grant,
	}
	authCache.set(key, info, time.Until(claims.ExpiresAt.Time))
	return info, nil
}

// initJWT initializes the JWT authentication strategy using provided configuration and context.
// It returns the strategy name ("jwt"), an instance of the Strategy, and any error encountered.
func initJWT(_ context.Context, i interface{}) (string, Strategy, error) {
	name := "jwt"
	verifyKey, signKey, err := initAuthJWT(i)
	if err != nil {
		return name, nil, err
	}
	jwtSignKey.Store(signKey)
	var otherKeys []*rsa.PublicKey
	if f, ok := i.(JWTFiler); ok {
		if b, err := os.ReadFile(f.VerifyKeyFile()); err == nil {
			otherKeys = otherRSAPublicKeys(b, verifyKey)
		}
	}
	return name, newJWTStrategy(verifyKey, otherKeys), nil
}

// otherRSAPublicKeys returns the rsa public keys of the certificates of b,
// but first.
func otherRSAPublicKeys(b []byte, first *rsa.PublicKey) []*rsa.PublicKey {
	l := make([]*rsa.PublicKey, 0)
	for {
		var block *pem.Block
		if block, b = pem.Decode(b); block == nil {
			return l
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			continue
		}
		key, ok := cert.PublicKey.(*rsa.PublicKey)
		if !ok || key.Equal(first) || slices.ContainsFunc(l, func(k *rsa.PublicKey) bool { return k.Equal(key) }) {
			continue
		}
		l = append(l, key)
	}
}

// initAuthJWT initialize auth JWT and returns verify key and sign key
func initAuthJWT(i interface{}) (*rsa.PublicKey, *rsa.PrivateKey, error) {
	var (
		err error

		verifyBytes []byte
		signBytes   []byte

		signKey   *rsa.PrivateKey
		verifyKey *rsa.PublicKey
	)

	f, ok := i.(JWTFiler)
	if !ok {
		return nil, nil, fmt.Errorf("missing sign and verify files")
	}
	verifyKeyFile := f.VerifyKeyFile()
	if verifyKeyFile == "" {
		return nil, nil, fmt.Errorf("jwt undefined file: verify key")
	}

	if signBytes, err = f.SignKey(); err != nil {
		return nil, nil, fmt.Errorf("%w: jwt sign key", err)
	}
	if verifyBytes, err = os.ReadFile(verifyKeyFile); err != nil {
		return nil, nil, fmt.Errorf("%w: jwt verify key file", err)
	}
	if signKey, err = jwt.ParseRSAPrivateKeyFromPEM(signBytes); err != nil {
		return nil, nil, fmt.Errorf("%w: parse RSA private key from sign key", err)
	}
	if verifyKey, err = jwt.ParseRSAPublicKeyFromPEM(verifyBytes); err != nil {
		return nil, nil, fmt.Errorf("%w: parse RSA public key from verify key file content", err)
	}
	if pk, err := ssh.NewPublicKey(verifyKey); err != nil {
		jwtVerifyKeySign = fmt.Sprintf("can't read public key:%s", err)
	} else {
		jwtVerifyKeySign = ssh.FingerprintLegacyMD5(pk)
	}
	return verifyKey, signKey, nil
}

// CreateToken implements CreateToken interface for `daemonapi.JWTCreater`.
// It generates a JWT with the specified duration and custom claims,
// returning the token, expiration time, and error if any.
//
// The kid header of the token is the id of the key it is signed with, for
// the node verifying it to pick that key among the ones of the authorities,
// and to tell the token from one of the openid provider.
func (*JWTCreator) CreateToken(duration time.Duration, xClaims map[string]interface{}) (tk string, expiredAt time.Time, err error) {
	signKey := jwtSignKey.Load()
	if signKey == nil {
		// This returned an empty token and no error, which the caller
		// then sent as its bearer and read the 401 back as a credentials
		// problem, at the other end of the cluster from the node whose
		// jwt strategy failed to initialize.
		err = fmt.Errorf("jwt sign key is not loaded")
		return
	}
	expiredAt = time.Now().Add(duration)
	allClaims := make(jwt.MapClaims)
	allClaims["exp"] = expiredAt.Unix()

	for c, v := range xClaims {
		allClaims[c] = v
	}

	// Create a new token with RS256 signing method and the claims
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, allClaims)
	if token.Header["kid"], err = keyID(&signKey.PublicKey); err != nil {
		err = fmt.Errorf("jwt sign key id: %w", err)
		return
	}

	// Sign the token using the RSA private key
	if tk, err = token.SignedString(signKey); err != nil {
		return
	}

	if tk == "" {
		err = fmt.Errorf("empty token")
	}
	return
}

// nodeTokenDuration is how long a node to node token is valid. It covers
// one request, and the clock difference between the node that signs it
// and the peer that verifies it.
const nodeTokenDuration = 5 * time.Second

// CreateNodeToken returns a bearer token authenticating the local node to
// its peers, with the root grant.
//
// This is what node to node api calls use. They used to send the cluster
// secret as a basic auth password, which the peer compared to its own
// copy: the secret is also the key every sec object is encrypted with, so
// a call that reached the wrong listener handed over more than access to
// one config file. The token is signed with the cluster CA private key,
// which every node of the cluster has, so any peer verifies it, and it is
// worthless five seconds later.
func CreateNodeToken() (string, error) {
	nodename := hostname.Hostname()
	tk, _, err := (&JWTCreator{}).CreateToken(nodeTokenDuration, map[string]any{
		"sub":      nodename,
		"iss":      nodename,
		"grant":    []string{rbac.GrantRoot.String()},
		TkUseClaim: TkUseAccess,
	})
	if err != nil {
		return "", fmt.Errorf("create node token: %w", err)
	}
	return tk, nil
}
