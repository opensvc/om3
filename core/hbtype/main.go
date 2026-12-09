// Package hbtype provides types for hb drivers
package hbtype

import (
	"context"
	"time"

	"github.com/opensvc/om3/v3/core/agentinfo"
	"github.com/opensvc/om3/v3/core/event"
	"github.com/opensvc/om3/v3/core/node"
)

type (
	// Msg struct holds all kinds of hb message
	Msg struct {
		Kind string `json:"kind"`

		// DataCompat is the agentinfo.DataCompat of the sender, the level of the
		// format of its data. Decode reads a message saying none as of
		// level 1. Every agent reads it to decide whether it applies the
		// body of the message: it never moves nor changes type.
		DataCompat uint64 `json:"data_compat"`

		// Agent is what the agent of the sender is, read before the body
		// whatever the level, so that a node knows what its peers run, the
		// ones whose data it ignores included. Decode makes it of the
		// DataCompat of the message alone for a sender saying none.
		Agent agentinfo.T `json:"agent"`

		Gen       node.Gen                 `json:"gen"`
		UpdatedAt time.Time                `json:"updated_at"`
		Events    map[string][]event.Event `json:"event,omitempty"`
		NodeData  node.Node                `json:"node_data,omitempty"`
		Nodename  string                   `json:"nodename"`

		// RunID identifies the daemon run of the sender, new at each daemon
		// start. A peer seeing it change knows the sender restarted, and
		// asks it a full message, whatever the gens: a restart is otherwise
		// told only by a gen going back below the one applied, which a peer
		// missing the first messages of the new run does not see. Empty
		// from a sender not setting it.
		RunID string `json:"run_id,omitempty"`

		// Trust is what the sender says of its cluster ca, read before the
		// body whatever the level, as the agent: the nodes of a cluster
		// whose data levels differ still agree on one ca. Nil from a
		// sender not saying it.
		Trust *node.Trust `json:"trust,omitempty"`

		// BodyIgnored tells a message of a peer of another data format
		// level than this node's, whose body, the events and the node
		// data, was not decoded: only its header is read.
		BodyIgnored bool `json:"-"`
	}

	// IDStopper is the interface to stop a hb driver
	IDStopper interface {
		ID() string
		Stop() error
	}

	// Transmitter is the interface that wraps the basic methods for hb driver to send hb messages
	Transmitter interface {
		IDStopper
		Start(cmdC chan<- interface{}, dataC <-chan []byte) error

		// Ctx returns the context of the running hb driver
		Ctx() context.Context
	}

	// Receiver is the interface that wraps the basic methods for hb driver to receive hb messages
	Receiver interface {
		IDStopper
		Start(cmdC chan<- interface{}, msgC chan<- *Msg) error
	}
)
