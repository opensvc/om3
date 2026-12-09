package hbtype

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/opensvc/om3/v3/core/agentinfo"
	"github.com/opensvc/om3/v3/core/event"
	"github.com/opensvc/om3/v3/core/node"
)

// header is a message as read before its body: the fields every version of
// the agent reads, whatever the level of the format of its data. The body,
// the events and the node data, is kept to decode next.
type header struct {
	Kind       string       `json:"kind"`
	DataCompat uint64       `json:"data_compat"`
	Agent      *agentinfo.T `json:"agent"`
	Gen        node.Gen     `json:"gen"`
	UpdatedAt  time.Time    `json:"updated_at"`
	Nodename   string       `json:"nodename"`
	RunID      string       `json:"run_id,omitempty"`
	Trust      *node.Trust  `json:"trust,omitempty"`

	Events   json.RawMessage `json:"event,omitempty"`
	NodeData json.RawMessage `json:"node_data,omitempty"`
}

// Decode returns the message b holds: its header first, then its body. A
// message saying no data format level, from an agent before it, is of
// level 1.
//
// The body of a message of another data format level than this agent's is
// not decoded: this agent can not read it, and decoding it would apply to
// the data what it means another way, or fail. The message comes out with
// its header only, its body said ignored.
func Decode(b []byte) (Msg, error) {
	return decode(b, agentinfo.DataCompat)
}

func decode(b []byte, local uint64) (Msg, error) {
	var h header
	if err := json.Unmarshal(b, &h); err != nil {
		return Msg{}, fmt.Errorf("decode the message header: %w", err)
	}
	msg := Msg{
		Kind:       h.Kind,
		DataCompat: h.DataCompat,
		Gen:        h.Gen,
		UpdatedAt:  h.UpdatedAt,
		Nodename:   h.Nodename,
		RunID:      h.RunID,
		Trust:      h.Trust,
	}
	if msg.DataCompat == 0 {
		msg.DataCompat = 1
	}
	if h.Agent != nil {
		msg.Agent = *h.Agent
	}
	msg.Agent.DataCompat = msg.DataCompat
	if msg.DataCompat != local {
		msg.BodyIgnored = true
		return msg, nil
	}
	if len(h.Events) > 0 {
		var events map[string][]event.Event
		if err := json.Unmarshal(h.Events, &events); err != nil {
			return msg, fmt.Errorf("decode the message events: %w", err)
		}
		msg.Events = events
	}
	if len(h.NodeData) > 0 {
		if err := json.Unmarshal(h.NodeData, &msg.NodeData); err != nil {
			return msg, fmt.Errorf("decode the message node data: %w", err)
		}
	}
	return msg, nil
}
