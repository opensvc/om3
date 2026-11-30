package object

import (
	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/util/funcopt"
	"github.com/opensvc/om3/v3/util/key"
)

type (
	store struct {
		sec
	}

	// Store is the store-kind object.
	//
	// It describes a backup store, the one the sync.store resources of the
	// objects naming it write their runs into: its type, its url, how long
	// the runs are kept, and the keys reaching it, encrypted as the keys of
	// a sec. A namespace administrator declares the stores of the
	// namespace, reached over the network, and the cluster administrator
	// the ones of the system namespace, which their share offers to the
	// namespaces it names.
	Store interface {
		Sec
	}
)

// NewStore allocates a store kind object.
func NewStore(path naming.Path, opts ...funcopt.O) (*store, error) {
	s := &store{}
	s.path = path
	s.path.Kind = naming.KindStore
	if err := s.init(s, path, opts...); err != nil {
		return s, err
	}
	ed, err := GetSecEncryptDecrypter()
	if err != nil {
		return s, err
	}
	s.encodeDecoder = &secEncodeDecode{
		encryptDecrypter: ed,
	}
	s.Config().RegisterPostCommit(s.postCommit)
	return s, nil
}

func (t *store) KeywordLookup(k key.T, sectionType string) *keywords.Keyword {
	return keywordLookup(keywordStore, k, t.path.Kind, sectionType)
}
