package object

import (
	"sync"

	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/util/funcopt"
	"github.com/opensvc/om3/v3/util/key"
)

type (
	network struct {
		core
	}

	// Network is the network-kind object.
	//
	// It describes a network the cluster offers, the keywords of a
	// network#<name> section of the cluster configuration in its DEFAULT
	// section, the subnets the nodes allocate included, and the namespaces
	// its share lets name it. Every node applies a network as root, so the
	// networks are root's, in the system namespace, and hold no key.
	Network interface {
		Core
	}
)

var (
	networkKeywordStore     keywords.Store
	networkKeywordStoreOnce sync.Once
)

// networkKeywords returns the keywords of the DEFAULT section of a network
// object: the ones of a network section of the node configuration.
func networkKeywords() keywords.Store {
	networkKeywordStoreOnce.Do(func() {
		for _, kw := range NodeKeywordStore {
			if kw.Section != "network" {
				continue
			}
			clone := kw.Clone()
			clone.Section = "DEFAULT"
			clone.Kind = naming.NewKinds(naming.KindNetwork)
			networkKeywordStore = append(networkKeywordStore, clone)
		}
	})
	return networkKeywordStore
}

// NewNetwork allocates a network kind object.
func NewNetwork(path naming.Path, opts ...funcopt.O) (*network, error) {
	s := &network{}
	s.path = path
	s.path.Kind = naming.KindNetwork
	err := s.init(s, path, opts...)
	return s, err
}

func (t *network) KeywordLookup(k key.T, sectionType string) *keywords.Keyword {
	if k.Section == "DEFAULT" {
		if kw := networkKeywords().Lookup(k, naming.KindNetwork, sectionType); kw != nil {
			return kw
		}
	}
	return keywordLookup(keywordStore, k, t.path.Kind, sectionType)
}
