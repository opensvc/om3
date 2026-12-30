// Package agentinfo says what the agent running on a node is: its version,
// the version of the api it serves, and the levels of the configurations it
// reads and of the data it exchanges with its peers, which the nodes publish
// so that a peer, a client or the collector tell what each node runs.
package agentinfo

import (
	"github.com/opensvc/om3/v3/util/version"
)

type (
	// T is what the agent of a node is. The hb messages carry it in their
	// header, which a node reads before it decides to apply their data:
	// its fields are never renamed nor change type, a new one is added.
	T struct {
		// Version is the version of the agent.
		Version string `json:"version"`

		// API is the version of the api the agent serves, the info.version
		// of its spec.
		API string `json:"api"`

		// ConfigCompat is the level of the configurations the agent reads,
		// see ConfigCompat.
		ConfigCompat uint64 `json:"config_compat"`

		// DataCompat is the level of the format of the data the agent
		// exchanges with its peers, see DataCompat.
		DataCompat uint64 `json:"data_compat"`
	}
)

// ConfigCompat is the level of the configurations the agent reads: a
// cluster whose nodes say different ones runs agents that do not read the
// same configurations. om cluster config migrate waits for every node to
// say the level of a kind before it writes objects of it.
const ConfigCompat uint64 = ConfigCompatDiskSymsrdfs

const (
	// ConfigCompatStoreKind is the level of the agent knowing the registry
	// and the store object kinds.
	ConfigCompatStoreKind uint64 = 1

	// ConfigCompatNetworkKind is the level of the agent knowing the network
	// object kind.
	ConfigCompatNetworkKind uint64 = 2

	// ConfigCompatArrayKind is the level of the agent knowing the array and
	// the pool object kinds, which came with the network one.
	ConfigCompatArrayKind uint64 = 2

	// ConfigCompatSwitchKind is the level of the agent knowing the switch
	// object kind.
	ConfigCompatSwitchKind uint64 = 3

	// ConfigCompatDiskSymsrdfs is the level of the agent knowing the
	// disk.symsrdfs driver, sync.symsrdfs before.
	ConfigCompatDiskSymsrdfs uint64 = 4
)

// DataCompat is the level of the format of the data the nodes exchange in
// their hb messages, which every message says in its header. It goes up
// when a key of that data is renamed, removed, or changes type or meaning,
// never for a key added: the agents of different levels do not read each
// other's data. A message saying none is of level 1, the first one, from an
// agent before the level.
//
// Level 2 names the maps in the singular, see CONTRIBUTING.md. Level 3 says up
// or down of a standby resource, as of the others, and standby of an instance
// with only its standby resources up: "stdby up" and "stdby down" before.
const DataCompat uint64 = 3

// DeepCopy returns a copy of t, which holds no reference.
func (t *T) DeepCopy() *T {
	v := *t
	return &v
}

// Version returns the version of the agent.
func Version() string {
	return version.Version()
}

// Local returns what the agent running here is.
func Local() T {
	return T{
		Version:      Version(),
		API:          API,
		ConfigCompat: ConfigCompat,
		DataCompat:   DataCompat,
	}
}
