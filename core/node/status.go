package node

import (
	"time"

	"github.com/opensvc/om3/v3/core/freeze"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/status"
)

// Compat is the compatibility level of the agent, which the nodes publish
// in their status: a cluster whose nodes say different ones runs agents
// that do not read the same configurations. om cluster config migrate waits
// for every node to say the level of a kind before it writes objects of it.
const Compat uint64 = CompatSwitchKind

const (
	// CompatStoreKind is the level of the agent knowing the registry and
	// the store object kinds.
	CompatStoreKind uint64 = 1

	// CompatNetworkKind is the level of the agent knowing the network
	// object kind.
	CompatNetworkKind uint64 = 2

	// CompatArrayKind is the level of the agent knowing the array and
	// the pool object kinds, which came with the network one.
	CompatArrayKind uint64 = 2

	// CompatSwitchKind is the level of the agent knowing the switch
	// object kind.
	CompatSwitchKind uint64 = 3
)

// DataCompat is the level of the format of the data the nodes exchange in
// their hb messages, which every message says in its header. It goes up
// when a key of that data is renamed, removed, or changes type or meaning,
// never for a key added: the agents of different levels do not read each
// other's data. A message saying none is of level 1, the first one, from an
// agent before the level.
//
// Level 2 names the maps in the singular, see CONTRIBUTING.md.
const DataCompat uint64 = 2

type (
	Status struct {
		Agent        string                      `json:"agent"`
		APIVersion   string                      `json:"api_version"`
		Arbitrators  map[string]ArbitratorStatus `json:"arbitrator"`
		Compat       uint64                      `json:"compat"`
		FrozenAt     time.Time                   `json:"frozen_at"`
		Gen          Gen                         `json:"gen"`
		IsLeader     bool                        `json:"is_leader"`
		IsOverloaded bool                        `json:"is_overloaded"`
		BootedAt     time.Time                   `json:"booted_at"`

		// LeftAt is the last time the nmon advanced the last_shutdown file,
		// i.e. the last time it proved it was alive and rejoined.
		LeftAt time.Time `json:"left_at"`

		// RejoinedAt is the time nmon state transitioned from rejoin to idle.
		// This happens either when the rejoin_grace_period expires or when
		// we received data from all peers.
		RejoinedAt time.Time `json:"rejoined_at"`

		// FrozenScope is "cluster" when the node was frozen by a freeze
		// of the cluster, "node" when it was frozen alone, and empty when
		// it is not frozen.
		FrozenScope freeze.Scope `json:"frozen_scope,omitempty"`
	}

	// Instances groups instances configuration digest and status
	Instances struct {
		Config  map[string]instance.Config  `json:"config"`
		Status  map[string]instance.Status  `json:"status"`
		Monitor map[string]instance.Monitor `json:"monitor"`
	}

	// ArbitratorStatus describes the internet name of an arbitrator and
	// if it is join-able.
	ArbitratorStatus struct {
		URL    string   `json:"url"`
		Status status.T `json:"status"`
		Weight int      `json:"weight"`
	}
)

func (t Status) IsFrozen() bool {
	return !t.FrozenAt.IsZero()
}

func (t Status) IsUnfrozen() bool {
	return t.FrozenAt.IsZero()
}

func (t *Status) DeepCopy() *Status {
	result := *t
	newArbitrator := make(map[string]ArbitratorStatus)
	for n, v := range t.Arbitrators {
		newArbitrator[n] = v
	}
	result.Arbitrators = newArbitrator

	newGen := make(Gen)
	for n, v := range t.Gen {
		newGen[n] = v
	}
	result.Gen = newGen

	return &result
}
