package daemonauth

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/util/hostname"
)

// The strategy accepts the certificate a peer of a new ca says in its hb
// messages, on the route of the cluster ca of this node alone, while both
// nodes say their trust new and their cas differ.
func TestClusterCertStrategy(t *testing.T) {
	localhost := hostname.Hostname()
	peerCert := &x509.Certificate{Raw: []byte("the certificate of n2")}
	sum := sha256.Sum256(peerCert.Raw)
	peerCertFP := hex.EncodeToString(sum[:])

	if cluster.ConfigData.IsSet() {
		prevCluster := cluster.ConfigData.Get()
		t.Cleanup(func() { cluster.ConfigData.Set(prevCluster) })
	}
	t.Cleanup(node.InitData)
	cluster.ConfigData.Set(&cluster.Config{Nodes: []string{localhost, "n2"}})

	request := func(path string, certs ...*x509.Certificate) *http.Request {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.TLS = &tls.ConnectionState{PeerCertificates: certs}
		return r
	}
	route := ClusterCertRoute(localhost)
	s := &clusterCertStrategy{}

	set := func(local, peer node.Trust) {
		node.InitData()
		node.TrustData.Set(localhost, &local)
		node.TrustData.Set("n2", &peer)
	}
	localNew := node.Trust{State: node.TrustNew, CAFingerprint: "ca1"}
	peerNew := node.Trust{State: node.TrustNew, CAFingerprint: "ca2", CertFingerprint: peerCertFP}

	set(localNew, peerNew)
	info, err := s.Authenticate(t.Context(), request(route, peerCert))
	require.NoError(t, err)
	assert.Equal(t, "n2", info.Username)
	assert.Equal(t, StrategyClusterCert, info.Strategy)
	assert.Empty(t, info.Grants)

	cases := map[string]struct {
		local, peer node.Trust
		r           *http.Request
	}{
		"no client certificate":   {localNew, peerNew, request(route)},
		"another route":           {localNew, peerNew, request("/api/node/name/"+localhost+"/instance/path/system/sec/hb/config/file", peerCert)},
		"a certificate of nobody": {localNew, peerNew, request(route, &x509.Certificate{Raw: []byte("another")})},
		"this node established":   {node.Trust{State: node.TrustEstablished, CAFingerprint: "ca1"}, peerNew, request(route, peerCert)},
		"the peer established":    {localNew, node.Trust{State: node.TrustEstablished, CAFingerprint: "ca2", CertFingerprint: peerCertFP}, request(route, peerCert)},
		"the peer has the ca":     {localNew, node.Trust{State: node.TrustNew, CAFingerprint: "ca1", CertFingerprint: peerCertFP}, request(route, peerCert)},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			set(c.local, c.peer)
			_, err := s.Authenticate(t.Context(), c.r)
			assert.Error(t, err)
		})
	}

	t.Run("a node out of the cluster", func(t *testing.T) {
		set(localNew, node.Trust{})
		node.TrustData.Set("n9", &peerNew)
		_, err := s.Authenticate(t.Context(), request(route, peerCert))
		assert.Error(t, err)
	})
}

// The strategy is initialized only while the ca of this node is new.
func TestInitClusterCert(t *testing.T) {
	localhost := hostname.Hostname()
	t.Cleanup(node.InitData)
	for state, want := range map[node.TrustState]bool{
		node.TrustPending:     false,
		node.TrustNew:         true,
		node.TrustEstablished: false,
	} {
		node.InitData()
		node.TrustData.Set(localhost, &node.Trust{State: state, CAFingerprint: "ca1"})
		name, s, err := initClusterCert(context.Background(), nil)
		require.NoError(t, err)
		assert.Equal(t, StrategyClusterCert, name)
		assert.Equal(t, want, s != nil, "trust %s", state)
	}
	node.InitData()
	_, s, err := initClusterCert(context.Background(), nil)
	require.NoError(t, err)
	assert.Nil(t, s, "no trust published yet")
}
