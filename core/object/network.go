package object

import (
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

// NewNetwork allocates a network kind object.
func NewNetwork(path naming.Path, opts ...funcopt.O) (*network, error) {
	s := &network{}
	s.path = path
	s.path.Kind = naming.KindNetwork
	err := s.init(s, path, opts...)
	return s, err
}

func (t *network) KeywordLookup(k key.T, sectionType string) *keywords.Keyword {
	return sectionKindKeywordLookup(k, naming.KindNetwork, sectionType)
}
