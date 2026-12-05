package naming

import (
	"slices"
	"sort"
	"strings"
)

type (
	// Kind is opensvc object kind.
	Kind string

	// Kinds is the result of a binary Or on Kind values
	Kinds map[Kind]any
)

const (
	KindInvalid Kind = ""

	// KindSvc is the kind of objects containing app, containers, or volumes resources.
	KindSvc Kind = "svc"

	// KindVol is the kind of objects containing fs, disk resources. Allocated from Pools.
	KindVol Kind = "vol"

	// KindCfg is the kind of objects containing unencrypted key/val pairs used to abstract Svc configurations
	KindCfg Kind = "cfg"

	// KindSec is the kind of objects containing encrypted key/val pairs used to abstract Svc configurations
	KindSec Kind = "sec"

	// KindUsr is the kind of objects containing a API user grants and credentials
	KindUsr Kind = "usr"

	// KindCcfg is the kind of objects containing the cluster configuration
	KindCcfg Kind = "ccfg"

	// KindNscfg is the kind of objects containing a namespace configuration
	KindNscfg Kind = "nscfg"

	// KindRegistry is the kind of objects describing an image registry,
	// its server and the credentials the pulls of the containers naming
	// it log in with, encrypted as the keys of a sec
	KindRegistry Kind = "registry"

	// KindStore is the kind of objects describing a backup store, the
	// one the sync.store resources of the objects naming it write their
	// runs into, its keys encrypted as the ones of a sec
	KindStore Kind = "store"

	// KindNetwork is the kind of objects describing a network the cluster
	// offers, the keywords of a network#<name> section of the cluster
	// configuration in its DEFAULT section, and the namespaces its share
	// lets name it. It holds no key.
	KindNetwork Kind = "network"

	// KindArray is the kind of objects describing a storage array the
	// cluster offers, the keywords of an array#<name> section of the
	// cluster configuration in its DEFAULT section, the keys reaching it
	// encrypted as the ones of a sec.
	KindArray Kind = "array"

	// KindPool is the kind of objects describing a storage pool the
	// cluster offers, the keywords of a pool#<name> section of the cluster
	// configuration in its DEFAULT section. It holds no key.
	KindPool Kind = "pool"

	// KindSwitch is the kind of objects describing a SAN switch the nodes
	// inventory for the collector, the keywords of a switch#<name> section
	// of the node or cluster configuration in its DEFAULT section, the keys
	// logging in it encrypted as the ones of a sec.
	KindSwitch Kind = "switch"
)

var (
	kindMap = map[string]any{
		string(KindSvc):      nil,
		string(KindVol):      nil,
		string(KindCfg):      nil,
		string(KindSec):      nil,
		string(KindUsr):      nil,
		string(KindCcfg):     nil,
		string(KindNscfg):    nil,
		string(KindRegistry): nil,
		string(KindStore):    nil,
		string(KindNetwork):  nil,
		string(KindArray):    nil,
		string(KindPool):     nil,
		string(KindSwitch):   nil,
	}

	KindDataStore = []Kind{
		KindCfg,
		KindSec,
		KindUsr,
	}

	// KindKeyStore are the kinds of the objects holding keys encrypted
	// as the ones of a sec.
	KindKeyStore = []Kind{
		KindSec,
		KindUsr,
		KindRegistry,
		KindStore,
		KindArray,
		KindSwitch,
	}

	KindAll = []Kind{
		KindSvc,
		KindVol,
		KindCfg,
		KindSec,
		KindUsr,
		KindCcfg,
		KindNscfg,
		KindRegistry,
		KindStore,
		KindNetwork,
		KindArray,
		KindPool,
		KindSwitch,
	}

	KindStrings = []string{
		string(KindSvc),
		string(KindVol),
		string(KindCfg),
		string(KindSec),
		string(KindUsr),
		string(KindCcfg),
		string(KindNscfg),
		string(KindRegistry),
		string(KindStore),
		string(KindNetwork),
		string(KindArray),
		string(KindPool),
		string(KindSwitch),
	}
)

func (t Kind) String() string {
	return string(t)
}

// ParseKind returns a Kind from its string representation.
func ParseKind(s string) Kind {
	if _, ok := kindMap[s]; ok {
		return Kind(s)
	} else {
		return KindInvalid
	}
}

func ParseKinds(kinds ...string) Kinds {
	m := make(Kinds)
	for _, kind := range kinds {
		if k := ParseKind(kind); k == KindInvalid {
			continue
		} else {
			m[k] = nil
		}
	}
	return m
}

func NewKinds(kinds ...Kind) Kinds {
	m := make(Kinds)
	for _, kind := range kinds {
		if kind == KindInvalid {
			continue
		}
		m[kind] = nil
	}
	return m
}

func (t Kinds) Clone() Kinds {
	if t == nil {
		return nil
	}
	clone := make(Kinds, len(t))
	for k, v := range t {
		clone[k] = v
	}
	return clone
}
func (t Kinds) Has(kind Kind) bool {
	if kind == KindInvalid {
		return true
	}
	if len(t) == 0 {
		return true
	}
	_, ok := t[kind]
	return ok
}

func (t Kind) Or(kinds ...Kind) Kinds {
	m := NewKinds(kinds...)
	if t == KindInvalid {
		return m
	}
	m[t] = nil
	return m
}

func (t Kinds) Or(kinds ...Kind) Kinds {
	for _, kind := range kinds {
		if kind == KindInvalid {
			continue
		}
		t[kind] = nil
	}
	return t
}

// String renders the set, in a stable order. A set has no order of its own,
// and this is read by a human and compared from one release to the next.
func (t Kinds) String() string {
	l := make([]string, len(t))
	i := 0
	for key := range t {
		l[i] = key.String()
		i++
	}
	sort.Strings(l)
	return strings.Join(l, "|")
}

// HoldsKeys says the objects of the kind hold keys, which the key commands
// manage: a datastore, or a registry, a store or an array, whose keys are
// encrypted as the ones of a sec.
func (t Kind) HoldsKeys() bool {
	return slices.Contains(KindDataStore, t) || slices.Contains(KindKeyStore, t)
}
