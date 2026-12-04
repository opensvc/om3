package object

import (
	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/util/funcopt"
	"github.com/opensvc/om3/v3/util/key"
)

type (
	poolObject struct {
		core
	}

	// Pool is the pool-kind object.
	//
	// It describes a storage pool the cluster offers, the keywords of a
	// pool#<name> section of the cluster configuration in its DEFAULT
	// section, an array it rests on named by its array keyword. The pools
	// set up the disks of the volumes as root on every node, so the pools
	// are root's, in the system namespace, and hold no key.
	Pool interface {
		Core
	}
)

// NewPool allocates a pool kind object.
func NewPool(path naming.Path, opts ...funcopt.O) (*poolObject, error) {
	s := &poolObject{}
	s.path = path
	s.path.Kind = naming.KindPool
	err := s.init(s, path, opts...)
	return s, err
}

func (t *poolObject) KeywordLookup(k key.T, sectionType string) *keywords.Keyword {
	return sectionKindKeywordLookup(k, naming.KindPool, sectionType)
}
