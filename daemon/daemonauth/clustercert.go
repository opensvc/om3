package daemonauth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"

	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/util/hostname"
)

type (
	// clusterCertStrategy authenticates a peer of a new ca of its own,
	// as a node of a v2 cluster with no ca bootstrapped one on its
	// upgrade, fetching the ca this node holds: its certificate is signed
	// by a ca this node does not trust, and its node token too.
	//
	// The client certificate is the one the peer says in its hb
	// messages, signed with the cluster secret, and the tls handshake
	// proves the peer holds its key. The strategy accepts only while both nodes
	// say their trust new, their cas differ, and for the route of the
	// configuration file of system/sec/ca of this node alone: once every
	// cluster node says the same ca, it accepts nothing, and it is not
	// initialized again. A node of an established ca has none.
	clusterCertStrategy struct{}
)

// StrategyClusterCert is the strategy of a peer of a new ca fetching the
// cluster ca.
const StrategyClusterCert = "clustercert"

// ClusterCertRoute returns the route of the configuration file of
// system/sec/ca of the node, the one route the strategy accepts.
func ClusterCertRoute(nodename string) string {
	return "/api/node/name/" + nodename + "/instance/path/system/sec/ca/config/file"
}

func (s *clusterCertStrategy) Authenticate(_ context.Context, r *http.Request) (*Info, error) {
	if r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
		return nil, fmt.Errorf("strategies/clustercert: request has no client certificate")
	}
	localhost := hostname.Hostname()
	if r.Method != http.MethodGet || r.URL.Path != ClusterCertRoute(localhost) {
		return nil, fmt.Errorf("strategies/clustercert: not the route of the cluster ca")
	}
	local := node.TrustData.GetByNode(localhost)
	if local == nil || local.State != node.TrustNew {
		return nil, fmt.Errorf("strategies/clustercert: the ca of this node is not new")
	}
	if !cluster.ConfigData.IsSet() {
		return nil, fmt.Errorf("strategies/clustercert: the cluster nodes are not known yet")
	}
	sum := sha256.Sum256(r.TLS.PeerCertificates[0].Raw)
	fingerprint := hex.EncodeToString(sum[:])
	for _, peer := range cluster.ConfigData.Get().Nodes {
		if peer == localhost {
			continue
		}
		trust := node.TrustData.GetByNode(peer)
		if trust == nil || trust.CertFingerprint != fingerprint {
			continue
		}
		if trust.State != node.TrustNew {
			return nil, fmt.Errorf("strategies/clustercert: the ca of peer %s is not new", peer)
		}
		if trust.CAFingerprint == local.CAFingerprint {
			return nil, fmt.Errorf("strategies/clustercert: peer %s has the ca of this node already", peer)
		}
		// Not cached: the trust of the nodes changes as they agree.
		return &Info{
			Username: peer,
			Strategy: StrategyClusterCert,
			Issuer:   localhost,
		}, nil
	}
	return nil, fmt.Errorf("strategies/clustercert: the client certificate is the one of no peer")
}

// initClusterCert initializes the strategy only while the ca of this node
// is new: a node of an established ca has no ca to agree on, and its
// refusals would all say this strategy refused. The listener publishes the
// trust of this node before the strategies are initialized, and initializes
// them again once it is established. Authenticate still checks the trust,
// which changes in between.
func initClusterCert(_ context.Context, _ any) (string, Strategy, error) {
	local := node.TrustData.GetByNode(hostname.Hostname())
	if local == nil || local.State != node.TrustNew {
		return StrategyClusterCert, nil, nil
	}
	return StrategyClusterCert, &clusterCertStrategy{}, nil
}
