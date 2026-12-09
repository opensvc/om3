// Package msgbus defines the Opensvc messages
//
// HOWTO Add a new msgX:
//
// - [daemon/msgbus/messages.go] Add the msgX type
// - [daemon/msgbus/messages.go] Add the kindToT["msgX"] mapping
// - [daemon/msgbus/messages.go] Add the `Kind() string` implementation
// - [daemon/msgbus/messages.go] Add the `Key() string` implementation to activate the diff event renderer
// - [core/commoncmd/text/node-events/flag/filter] Document msgX
//
// msgX is waitable (om node events --filter msgX --wait)
//
// - [daemon/msgbus/event_cache.go] add a event cache feeder
//
// msgX is exposed in the daemon data:
//
// - [daemon/msgbus/xxx.go] create the ClusterData.onMsgX function
// - [daemon/msgbus/main.go] update the ClusterData.ApplyMessage function
//
// msgX must be sent to peers (to patch):
//
// - [daemon/daemondata/data.go] update the startSubscriptions function
// - [daemon/daemondata/data.go] update the localEventMustBeForwarded function
//
// msgX is received from peer (from patch):
//
// - [daemon/daemondata/apply_patch.go] update the setCacheAndPublish function:
//
// "full" is received from peer, which contains a msgX data
//
// - [daemon/daemondata/apply_full.go] update the applyNodeData function
//
// on peer node delete, we may need to publish msgX delete events
//
// - [daemon/daemondata/node_data.go] update data.dropPeer function
//
// Note:
//
//   - drop peer node must also publish InstanceConfigDeleted, ...
//     => InstanceConfigUpdated needs publish InstanceConfigDeleted
//   - drop peer node may publish empty DaemonXXXUpdated to reset daemon subsystem state
package msgbus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/xsession"

	"github.com/opensvc/om3/v3/core/agentinfo"
	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/clusterdump"
	"github.com/opensvc/om3/v3/core/collector"
	"github.com/opensvc/om3/v3/core/event"
	"github.com/opensvc/om3/v3/core/freeze"
	"github.com/opensvc/om3/v3/core/hbsecret"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/netstatus"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/pool"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/tombstone"
	"github.com/opensvc/om3/v3/daemon/daemonsubsystem"
	"github.com/opensvc/om3/v3/util/errcontext"
	"github.com/opensvc/om3/v3/util/label"
	"github.com/opensvc/om3/v3/util/pubsub"
	"github.com/opensvc/om3/v3/util/san"
)

type (
	Keyer interface {
		Key() string
	}
)

var (
	kindToT = map[string]func() any{
		"ArbitratorError": func() any { return &ArbitratorError{} },

		"AuditStart": func() any {
			return &AuditStart{}
		},

		"AuditStop": func() any {
			return &AuditStop{}
		},

		"ClusterConfigUpdated": func() any { return &ClusterConfigUpdated{} },

		"ClusterStatusUpdated": func() any { return &ClusterStatusUpdated{} },

		"ConfigFileRemoved": func() any { return &ConfigFileRemoved{} },

		"ConfigFileUpdated": func() any { return &ConfigFileUpdated{} },

		"ClientSubscribed": func() any { return &ClientSubscribed{} },

		"ClientUnsubscribed": func() any { return &ClientUnsubscribed{} },

		"DaemonCollectorUpdated": func() any { return &DaemonCollectorUpdated{} },

		"DaemonCtl": func() any { return &DaemonCtl{} },

		"DaemonDataUpdated": func() any { return &DaemonDataUpdated{} },

		"DaemonDnsUpdated": func() any { return &DaemonDnsUpdated{} },

		"DaemonHeartbeatUpdated": func() any { return &DaemonHeartbeatUpdated{} },

		"DaemonListenerCertificateUpdated": func() any { return &DaemonListenerCertificateUpdated{} },
		"DaemonListenerUpdated":            func() any { return &DaemonListenerUpdated{} },

		"DaemonRunnerImonUpdated": func() any { return &DaemonRunnerImonUpdated{} },

		"DaemonSchedulerUpdated": func() any { return &DaemonSchedulerUpdated{} },

		"DaemonStatusUpdated": func() any { return &DaemonStatusUpdated{} },

		"EnterOverloadPeriod": func() any { return &EnterOverloadPeriod{} },

		"LeaveOverloadPeriod": func() any { return &LeaveOverloadPeriod{} },

		"Exec": func() any { return &Exec{} },

		"ExecFailed": func() any { return &ExecFailed{} },

		"ExecSuccess": func() any { return &ExecSuccess{} },

		"Exit": func() any { return &Exit{} },

		"ForgetPeer": func() any { return &ForgetPeer{} },

		"HeartbeatMessageTypeUpdated": func() any { return &HeartbeatMessageTypeUpdated{} },

		"HeartbeatPeerCompatUpdated": func() any { return &HeartbeatPeerCompatUpdated{} },

		"HeartbeatAlive": func() any { return &HeartbeatAlive{} },

		"HeartbeatRotateError": func() any { return &HeartbeatRotateError{} },

		"HeartbeatRotateRequest": func() any { return &HeartbeatRotateRequest{} },

		"HeartbeatRotateSuccess": func() any { return &HeartbeatRotateSuccess{} },

		"HeartbeatSecretUpdated": func() any { return &HeartbeatSecretUpdated{} },

		"HeartbeatStale": func() any { return &HeartbeatStale{} },

		"InstanceActionPending": func() any { return &InstanceActionPending{} },

		"InstanceActionSent": func() any { return &InstanceActionSent{} },

		"InstanceConfigDeleted": func() any { return &InstanceConfigDeleted{} },

		"InstanceConfigDeleting": func() any { return &InstanceConfigDeleting{} },

		"InstanceConfigFor": func() any { return &InstanceConfigFor{} },

		"InstanceConfigServed": func() any { return &InstanceConfigServed{} },

		"InstanceConfigUpdated": func() any { return &InstanceConfigUpdated{} },

		"InstanceFrozenFileRemoved": func() any { return &InstanceFrozenFileRemoved{} },

		"InstanceFrozenFileUpdated": func() any { return &InstanceFrozenFileUpdated{} },

		"InstanceMonitorAction": func() any { return &InstanceMonitorAction{} },

		"InstanceStoppedFileRemoved": func() any { return &InstanceStoppedFileRemoved{} },

		"InstanceStoppedFileUpdated": func() any { return &InstanceStoppedFileUpdated{} },

		"InstanceMonitorDeleted": func() any { return &InstanceMonitorDeleted{} },

		"InstanceMonitorUpdated": func() any { return &InstanceMonitorUpdated{} },

		"InstanceResourceInfoUpdated": func() any { return &InstanceResourceInfoUpdated{} },

		"InstanceStatusDeleted": func() any { return &InstanceStatusDeleted{} },

		"InstanceStatusPost": func() any { return &InstanceStatusPost{} },

		"InstanceStatusUpdated": func() any { return &InstanceStatusUpdated{} },

		"InstanceConfigManagerDone": func() any { return &InstanceConfigManagerDone{} },

		"JoinError": func() any { return &JoinError{} },

		"JoinIgnored": func() any { return &JoinIgnored{} },

		"JoinRequest": func() any { return &JoinRequest{} },

		"JoinSuccess": func() any { return &JoinSuccess{} },

		"LeaveError": func() any { return &LeaveError{} },

		"LeaveIgnored": func() any { return &LeaveIgnored{} },

		"LeaveRequest": func() any { return &LeaveRequest{} },

		"LeaveSuccess": func() any { return &LeaveSuccess{} },

		"Log": func() any { return &Log{} },

		"NodeAlive": func() any { return &NodeAlive{} },

		"NodeConfigUpdated": func() any { return &NodeConfigUpdated{} },

		"NodeDataUpdated": func() any { return &NodeDataUpdated{} },

		"NodeFrozen": func() any { return &NodeFrozen{} },

		"NodeFrozenFileRemoved": func() any { return &NodeFrozenFileRemoved{} },

		"NodeFrozenFileUpdated": func() any { return &NodeFrozenFileUpdated{} },

		"NodeMonitorDeleted": func() any { return &NodeMonitorDeleted{} },

		"NodeMonitorUpdated": func() any { return &NodeMonitorUpdated{} },

		"NodeOsPathsUpdated": func() any { return &NodeOsPathsUpdated{} },

		"NodeNetworkStatusDeleted": func() any { return &NodeNetworkStatusDeleted{} },

		"NodeNetworkStatusUpdated": func() any { return &NodeNetworkStatusUpdated{} },

		"NodePoolStatusDeleted": func() any { return &NodePoolStatusDeleted{} },

		"NodePoolStatusUpdated": func() any { return &NodePoolStatusUpdated{} },

		"NodeTombstoneDeleted": func() any { return &NodeTombstoneDeleted{} },

		"NodeTombstoneUpdated": func() any { return &NodeTombstoneUpdated{} },

		"NodeStale": func() any { return &NodeStale{} },

		"NodeAgentUpdated": func() any { return &NodeAgentUpdated{} },

		"NodeTrustUpdated": func() any { return &NodeTrustUpdated{} },

		"NodeStatsUpdated": func() any { return &NodeStatsUpdated{} },

		"NodeStatusArbitratorsUpdated": func() any { return &NodeStatusArbitratorsUpdated{} },

		"NodeStatusGenUpdates": func() any { return &NodeStatusGenUpdates{} },

		"NodeLabelsCommited": func() any { return &NodeLabelsCommited{} },

		"NodeLabelsUpdated": func() any { return &NodeLabelsUpdated{} },

		"NodeSplitAction": func() any { return &NodeSplitAction{} },

		"NodeStatusUpdated": func() any { return &NodeStatusUpdated{} },

		"ObjectCreated": func() any { return &ObjectCreated{} },

		"ObjectDeleted": func() any { return &ObjectDeleted{} },

		"NodeOrchestrationAccepted":   func() any { return &NodeOrchestrationAccepted{} },
		"NodeOrchestrationEnd":        func() any { return &NodeOrchestrationEnd{} },
		"NodeOrchestrationRefused":    func() any { return &NodeOrchestrationRefused{} },
		"ObjectOrchestrationAccepted": func() any { return &ObjectOrchestrationAccepted{} },

		"ObjectOrchestrationEnd": func() any { return &ObjectOrchestrationEnd{} },

		"ObjectOrchestrationRefused": func() any { return &ObjectOrchestrationRefused{} },

		"ObjectStatusDeleted": func() any { return &ObjectStatusDeleted{} },

		"ObjectStatusDone": func() any { return &ObjectStatusDone{} },

		"ObjectStatusUpdated": func() any { return &ObjectStatusUpdated{} },

		"ProgressInstanceMonitor": func() any { return &ProgressInstanceMonitor{} },

		"NodeRejoin": func() any { return &NodeRejoin{} },

		"RemoteFileConfig": func() any { return &RemoteFileConfig{} },

		"RunFileRemoved": func() any { return &RunFileRemoved{} },

		"RunFileUpdated": func() any { return &RunFileUpdated{} },

		"FileInstalled": func() any { return &FileInstalled{} },

		"InstanceStateFileUpdated": func() any { return &InstanceStateFileUpdated{} },

		"SetInstanceMonitor": func() any { return &SetInstanceMonitor{} },

		"SetInstanceMonitorRefused": func() any { return &SetInstanceMonitorRefused{} },

		"SetNodeMonitor": func() any { return &SetNodeMonitor{} },

		"SubscriptionError": func() any { return &pubsub.SubscriptionError{} },

		"SubscriptionQueueThreshold": func() any { return &pubsub.SubscriptionQueueThreshold{} },

		"WatchDog": func() any { return &WatchDog{} },

		"ZoneRecordDeleted": func() any { return &ZoneRecordDeleted{} },

		"ZoneRecordUpdated": func() any { return &ZoneRecordUpdated{} },

		"NetLinkDown":         func() any { return &NetLinkDown{} },
		"NetLinkUp":           func() any { return &NetLinkUp{} },
		"NetworkSetupRequest": func() any { return &NetworkSetupRequest{} },
		"NetworkPeersUpdated": func() any { return &NetworkPeersUpdated{} },
		"NetIPAddrAdded":      func() any { return &NetIPAddrAdded{} },
		"NetIPAddrDeleted":    func() any { return &NetIPAddrDeleted{} },

		"FSMounted":   func() any { return &FSMounted{} },
		"FSUmounted":  func() any { return &FSUmounted{} },
		"FSRemounted": func() any { return &FSRemounted{} },

		"DrbdResourceUpdated": func() any { return &DrbdResourceUpdated{} },

		"VirtDomainUpdated": func() any { return &VirtDomainUpdated{} },

		"ContainerUpdated": func() any { return &ContainerUpdated{} },

		"ContainerImageRemoved": func() any { return &ContainerImageRemoved{} },

		"ImagePrefetchUpdated": func() any { return &ImagePrefetchUpdated{} },

		"MdArrayUpdated": func() any { return &MdArrayUpdated{} },
	}
)

// Kinds returns the names of the event kinds, sorted.
func Kinds() []string {
	l := make([]string, 0, len(kindToT))
	for k := range kindToT {
		l = append(l, k)
	}
	slices.Sort(l)
	return l
}

func KindToT(kind string) (any, error) {
	if f, ok := kindToT[kind]; ok {
		return f(), nil
	}
	return nil, fmt.Errorf("can't find type for kind: %s", kind)
}

// EventToMessage converts event.Event message as pubsub.Messager
func EventToMessage(ev event.Event) (pubsub.Messager, error) {
	var c pubsub.Messager
	i, err := KindToT(ev.Kind)
	if err != nil {
		return c, errors.New("can't decode " + ev.Kind)
	}
	c = i.(pubsub.Messager)
	err = json.Unmarshal(ev.Data, c)

	return c, err
}

type (
	// ArbitratorError message is published when an arbitrator error is detected
	ArbitratorError struct {
		pubsub.Msg `yaml:",inline"`
		Node       string `json:"node" yaml:"node"`
		Name       string `json:"name" yaml:"name"`
		ErrS       string `json:"error" yaml:"error"`
	}

	// AuditStart is published by the api when a client starts an audit of
	// the daemon: the subsystems named send their log messages to Q, for
	// the client to read them, until AuditStop.
	AuditStart struct {
		pubsub.Msg `yaml:",inline"`
		Q          chan plog.LogMessage `json:"-" yaml:"-"`
		Subsystems []string             `json:"subsystems" yaml:"subsystems"`
	}

	// AuditStop is published by the api when the client of an audit is
	// gone or done: the subsystems named stop sending their log messages
	// to Q.
	AuditStop struct {
		pubsub.Msg `yaml:",inline"`
		Q          chan plog.LogMessage `json:"-" yaml:"-"`
		Subsystems []string             `json:"subsystems" yaml:"subsystems"`
	}

	// ConfigFileRemoved is emitted by a fs watcher when a .conf file is removed in etc.
	// The imon goroutine listens to this event and updates the daemondata, which in turns emits a InstanceConfigDeleted{} event.
	ConfigFileRemoved struct {
		pubsub.Msg `yaml:",inline"`
		Path       naming.Path `json:"path" yaml:"path"`
		File       string      `json:"file" yaml:"file"`
	}

	// ConfigFileUpdated is emitted by a fs watcher when a .conf file is updated or created in etc.
	// The imon goroutine listens to this event and updates the daemondata, which in turns emits a InstanceConfigUpdated{} event.
	ConfigFileUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Path       naming.Path `json:"path" yaml:"path"`
		File       string      `json:"file" yaml:"file"`
	}

	ClientSubscribed struct {
		pubsub.Msg `yaml:",inline"`
		Time       time.Time `json:"at" yaml:"at"`
		Name       string    `json:"name" yaml:"name"`
	}

	ClientUnsubscribed struct {
		pubsub.Msg `yaml:",inline"`
		Time       time.Time `json:"at" yaml:"at"`
		Name       string    `json:"name" yaml:"name"`
	}

	ClusterConfigUpdated struct {
		pubsub.Msg     `yaml:",inline"`
		Node           string         `json:"node"`
		Value          cluster.Config `json:"cluster_config"`
		NodesAdded     []string       `json:"nodes_added"`
		NodesRemoved   []string       `json:"nodes_removed"`
		NetworkChanged []string       `json:"network_changed"`
	}

	ClusterStatusUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Node       string             `json:"node" yaml:"node"`
		Value      clusterdump.Status `json:"cluster_status" yaml:"cluster_status"`
	}

	DaemonCollectorUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Node       string `json:"node" yaml:"node"`

		Value daemonsubsystem.Collector `json:"collector" yaml:"collector"`
	}

	DaemonCtl struct {
		pubsub.Msg `yaml:",inline"`
		Component  string `json:"component" yaml:"component"`
		Action     string `json:"action" yaml:"action"`
	}

	DaemonDataUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Node       string `json:"node" yaml:"node"`

		Value daemonsubsystem.Daemondata `json:"daemondata" yaml:"daemondata"`
	}

	DaemonDnsUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Node       string `json:"node" yaml:"node"`

		Value daemonsubsystem.Dns `json:"dns" yaml:"dns"`
	}

	DaemonHeartbeatUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Node       string `json:"node" yaml:"node"`

		Value daemonsubsystem.Heartbeat `json:"heartbeat" yaml:"heartbeat"`
	}

	DaemonListenerUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Node       string                   `json:"node" yaml:"node"`
		Value      daemonsubsystem.Listener `json:"listener" yaml:"listener"`
	}

	// DaemonListenerCertificateUpdated is published by the listener of a
	// node when it installs the certificate of system/sec/cert, renewed
	// or received, which it presents from the next connection, and for a
	// peer by the daemon data when the peer forwards it. The nodes whose
	// fetches from that node failed on its certificate try it again.
	DaemonListenerCertificateUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Node       string `json:"node" yaml:"node"`

		// Names are the names the certificate is issued for.
		Names []string `json:"names" yaml:"names"`

		// InstalledAt is when the listener installed it, by the clock
		// of its node.
		InstalledAt time.Time `json:"installed_at" yaml:"installed_at"`
	}

	DaemonRunnerImonUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Node       string `json:"node" yaml:"node"`

		Value daemonsubsystem.RunnerImon `json:"runner_imon" yaml:"runner_imon"`
	}

	DaemonSchedulerUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Node       string `json:"node" yaml:"node"`

		Value daemonsubsystem.Scheduler `json:"scheduler" yaml:"scheduler"`
	}

	// DaemonStatusUpdated message informs about main daemon status
	DaemonStatusUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Node       string `json:"node" yaml:"node"`
		Version    string `json:"version" yaml:"version"`
		Status     string `json:"status" yaml:"status"`
	}

	// EnterOverloadPeriod is published by the node monitor when the node
	// goes overloaded: its available memory or swap below the minimum the
	// node configuration sets.
	EnterOverloadPeriod struct {
		pubsub.Msg `yaml:",inline"`
	}

	// Exec message describes an exec call
	Exec struct {
		pubsub.Msg `yaml:",inline"`
		Command    string `json:"command" yaml:"command"`
		// Node is the nodename that will call exec
		Node string `json:"node" yaml:"node"`
		// Origin describes the exec caller: example: imon, nmon, scheduler...
		Origin string `json:"origin" yaml:"origin"`
		// RID is the resource the exec is of, when it is of one.
		RID string `json:"rid" yaml:"rid"`
		// StartedAt is when the publisher started the process, measured by
		// the publisher. A subscriber stamping its own arrival time instead
		// would be recording when the bus delivered the news, which is not
		// when the exec began and does not agree with its duration.
		StartedAt time.Time   `json:"started_at" yaml:"started_at"`
		Title     string      `json:"title" yaml:"title"`
		SessionID xsession.ID `json:"session_id" yaml:"session_id"`
		ExecID    xsession.ID `json:"exec_id" yaml:"exec_id"`
		// OrchestrationID is set when the exec is a step of an
		// orchestration, so the execs of one can be found together.
		OrchestrationID xsession.ID `json:"orchestration_id" yaml:"orchestration_id"`
	}

	// ExecFailed message describes failed exec call
	ExecFailed struct {
		pubsub.Msg `yaml:",inline"`
		Command    string        `json:"command" yaml:"command"`
		Duration   time.Duration `json:"duration" yaml:"duration"`
		ErrS       string        `json:"error" yaml:"error"`
		// ExitCode is what the process exited with, 128 + the signal number
		// when a signal ended it, and -1 when it never ran at all.
		ExitCode int `json:"exit_code" yaml:"exit_code"`
		// Node is the nodename that called exec
		Node string `json:"node" yaml:"node"`
		// Origin describes the exec caller: example: imon, nmon, scheduler...
		Origin    string      `json:"origin" yaml:"origin"`
		Title     string      `json:"title" yaml:"title"`
		SessionID xsession.ID `json:"session_id" yaml:"session_id"`
		ExecID    xsession.ID `json:"exec_id" yaml:"exec_id"`
		// OrchestrationID is set when the exec is a step of an
		// orchestration, so the sessions of one can be found together.
		OrchestrationID xsession.ID `json:"orchestration_id" yaml:"orchestration_id"`
	}

	// ExecSuccess message describes successfully exec call
	ExecSuccess struct {
		pubsub.Msg `yaml:",inline"`
		Command    string        `json:"command" yaml:"command"`
		Duration   time.Duration `json:"duration" yaml:"duration"`
		// ExitCode is what the process exited with. Usually zero, but a
		// command given WithIgnoredExitCodes succeeds with others.
		ExitCode int `json:"exit_code" yaml:"exit_code"`
		// Node is the nodename that called exec
		Node string `json:"node" yaml:"node"`
		// Origin describes the exec caller: example: imon, nmon, scheduler...
		Origin    string      `json:"origin" yaml:"origin"`
		Title     string      `json:"title" yaml:"title"`
		SessionID xsession.ID `json:"session_id" yaml:"session_id"`
		ExecID    xsession.ID `json:"exec_id" yaml:"exec_id"`
		// OrchestrationID is set when the exec is a step of an
		// orchestration, so the sessions of one can be found together.
		OrchestrationID xsession.ID `json:"orchestration_id" yaml:"orchestration_id"`
	}

	Exit struct {
		Path naming.Path `json:"path" yaml:"path"`
		File string      `json:"file" yaml:"file"`
	}

	ForgetPeer struct {
		pubsub.Msg `yaml:",inline"`
		Node       string `json:"node" yaml:"node"`
	}

	HeartbeatAlive struct {
		pubsub.Msg `yaml:",inline"`
		Nodename   string    `json:"node" yaml:"node"`
		HbID       string    `json:"hb_id" yaml:"hb_id"`
		Time       time.Time `json:"at" yaml:"at"`
	}

	HeartbeatMessageTypeUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Node       string   `json:"node" yaml:"node"`
		From       string   `json:"old_type" yaml:"old_type"`
		To         string   `json:"new_type" yaml:"new_type"`
		Nodes      []string `json:"nodes" yaml:"nodes"`

		// JoinedNodes are nodes with hb message type patch
		JoinedNodes []string `json:"joined_nodes" yaml:"joined_nodes"`

		// InstalledGens are the current installed node gens
		InstalledGens node.Gen `json:"installed_gen" yaml:"installed_gen"`
	}

	// HeartbeatPeerCompatUpdated is published by the daemon data when the
	// data format level a peer says in its hb messages is first known or
	// changes, or when this node starts or stops ignoring the body of its
	// messages: ignored for another level than this node's, and again
	// applied once its full data of the same level is.
	HeartbeatPeerCompatUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Node       string          `json:"node" yaml:"node"`
		Value      node.PeerCompat `json:"peer_compat" yaml:"peer_compat"`
	}

	HeartbeatRotateError struct {
		pubsub.Msg `yaml:",inline"`
		ID         uuid.UUID `json:"id" yaml:"id"`
		Reason     string    `json:"reason" yaml:"reason"`
	}

	HeartbeatRotateRequest struct {
		pubsub.Msg `yaml:",inline"`
		ID         uuid.UUID `json:"id" yaml:"id"`
	}

	HeartbeatRotateSuccess struct {
		pubsub.Msg `yaml:",inline"`
		ID         uuid.UUID `json:"id" yaml:"id"`
	}

	HeartbeatSecretUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Nodename   string          `json:"nodename" yaml:"nodename"`
		Value      hbsecret.Secret `json:"hb_secret" yaml:"hb_secret"`
	}

	HeartbeatStale struct {
		pubsub.Msg `yaml:",inline"`
		Nodename   string    `json:"node" yaml:"node"`
		HbID       string    `json:"hb_id" yaml:"hb_id"`
		Time       time.Time `json:"at" yaml:"at"`
	}

	// ClusterDataSnapshotRequest asks the daemondata manager for its cluster
	// data, answered on ReplyC once the manager processed the messages
	// published before this request: the bus queues the messages of a
	// subscription in their publication order.
	//
	// A daemon events stream asks for its replay this way, after it
	// subscribed, so a message published before the stream subscribed is in
	// the replay even when the manager had not processed it yet.
	//
	// It is not an event kind: an events stream does not forward it.
	ClusterDataSnapshotRequest struct {
		pubsub.Msg `yaml:",inline"`
		ReplyC     chan *clusterdump.Data `json:"-" yaml:"-"`
	}

	// InstanceActionPending is emitted by the node an instance action ran on,
	// for the begin or the end of the action the collector did not
	// acknowledge yet. The node emits it again until the collector speaker
	// acknowledges it with InstanceActionSent.
	//
	// It carries no log line: the speaker reads them from the journal of
	// Node when it sends the end.
	InstanceActionPending struct {
		pubsub.Msg `yaml:",inline"`
		Path       naming.Path           `json:"path" yaml:"path"`
		Node       string                `json:"node" yaml:"node"`
		Phase      collector.ActionPhase `json:"phase" yaml:"phase"`
		Action     collector.Action      `json:"action" yaml:"action"`

		// UUID is the collector uuid of the begin, when the end is announced
		// after the begin was acknowledged.
		UUID string `json:"uuid,omitempty" yaml:"uuid,omitempty"`
	}

	// InstanceActionSent is emitted by the collector speaker when the
	// collector accepted, or refused for good, the begin or the end of an
	// instance action. Node is the node the action ran on, which drops its
	// pending files of the action.
	InstanceActionSent struct {
		pubsub.Msg `yaml:",inline"`
		Path       naming.Path           `json:"path" yaml:"path"`
		Node       string                `json:"node" yaml:"node"`
		ExecID     uuid.UUID             `json:"exec_id" yaml:"exec_id"`
		Phase      collector.ActionPhase `json:"phase" yaml:"phase"`

		// UUID is the collector uuid of the begin.
		UUID string `json:"uuid,omitempty" yaml:"uuid,omitempty"`
	}

	InstanceConfigDeleted struct {
		pubsub.Msg `yaml:",inline"`
		Path       naming.Path `json:"path" yaml:"path"`
		Node       string      `json:"node" yaml:"node"`
	}

	// InstanceConfigDeleting event is pushed during imon orchestration deleting
	// step.
	InstanceConfigDeleting struct {
		pubsub.Msg `yaml:",inline"`
		Path       naming.Path `json:"path" yaml:"path"`
		Node       string      `json:"node" yaml:"node"`
	}

	// InstanceConfigServed says this node served the config file of the
	// object to the peer Node, as one installing it: the peer has an
	// instance coming, which an orchestration deleting the object waits
	// for, as its monitor may not have reached this node yet.
	InstanceConfigServed struct {
		pubsub.Msg `yaml:",inline"`
		Path       naming.Path `json:"path" yaml:"path"`
		Node       string      `json:"node" yaml:"node"`
	}

	// InstanceConfigFor message is published by a node during analyse of
	// instance config file that is scoped for foreign nodes (peers).
	InstanceConfigFor struct {
		pubsub.Msg `yaml:",inline"`
		Path       naming.Path `json:"path" yaml:"path"`
		Node       string      `json:"node" yaml:"node"`
		// Orchestrate is the config orchestrate value. it may be used by peers
		// just after installation of fetched instance config file
		Orchestrate string `json:"orchestrate" yaml:"orchestrate"`
		// Scope is the list of nodes that have to fetch this config
		Scope []string `json:"scope" yaml:"scope"`
		// UpdatedAt is the config file time stamp
		UpdatedAt time.Time `json:"updated_at" yaml:"updated_at"`
	}

	InstanceConfigUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Path       naming.Path     `json:"path" yaml:"path"`
		Node       string          `json:"node" yaml:"node"`
		Value      instance.Config `json:"instance_config" yaml:"instance_config"`
	}

	// InstanceFrozenFileUpdated is emitted by a fs watcher, or imon when an instance frozen file is updated or created.
	InstanceFrozenFileUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Path       naming.Path `json:"path" yaml:"path"`
		File       string      `json:"file" yaml:"file"`
		At         time.Time   `json:"at" yaml:"at"`

		// Scope is the scope of the freeze the flag records.
		Scope freeze.Scope `json:"scope,omitempty" yaml:"scope,omitempty"`
	}

	// InstanceFrozenFileRemoved is emitted by a fs watcher or iman when an instance frozen file is removed.
	InstanceFrozenFileRemoved struct {
		pubsub.Msg `yaml:",inline"`
		Path       naming.Path `json:"path" yaml:"path"`
		File       string      `json:"file" yaml:"file"`
		At         time.Time   `json:"at" yaml:"at"`
	}

	// InstanceStoppedFileUpdated is emitted by imon when the flag saying the
	// instance was stopped on purpose is raised.
	InstanceStoppedFileUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Path       naming.Path `json:"path" yaml:"path"`
		File       string      `json:"file" yaml:"file"`
		At         time.Time   `json:"at" yaml:"at"`
	}

	// InstanceStoppedFileRemoved is emitted by imon when the flag saying the
	// instance was stopped on purpose is lowered.
	InstanceStoppedFileRemoved struct {
		pubsub.Msg `yaml:",inline"`
		Path       naming.Path `json:"path" yaml:"path"`
		File       string      `json:"file" yaml:"file"`
		At         time.Time   `json:"at" yaml:"at"`
	}

	InstanceMonitorAction struct {
		pubsub.Msg `yaml:",inline"`
		Path       naming.Path            `json:"path" yaml:"path"`
		Node       string                 `json:"node" yaml:"node"`
		Action     instance.MonitorAction `json:"action" yaml:"action"`
		RID        string                 `json:"rid" yaml:"rid"`
	}

	InstanceMonitorDeleted struct {
		pubsub.Msg       `yaml:",inline"`
		Path             naming.Path             `json:"path" yaml:"path"`
		Node             string                  `json:"node" yaml:"node"`
		OrchestrationEnd *ObjectOrchestrationEnd `json:"orchestration_end" yaml:"orchestration_end"`
	}

	InstanceMonitorUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Path       naming.Path      `json:"path" yaml:"path"`
		Node       string           `json:"node" yaml:"node"`
		Value      instance.Monitor `json:"instance_monitor" yaml:"instance_monitor"`
	}

	// InstanceResourceInfoUpdated is emitted when a node refreshed the resource
	// info cache of one of its instances. It is a signal only: the key-values
	// are not carried, the collector speaker fetches them from Node with the
	// GetInstanceResourceInfo api when it is ready to report them.
	InstanceResourceInfoUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Path       naming.Path `json:"path" yaml:"path"`
		Node       string      `json:"node" yaml:"node"`
		Checksum   string      `json:"checksum" yaml:"checksum"`
		UpdatedAt  time.Time   `json:"updated_at" yaml:"updated_at"`
	}

	InstanceStatusDeleted struct {
		pubsub.Msg `yaml:",inline"`
		Path       naming.Path `json:"path" yaml:"path"`
		Node       string      `json:"node" yaml:"node"`
		PeerDropAt time.Time   `json:"peer_drop_at"`
	}

	InstanceStatusPost struct {
		pubsub.Msg `yaml:",inline"`
		Path       naming.Path     `json:"path" yaml:"path"`
		Node       string          `json:"node" yaml:"node"`
		Value      instance.Status `json:"instance_status" yaml:"instance_status"`
	}

	InstanceStatusUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Path       naming.Path     `json:"path" yaml:"path"`
		Node       string          `json:"node" yaml:"node"`
		Value      instance.Status `json:"instance_status" yaml:"instance_status"`
	}

	InstanceConfigManagerDone struct {
		pubsub.Msg `yaml:",inline"`
		Path       naming.Path `json:"path" yaml:"path"`
		File       string      `json:"file" yaml:"file"`
	}

	JoinError struct {
		pubsub.Msg `yaml:",inline"`
		// CandidateNode is the candidate node that can't be added to cluster config nodes
		CandidateNode string `json:"candidate_node" yaml:"candidate_node"`
		Reason        string `json:"reason" yaml:"reason"`
	}

	JoinIgnored struct {
		pubsub.Msg `yaml:",inline"`
		// CandidateNode is a candidate node that is already present in cluster config nodes
		CandidateNode string `json:"candidate_node" yaml:"candidate_node"`
	}

	JoinRequest struct {
		pubsub.Msg `yaml:",inline"`
		// CandidateNode is a candidate node to add to cluster config nodes
		CandidateNode string `json:"candidate_node" yaml:"candidate_node"`
	}

	JoinSuccess struct {
		pubsub.Msg `yaml:",inline"`
		// AddedNode is a node that has been successfully added to the cluster config nodes
		// after join request or sysadmin cluster config nodes update.
		AddedNode string `json:"added_node" yaml:"added_node"`
	}

	LeaveError struct {
		pubsub.Msg `yaml:",inline"`
		// CandidateNode is a candidate node that can't be removed from cluster config nodes
		CandidateNode string `json:"candidate_node" yaml:"candidate_node"`
		Reason        string
	}

	LeaveIgnored struct {
		pubsub.Msg `yaml:",inline"`
		// CandidateNode is a candidate node that is not a cluster config node
		CandidateNode string `json:"candidate_node" yaml:"candidate_node"`
	}

	// LeaveOverloadPeriod is published by the node monitor when the node is
	// no longer overloaded: its available memory and swap above the
	// minimum the node configuration sets.
	LeaveOverloadPeriod struct {
		pubsub.Msg `yaml:",inline"`
	}

	LeaveRequest struct {
		pubsub.Msg `yaml:",inline"`
		// CandidateNode is a node to remove to cluster config nodes
		CandidateNode string `json:"candidate_node" yaml:"candidate_node"`
	}

	LeaveSuccess struct {
		pubsub.Msg `yaml:",inline"`
		// RemovedNode is the successfully removed node from cluster config nodes
		RemovedNode string `json:"removed_node" yaml:"removed_node"`
	}

	// Log is a log message.
	//
	// Usage example:
	// labels := []pubsub.Label{{"subsystem", "imon"}, {"path", p.String()}}
	// pubsubBus.Pub(&msgbus.Log{Message: "orchestrate", Level: "debug"}, labels...)
	Log struct {
		pubsub.Msg `yaml:",inline"`
		Message    string `json:"message" yaml:"message"`
		Level      string `json:"level" yaml:"level"`
	}

	NodeConfigUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Node       string      `json:"node" yaml:"node"`
		Value      node.Config `json:"node_config" yaml:"node_config"`
	}

	NodeDataUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Node       string    `json:"node" yaml:"node"`
		Value      node.Node `json:"node_data" yaml:"node_data"`
	}

	// NodeFrozen message describe a node frozen state update
	NodeFrozen struct {
		pubsub.Msg `yaml:",inline"`
		Node       string `json:"node" yaml:"node"`

		// Status is true when frozen, else false
		Status bool `json:"is_frozen" yaml:"is_frozen"`

		// FrozenAt is the time when node has been frozen or zero when not frozen
		FrozenAt time.Time `json:"frozen_at" yaml:"frozen_at"`
	}

	// NodeFrozenFileRemoved is emitted by a fs watcher when a frozen file is removed from var.
	// The nmon goroutine listens to this event and updates the daemondata, which in turns emits a NodeFrozen{} event.
	NodeFrozenFileRemoved struct {
		pubsub.Msg `yaml:",inline"`
		File       string `json:"file" yaml:"file"`
	}

	// NodeFrozenFileUpdated is emitted by a fs watcher when a frozen file is updated or created in var.
	// The nmon goroutine listens to this event and updates the daemondata, which in turns emits a NodeFrozen{} event.
	NodeFrozenFileUpdated struct {
		pubsub.Msg `yaml:",inline"`
		File       string    `json:"file" yaml:"file"`
		At         time.Time `json:"at" yaml:"at"`
	}

	NodeMonitorDeleted struct {
		pubsub.Msg `yaml:",inline"`
		Node       string `json:"node" yaml:"node"`
	}

	NodeMonitorUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Node       string       `json:"node" yaml:"node"`
		Value      node.Monitor `json:"node_monitor" yaml:"node_monitor"`
	}

	NodeAlive struct {
		pubsub.Msg `yaml:",inline"`
		Node       string `json:"node" yaml:"node"`
	}

	NodeOsPathsUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Node       string    `json:"node" yaml:"node"`
		Value      san.Paths `json:"san_paths" yaml:"san_paths"`
	}

	// NodeNetworkStatusDeleted is published when the status of the setup of
	// a network on a node is gone: the network was torn down, its
	// configuration removed, or the node left.
	NodeNetworkStatusDeleted struct {
		pubsub.Msg `yaml:",inline"`
		Node       string `json:"node" yaml:"node"`
		Name       string `json:"name" yaml:"name"`
	}

	// NodeNetworkStatusUpdated is published when a node set up a network,
	// with what the setup made on the node: its device, its subnet, how it
	// reaches each other node, and what failed.
	NodeNetworkStatusUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Node       string           `json:"node" yaml:"node"`
		Name       string           `json:"name" yaml:"name"`
		Value      netstatus.Status `json:"network_status" yaml:"network_status"`
	}

	NodePoolStatusDeleted struct {
		pubsub.Msg `yaml:",inline"`
		Node       string `json:"node" yaml:"node"`
		Name       string `json:"name" yaml:"name"`
	}

	NodePoolStatusUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Node       string      `json:"node" yaml:"node"`
		Name       string      `json:"name" yaml:"name"`
		Value      pool.Status `json:"pool_status" yaml:"pool_status"`
	}

	// NodeTombstoneDeleted is published when a node removes its record of a
	// delete or a purge: every node up, none publishing the version of the
	// config it deleted, and each node that may have held it seen deleting
	// its instance, or a day later.
	NodeTombstoneDeleted struct {
		pubsub.Msg `yaml:",inline"`
		Node       string `json:"node" yaml:"node"`
		ID         string `json:"id" yaml:"id"`
		Path       string `json:"path" yaml:"path"`
	}

	// NodeTombstoneUpdated is published when a node writes its record of a
	// delete or a purge, the version of the config it deleted, as a node
	// may still hold it, or loads it at start, and when a peer's record is
	// received. A record never changes.
	NodeTombstoneUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Node       string           `json:"node" yaml:"node"`
		ID         string           `json:"id" yaml:"id"`
		Path       string           `json:"path" yaml:"path"`
		Value      tombstone.Record `json:"tombstone" yaml:"tombstone"`
	}

	NodeSplitAction struct {
		pubsub.Msg      `yaml:",inline"`
		Node            string `json:"node" yaml:"node"`
		Action          string `json:"action" yaml:"action"`
		NodeVotes       int    `json:"node_votes" yaml:"node_votes"`
		ArbitratorVotes int    `json:"arbitrator_votes" yaml:"arbitrator_votes"`
		Voting          int    `json:"voting" yaml:"voting"`
		ProVoters       int    `json:"pro_voters" yaml:"pro_voters"`
	}

	NodeStale struct {
		pubsub.Msg `yaml:",inline"`
		Node       string `json:"node" yaml:"node"`
	}

	// NodeAgentUpdated says what the agent of a node is, as the hb
	// messages of the node say it.
	NodeAgentUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Node       string      `json:"node" yaml:"node"`
		Value      agentinfo.T `json:"agent" yaml:"agent"`
	}

	// NodeTrustUpdated says what a node says of its cluster ca: the
	// local node as its listener installed it, a peer as its hb
	// messages say it. It is not forwarded to the peers: each node
	// reads it from the hb header of the node it is about.
	NodeTrustUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Node       string     `json:"node" yaml:"node"`
		Value      node.Trust `json:"trust" yaml:"trust"`
	}

	NodeStatsUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Node       string     `json:"node" yaml:"node"`
		Value      node.Stats `json:"node_stats" yaml:"node_stats"`
	}

	NodeStatusArbitratorsUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Node       string                           `json:"node" yaml:"node"`
		Value      map[string]node.ArbitratorStatus `json:"arbitrator_status" yaml:"arbitrator_status"`
	}

	// NodeStatusGenUpdates is emitted when then hb message gens are changed
	NodeStatusGenUpdates struct {
		pubsub.Msg `yaml:",inline"`
		Node       string
		// Value is Node.Status.Gen
		Value node.Gen `json:"gen" yaml:"gen"`
	}

	NodeLabelsCommited struct {
		pubsub.Msg `yaml:",inline"`
		Node       string  `json:"node" yaml:"node"`
		Value      label.M `json:"node_labels" yaml:"node_labels"`
	}

	NodeLabelsUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Node       string  `json:"node" yaml:"node"`
		Value      label.M `json:"node_labels" yaml:"node_labels"`
	}

	// NodeStatusUpdated is the message that nmon publish when node status is modified.
	// The Value.Gen may be outdated, daemondata has the most recent version of gen.
	NodeStatusUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Node       string      `json:"node" yaml:"node"`
		Value      node.Status `json:"node_status" yaml:"node_status"`
	}

	// ObjectCreated is the message published when a new object is detected by
	// localhost.
	ObjectCreated struct {
		pubsub.Msg `yaml:",inline"`
		Path       naming.Path `json:"path" yaml:"path"`
		Node       string      `json:"node" yaml:"node"`
	}

	// ObjectDeleted is the message published when an object deletion is
	// detected by localhost.
	ObjectDeleted struct {
		pubsub.Msg `yaml:",inline"`
		Path       naming.Path `json:"path" yaml:"path"`
		Node       string      `json:"node" yaml:"node"`
	}

	// NodeOrchestrationAccepted says the node monitor took an orchestration
	// on, and under which id. It is the node's version of
	// ObjectOrchestrationAccepted, and carries a node where that carries a
	// path: a target state asked of the nodes is an orchestration of the same
	// kind, run by nmon rather than imon.
	NodeOrchestrationAccepted struct {
		pubsub.Msg `yaml:",inline"`
		ID         string `json:"id" yaml:"id"`
		Node       string `json:"node" yaml:"node"`
		// Expect is the state the orchestration is for. A node is asked to
		// freeze by a global expect and to drain by a local one, so this is
		// whichever of the two the request set.
		Expect                string                   `json:"expect" yaml:"expect"`
		GlobalExpect          node.MonitorGlobalExpect `json:"global_expect" yaml:"global_expect"`
		GlobalExpectUpdatedAt time.Time                `json:"global_expect_updated_at" yaml:"global_expect_updated_at"`
	}

	NodeOrchestrationEnd struct {
		pubsub.Msg            `yaml:",inline"`
		ID                    string                   `json:"id" yaml:"id"`
		Node                  string                   `json:"node" yaml:"node"`
		Expect                string                   `json:"expect" yaml:"expect"`
		GlobalExpect          node.MonitorGlobalExpect `json:"global_expect" yaml:"global_expect"`
		GlobalExpectUpdatedAt time.Time                `json:"global_expect_updated_at" yaml:"global_expect_updated_at"`
		Aborted               bool                     `json:"aborted" yaml:"aborted"`

		// Failed says the orchestration gave up rather than reached what it
		// was for, and Error says what it ended on. An orchestration ends
		// either way, so the end is not the verdict by itself, and a client
		// waiting on the id would otherwise have to read the states back and
		// judge for itself.
		Failed bool   `json:"failed" yaml:"failed"`
		Error  string `json:"error,omitempty" yaml:"error,omitempty"`
	}

	NodeOrchestrationRefused struct {
		pubsub.Msg   `yaml:",inline"`
		ID           string                    `json:"id" yaml:"id"`
		Node         string                    `json:"node" yaml:"node"`
		Reason       string                    `json:"reason" yaml:"reason"`
		GlobalExpect *node.MonitorGlobalExpect `json:"global_expect" yaml:"global_expect"`
	}

	ObjectOrchestrationAccepted struct {
		pubsub.Msg            `yaml:",inline"`
		ID                    string                       `json:"id" yaml:"id"`
		Node                  string                       `json:"node" yaml:"node"`
		Path                  naming.Path                  `json:"path" yaml:"path"`
		GlobalExpect          instance.MonitorGlobalExpect `json:"global_expect" yaml:"global_expect"`
		GlobalExpectUpdatedAt time.Time                    `json:"global_expect_updated_at" yaml:"global_expect_updated_at"`
	}

	ObjectOrchestrationEnd struct {
		pubsub.Msg            `yaml:",inline"`
		ID                    string                       `json:"id" yaml:"id"`
		Node                  string                       `json:"node" yaml:"node"`
		Path                  naming.Path                  `json:"path" yaml:"path"`
		GlobalExpect          instance.MonitorGlobalExpect `json:"global_expect" yaml:"global_expect"`
		GlobalExpectUpdatedAt time.Time                    `json:"global_expect_updated_at" yaml:"global_expect_updated_at"`
		Aborted               bool                         `json:"aborted" yaml:"aborted"`

		// Failed says the orchestration ended with instances that did not
		// reach what it was for, and Error names them and the state they
		// ended on. An orchestration ends when every node is done with it,
		// whether it did what was asked or gave up, so the end is not the
		// verdict by itself, and a client waiting on the id would otherwise
		// have to read the instance states back and judge for itself.
		Failed bool   `json:"failed" yaml:"failed"`
		Error  string `json:"error,omitempty" yaml:"error,omitempty"`
	}

	ObjectOrchestrationRefused struct {
		pubsub.Msg   `yaml:",inline"`
		ID           string                        `json:"id" yaml:"id"`
		Node         string                        `json:"node" yaml:"node"`
		Path         naming.Path                   `json:"path" yaml:"path"`
		Reason       string                        `json:"reason" yaml:"reason"`
		GlobalExpect *instance.MonitorGlobalExpect `json:"global_expect" yaml:"global_expect"`
	}

	ObjectStatusDeleted struct {
		pubsub.Msg `yaml:",inline"`
		Path       naming.Path `json:"path" yaml:"path"`
		Node       string      `json:"node" yaml:"node"`
	}

	ObjectStatusDone struct {
		pubsub.Msg `yaml:",inline"`
		Path       naming.Path `json:"path" yaml:"path"`
	}

	ObjectStatusUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Path       naming.Path   `json:"path" yaml:"path"`
		Node       string        `json:"node" yaml:"node"`
		Value      object.Status `json:"object_status" yaml:"object_status"`
		SrcEv      any           `json:"source_event" yaml:"source_event"`
	}

	ProgressInstanceMonitor struct {
		pubsub.Msg `yaml:",inline"`
		Path       naming.Path           `json:"path" yaml:"path"`
		Node       string                `json:"node" yaml:"node"`
		State      instance.MonitorState `json:"instance_monitor_state" yaml:"instance_monitor_state"`
		SessionID  xsession.ID           `json:"session_id" yaml:"session_id"`
		IsPartial  bool                  `json:"is_partial" yaml:"is_partial"`

		// IsOrphaned says the process that reported the action of
		// SessionID running ended, and State is the idle its action
		// is given if it did not report its end: a command killed
		// reports none, and the instance would stay in its action
		// for good.
		IsOrphaned bool `json:"is_orphaned" yaml:"is_orphaned"`
	}

	NodeRejoin struct {
		pubsub.Msg     `yaml:",inline"`
		IsUpgrading    bool
		LastShutdownAt time.Time
		Nodes          []string
	}

	RemoteFileConfig struct {
		pubsub.Msg `yaml:",inline"`
		Path       naming.Path `json:"path" yaml:"path"`
		Node       string      `json:"node" yaml:"node"`
		File       string      `json:"file" yaml:"file"`

		// MarkStopped asks that the instance the fetched configuration
		// creates be flagged stopped on purpose, so the daemon does not
		// start it as soon as the configuration lands, before the operator
		// asked for anything.
		MarkStopped bool `json:"mark_stopped" yaml:"mark_stopped"`

		UpdatedAt time.Time       `json:"updated_at" yaml:"updated_at"`
		Ctx       context.Context `json:"-" yaml:"-"`
		Err       chan error      `json:"-" yaml:"-"`
	}

	// RunFileUpdated is emitted by the fs_watcher when it detects a
	// new or initial resource run file in <var>.
	RunFileUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Path       naming.Path `json:"path" yaml:"path"`
		File       string      `json:"file" yaml:"file"`
		RID        string      `json:"rid" yaml:"rid"`
		At         time.Time   `json:"at" yaml:"at"`
	}

	// FileInstalled is published when an install of a resource of a local
	// instance wrote files, by a start, a provision, a task or a change of
	// a key, and not when it found them up to date: what reads them is to
	// read them again.
	FileInstalled struct {
		pubsub.Msg `yaml:",inline"`
		Node       string      `json:"node" yaml:"node"`
		Path       naming.Path `json:"path" yaml:"path"`
		RID        string      `json:"rid" yaml:"rid"`

		// Files are the files written, relative to the head of the
		// resource.
		Files []string `json:"files" yaml:"files"`

		At time.Time `json:"at" yaml:"at"`
	}

	// InstanceStateFileUpdated is emitted by the api when a peer wrote a
	// state file of a local instance, as the source of a sync writes the
	// last sync record of a peer it synced, and by the daemon when it
	// wrote one itself, as the record of the network filter it set under
	// a running resource. The status of the instance read the file, and
	// is outdated.
	InstanceStateFileUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Path       naming.Path `json:"path" yaml:"path"`
		Node       string      `json:"node" yaml:"node"`
		File       string      `json:"file" yaml:"file"`
	}

	// RunFileRemoved is emitted by the fs_watcher when it detects a
	// resource run file is deleted in <var>.
	RunFileRemoved struct {
		pubsub.Msg `yaml:",inline"`
		Path       naming.Path `json:"path" yaml:"path"`
		File       string      `json:"file" yaml:"file"`
		RID        string      `json:"rid" yaml:"rid"`
		At         time.Time   `json:"at" yaml:"at"`
	}

	SetInstanceMonitor struct {
		pubsub.Msg `yaml:",inline"`
		Path       naming.Path               `json:"path" yaml:"path"`
		Node       string                    `json:"node" yaml:"node"`
		Value      instance.MonitorUpdate    `json:"instance_monitor_update" yaml:"instance_monitor_update"`
		Err        errcontext.ErrCloseSender `json:"-" yaml:"-"`
	}

	SetInstanceMonitorRefused struct {
		pubsub.Msg `yaml:",inline"`
		Path       naming.Path            `json:"path" yaml:"path"`
		Node       string                 `json:"node" yaml:"node"`
		Value      instance.MonitorUpdate `json:"instance_monitor_update" yaml:"instance_monitor_update"`
	}

	SetNodeMonitor struct {
		pubsub.Msg `yaml:",inline"`
		Node       string                    `json:"node" yaml:"node"`
		Value      node.MonitorUpdate        `json:"node_monitor_update" yaml:"node_monitor_update"`
		Err        errcontext.ErrCloseSender `json:"-" yaml:"-"`
	}

	WatchDog struct {
		pubsub.Msg `yaml:",inline"`
		Bus        string `json:"bus" yaml:"bus"`
	}

	ZoneRecordDeleted struct {
		pubsub.Msg `yaml:",inline"`
		Path       naming.Path `json:"path" yaml:"path"`
		Node       string      `json:"node" yaml:"node"`
		Name       string      `json:"name" yaml:"name"`
		Type       string      `json:"type" yaml:"type"`
		TTL        int         `json:"ttl" yaml:"ttl"`
		Content    string      `json:"content" yaml:"content"`
	}
	ZoneRecordUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Path       naming.Path `json:"path" yaml:"path"`
		Node       string      `json:"node" yaml:"node"`
		Name       string      `json:"name" yaml:"name"`
		Type       string      `json:"type" yaml:"type"`
		TTL        int         `json:"ttl" yaml:"ttl"`
		Content    string      `json:"content" yaml:"content"`
	}

	// NetworkPeersUpdated is published when the peers of a network of the
	// node changed, after its setup: a node joined or left the network, an
	// address of a node changed, or the tunnel to a node. A file rendered from
	// the peers is to be rendered again.
	NetworkPeersUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Node       string `json:"node" yaml:"node"`
		Name       string `json:"name" yaml:"name"`
	}

	// NetLinkDown is published when a network link goes down
	NetLinkDown struct {
		pubsub.Msg `yaml:",inline"`
		Node       string `json:"node" yaml:"node"`
		LinkIndex  int    `json:"link_index" yaml:"link_index"`
		LinkName   string `json:"link_name" yaml:"link_name"`
	}

	// NetworkSetupRequest asks the node monitor of Node to set up the
	// networks named, all of them when none is named. Err is sent the
	// error of the setup, once run.
	NetworkSetupRequest struct {
		pubsub.Msg `yaml:",inline"`
		Node       string                    `json:"node" yaml:"node"`
		Names      []string                  `json:"names" yaml:"names"`
		SessionID  uuid.UUID                 `json:"session_id" yaml:"session_id"`
		Err        errcontext.ErrCloseSender `json:"-" yaml:"-"`
	}

	// NetLinkUp is published when a network link goes up
	NetLinkUp struct {
		pubsub.Msg `yaml:",inline"`
		Node       string `json:"node" yaml:"node"`
		LinkIndex  int    `json:"link_index" yaml:"link_index"`
		LinkName   string `json:"link_name" yaml:"link_name"`
	}

	// NetIPAddrAdded is published when an IP address is added to a link
	NetIPAddrAdded struct {
		pubsub.Msg `yaml:",inline"`
		Node       string `json:"node" yaml:"node"`
		// NSID is the id the namespace of the daemon holds for the
		// network namespace of the link, as the one of a container, nil
		// for a link of the namespace of the daemon.
		NSID      *int   `json:"nsid,omitempty" yaml:"nsid,omitempty"`
		LinkIndex int    `json:"link_index" yaml:"link_index"`
		LinkName  string `json:"link_name" yaml:"link_name"`
		Address   string `json:"address" yaml:"address"`
	}

	// NetIPAddrDeleted is published when an IP address is deleted from a link
	NetIPAddrDeleted struct {
		pubsub.Msg `yaml:",inline"`
		Node       string `json:"node" yaml:"node"`
		// NSID is the id the namespace of the daemon holds for the
		// network namespace of the link, nil for a link of the namespace
		// of the daemon.
		NSID      *int   `json:"nsid,omitempty" yaml:"nsid,omitempty"`
		LinkIndex int    `json:"link_index" yaml:"link_index"`
		LinkName  string `json:"link_name" yaml:"link_name"`
		Address   string `json:"address" yaml:"address"`
	}

	// FSMounted is published when a filesystem is mounted
	FSMounted struct {
		pubsub.Msg `yaml:",inline"`
		Node       string `json:"node" yaml:"node"`
		MountPoint string `json:"mount_point" yaml:"mount_point"`
		FSType     string `json:"fs_type" yaml:"fs_type"`
		Source     string `json:"source" yaml:"source"`
		Options    string `json:"options" yaml:"options"`
	}

	// FSUmounted is published when a filesystem is unmounted
	FSUmounted struct {
		pubsub.Msg `yaml:",inline"`
		Node       string `json:"node" yaml:"node"`
		MountPoint string `json:"mount_point" yaml:"mount_point"`
		FSType     string `json:"fs_type" yaml:"fs_type"`
		Source     string `json:"source" yaml:"source"`
		Options    string `json:"options" yaml:"options"`
	}

	// FSRemounted is published when a filesystem is remounted
	FSRemounted struct {
		pubsub.Msg `yaml:",inline"`
		Node       string `json:"node" yaml:"node"`
		MountPoint string `json:"mount_point" yaml:"mount_point"`
		FSType     string `json:"fs_type" yaml:"fs_type"`
		Source     string `json:"source" yaml:"source"`
		Options    string `json:"options" yaml:"options"`
	}

	// DrbdResourceUpdated is published when the state of a drbd resource
	// changed on the node: a role, a disk or peer disk state, a connection,
	// a replication state, as a peer connects or a resync ends.
	DrbdResourceUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Node       string `json:"node" yaml:"node"`
		Res        string `json:"res" yaml:"res"`
	}

	// VirtDomainUpdated is published when a libvirt domain an instance of
	// the node holds changed state: started, stopped, shut down by its
	// guest, crashed, suspended, migrated.
	VirtDomainUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Node       string `json:"node" yaml:"node"`
		Name       string `json:"name" yaml:"name"`
	}

	// ContainerUpdated is published when a podman or docker container an
	// instance of the node holds changed state: started, exited, killed
	// for memory, paused, removed, its health changed. Type is the driver
	// type of the resources of the engine, as "container.podman".
	ContainerUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Node       string `json:"node" yaml:"node"`
		Type       string `json:"type" yaml:"type"`
		Name       string `json:"name" yaml:"name"`
	}

	// ContainerImageRemoved is published when an image was untagged or
	// removed from the store of an engine the node watches the events of,
	// as by an image rm or an image prune. Type is the driver type of the
	// resources of the engine, as "container.podman". Store is the store
	// of the engine the image was in, as the image prefetch names it,
	// empty for the one of the system. Name and ID are the image as the
	// engine tells it, either or both: docker tells the id alone. Both are
	// empty when the event stream of the engine started, or started
	// again, and removals may have been missed meanwhile.
	ContainerImageRemoved struct {
		pubsub.Msg `yaml:",inline"`
		Node       string `json:"node" yaml:"node"`
		Type       string `json:"type" yaml:"type"`
		Store      string `json:"store" yaml:"store"`
		Name       string `json:"name" yaml:"name"`
		ID         string `json:"id" yaml:"id"`
	}

	// ImagePrefetchUpdated is published when the outcome of the prefetch
	// of an image on the node changed to failed, or from failed: the
	// copy and the pull the daemon ran for the container resources not
	// started there failed, or the image is in the store of the engine
	// after a prefetch that had failed. Pull is the image and where it is
	// fetched to, as the instance configs say it for their resources,
	// State the outcome, "failed", "pulled" or "present", and Error what
	// the nodes asked for a copy, then the registry, said of a failed
	// prefetch.
	ImagePrefetchUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Node       string        `json:"node" yaml:"node"`
		Pull       resource.Pull `json:"pull" yaml:"pull"`
		State      string        `json:"state" yaml:"state"`
		Error      string        `json:"error" yaml:"error"`
	}

	// MdArrayUpdated is published when an md array of the node changed
	// state, as the kernel tells: a resync or a recovery started or ended,
	// a device failed, was added or removed, an array started or stopped.
	// Name is the kernel name of the array, as "md127", empty when the
	// event names none, for the instances holding any md array. UUID is
	// the uuid of the array when it is held by an md resource that did not
	// know its kernel name yet, as one assembled outside of the agent.
	MdArrayUpdated struct {
		pubsub.Msg `yaml:",inline"`
		Node       string `json:"node" yaml:"node"`
		Name       string `json:"name" yaml:"name"`
		UUID       string `json:"uuid,omitempty" yaml:"uuid,omitempty"`
	}
)

func DropPendingMsg(c <-chan any, duration time.Duration) {
	dropping := make(chan bool)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), duration)
		defer cancel()
		dropping <- true
		for {
			select {
			case <-c:
			case <-ctx.Done():
				return
			}
		}
	}()
	<-dropping
}

func (e *ArbitratorError) Kind() string {
	return "ArbitratorError"
}

func (e *AuditStart) Kind() string {
	return "AuditStart"
}

func (e *AuditStop) Kind() string {
	return "AuditStop"
}

func (e *ClusterConfigUpdated) Kind() string {
	return "ClusterConfigUpdated"
}

func (e *ClusterConfigUpdated) Key() string {
	return "ClusterConfigUpdated"
}

func (e *ClusterStatusUpdated) Kind() string {
	return "ClusterStatusUpdated"
}

func (e *ConfigFileRemoved) Kind() string {
	return "ConfigFileRemoved"
}

func (e *ConfigFileUpdated) Kind() string {
	return "ConfigFileUpdated"
}

func (e *ClientSubscribed) Kind() string {
	return "ClientSubscribed"
}

func (e *ClientUnsubscribed) Kind() string {
	return "ClientUnsubscribed"
}

func (e *DaemonCollectorUpdated) Kind() string {
	return "DaemonCollectorUpdated"
}

func (e *DaemonCollectorUpdated) Key() string {
	return fmt.Sprintf("DaemonCollectorUpdated,node=%s", e.Node)
}

func (e *DaemonCtl) Kind() string {
	return "DaemonCtl"
}

func (e *DaemonDataUpdated) Kind() string {
	return "DaemonDataUpdated"
}

func (e *DaemonDnsUpdated) Kind() string {
	return "DaemonDnsUpdated"
}

func (e *DaemonDnsUpdated) Key() string {
	return fmt.Sprintf("DaemonDnsUpdated,node=%s", e.Node)
}

func (e *DaemonHeartbeatUpdated) Kind() string {
	return "DaemonHeartbeatUpdated"
}

func (e *DaemonHeartbeatUpdated) Key() string {
	return fmt.Sprintf("DaemonHeartbeatUpdated,node=%s", e.Node)
}

func (e *DaemonListenerCertificateUpdated) Kind() string {
	return "DaemonListenerCertificateUpdated"
}

func (e *DaemonListenerCertificateUpdated) Key() string {
	return fmt.Sprintf("DaemonListenerCertificateUpdated,node=%s", e.Node)
}

func (e *DaemonListenerUpdated) Kind() string {
	return "DaemonListenerUpdated"
}

func (e *DaemonListenerUpdated) Key() string {
	return fmt.Sprintf("DaemonListenerUpdated,node=%s", e.Node)
}

func (e *DaemonRunnerImonUpdated) Kind() string {
	return "DaemonRunnerImonUpdated"
}

func (e *DaemonRunnerImonUpdated) Key() string {
	return fmt.Sprintf("DaemonRunnerImonUpdated,node=%s", e.Node)
}

func (e *DaemonSchedulerUpdated) Kind() string {
	return "DaemonSchedulerUpdated"
}

func (e *DaemonSchedulerUpdated) Key() string {
	return fmt.Sprintf("DaemonSchedulerUpdated,node=%s", e.Node)
}

func (e *DaemonStatusUpdated) Kind() string {
	return "DaemonStatusUpdated"
}

func (e *DaemonStatusUpdated) Key() string {
	return fmt.Sprintf("DaemonStatusUpdated,node=%s", e.Node)
}

func (e *EnterOverloadPeriod) Kind() string {
	return "EnterOverloadPeriod"
}

func (e *LeaveOverloadPeriod) Kind() string {
	return "LeaveOverloadPeriod"
}

func (e *Exec) Kind() string {
	return "Exec"
}

func (e *ExecFailed) Kind() string {
	return "ExecFailed"
}

func (e *ExecSuccess) Kind() string {
	return "ExecSuccess"
}

func (e *Exit) Kind() string {
	return "Exit"
}

func (e *ForgetPeer) Kind() string {
	return "ForgetPeer"
}

func (e *HeartbeatMessageTypeUpdated) Kind() string {
	return "HeartbeatMessageTypeUpdated"
}

func (e *HeartbeatMessageTypeUpdated) Key() string {
	return fmt.Sprintf("HeartbeatMessageTypeUpdated,node=%s", e.Node)
}

func (e *HeartbeatPeerCompatUpdated) Kind() string {
	return "HeartbeatPeerCompatUpdated"
}

func (e *HeartbeatPeerCompatUpdated) Key() string {
	return fmt.Sprintf("HeartbeatPeerCompatUpdated,node=%s", e.Node)
}

func (e *HeartbeatAlive) Kind() string {
	return "HeartbeatAlive"
}

func (e *HeartbeatRotateError) Kind() string {
	return "HeartbeatRotateError"
}

func (e *HeartbeatRotateRequest) Kind() string {
	return "HeartbeatRotateRequest"
}

func (e *HeartbeatRotateSuccess) Kind() string {
	return "HeartbeatRotateSuccess"
}

func (e *HeartbeatSecretUpdated) Kind() string {
	return "HeartbeatSecretUpdated"
}

func (e *HeartbeatStale) Kind() string {
	return "HeartbeatStale"
}

func (e *ClusterDataSnapshotRequest) Kind() string {
	return "ClusterDataSnapshotRequest"
}

func (e *InstanceActionPending) Kind() string {
	return "InstanceActionPending"
}

func (e *InstanceActionPending) Key() string {
	return fmt.Sprintf("InstanceActionPending,path=%s,node=%s,exec_id=%s,phase=%s", e.Path, e.Node, e.Action.ExecID, e.Phase)
}

func (e *InstanceActionSent) Kind() string {
	return "InstanceActionSent"
}

func (e *InstanceActionSent) Key() string {
	return fmt.Sprintf("InstanceActionSent,path=%s,node=%s,exec_id=%s,phase=%s", e.Path, e.Node, e.ExecID, e.Phase)
}

func (e *InstanceConfigDeleted) Kind() string {
	return "InstanceConfigDeleted"
}

func (e *InstanceConfigDeleted) KeysToDelete() []string {
	return []string{
		fmt.Sprintf("InstanceConfigUpdated,path=%s,node=%s", e.Path, e.Node),
	}
}

func (e *InstanceConfigDeleting) Kind() string {
	return "InstanceConfigDeleting"
}

func (e *InstanceConfigFor) Kind() string {
	return "InstanceConfigFor"
}

func (e *InstanceConfigServed) Kind() string {
	return "InstanceConfigServed"
}

func (e *InstanceConfigUpdated) Kind() string {
	return "InstanceConfigUpdated"
}

func (e *InstanceConfigUpdated) Key() string {
	return fmt.Sprintf("InstanceConfigUpdated,path=%s,node=%s", e.Path, e.Node)
}

func (e *InstanceFrozenFileRemoved) Kind() string {
	return "InstanceFrozenFileRemoved"
}

func (e *InstanceFrozenFileUpdated) Kind() string {
	return "InstanceFrozenFileUpdated"
}

func (e *InstanceMonitorAction) Kind() string {
	return "InstanceMonitorAction"
}

func (e *InstanceStoppedFileRemoved) Kind() string {
	return "InstanceStoppedFileRemoved"
}

func (e *InstanceStoppedFileUpdated) Kind() string {
	return "InstanceStoppedFileUpdated"
}

func (e *InstanceMonitorDeleted) Kind() string {
	return "InstanceMonitorDeleted"
}

func (e *InstanceMonitorDeleted) KeysToDelete() []string {
	return []string{
		fmt.Sprintf("InstanceMonitorUpdated,path=%s,node=%s", e.Path, e.Node),
	}
}

func (e *InstanceMonitorUpdated) Kind() string {
	return "InstanceMonitorUpdated"
}

func (e *InstanceMonitorUpdated) Key() string {
	return fmt.Sprintf("InstanceMonitorUpdated,path=%s,node=%s", e.Path, e.Node)
}

func (e *InstanceResourceInfoUpdated) Kind() string {
	return "InstanceResourceInfoUpdated"
}

func (e *InstanceResourceInfoUpdated) Key() string {
	return fmt.Sprintf("InstanceResourceInfoUpdated,path=%s,node=%s", e.Path, e.Node)
}

func (e *InstanceStatusDeleted) Kind() string {
	return "InstanceStatusDeleted"
}

func (e *InstanceStatusDeleted) KeysToDelete() []string {
	return []string{
		fmt.Sprintf("InstanceStatusUpdated,path=%s,node=%s", e.Path, e.Node),
	}
}

func (e *InstanceStatusPost) Kind() string {
	return "InstanceStatusPost"
}

func (e *InstanceStatusUpdated) Kind() string {
	return "InstanceStatusUpdated"
}

func (e *InstanceStatusUpdated) Key() string {
	return fmt.Sprintf("InstanceStatusUpdated,path=%s,node=%s", e.Path, e.Node)
}

func (e *InstanceConfigManagerDone) Kind() string {
	return "InstanceConfigManagerDone"
}

func (e *JoinError) Kind() string {
	return "JoinError"
}

func (e *JoinIgnored) Kind() string {
	return "JoinIgnored"
}

func (e *JoinRequest) Kind() string {
	return "JoinRequest"
}

func (e *JoinSuccess) Kind() string {
	return "JoinSuccess"
}

func (e *LeaveError) Kind() string {
	return "LeaveError"
}

func (e *LeaveIgnored) Kind() string {
	return "LeaveIgnored"
}

func (e *LeaveRequest) Kind() string {
	return "LeaveRequest"
}

func (e *LeaveSuccess) Kind() string {
	return "LeaveSuccess"
}

func (e *Log) Kind() string {
	return "Log"
}

func (e *NodeAlive) Kind() string {
	return "NodeAlive"
}

func (e *NodeConfigUpdated) Kind() string {
	return "NodeConfigUpdated"
}

func (e *NodeConfigUpdated) Key() string {
	return fmt.Sprintf("NodeConfigUpdated,node=%s", e.Node)
}

func (e *NodeDataUpdated) Kind() string {
	return "NodeDataUpdated"
}

func (e *NodeDataUpdated) Key() string {
	return fmt.Sprintf("NodeDataUpdated,node=%s", e.Node)
}

func (e *NodeFrozen) Kind() string {
	return "NodeFrozen"
}

func (e *NodeFrozenFileRemoved) Kind() string {
	return "NodeFrozenFileRemoved"
}

func (e *NodeFrozenFileUpdated) Kind() string {
	return "NodeFrozenFileUpdated"
}

func (e *NodeMonitorDeleted) Kind() string {
	return "NodeMonitorDeleted"
}

func (e *NodeMonitorDeleted) KeysToDelete() []string {
	return []string{
		fmt.Sprintf("NodeMonitorUpdated,node=%s", e.Node),
	}
}

func (e *NodeMonitorUpdated) Kind() string {
	return "NodeMonitorUpdated"
}

func (e *NodeMonitorUpdated) Key() string {
	return fmt.Sprintf("NodeMonitorUpdated,node=%s", e.Node)
}

func (e *NodeOsPathsUpdated) Kind() string {
	return "NodeOsPathsUpdated"
}

func (e *NodeOsPathsUpdated) Key() string {
	return fmt.Sprintf("NodeOsPathsUpdated,node=%s", e.Node)
}

func (e *NodeSplitAction) Kind() string {
	return "NodeSplitAction"
}

func (e *NodeAgentUpdated) Kind() string {
	return "NodeAgentUpdated"
}

func (e *NodeAgentUpdated) Key() string {
	return fmt.Sprintf("NodeAgentUpdated,node=%s", e.Node)
}

func (e *NodeTrustUpdated) Kind() string {
	return "NodeTrustUpdated"
}

func (e *NodeTrustUpdated) Key() string {
	return fmt.Sprintf("NodeTrustUpdated,node=%s", e.Node)
}

func (e *NodeStatsUpdated) Kind() string {
	return "NodeStatsUpdated"
}

func (e *NodeStatsUpdated) Key() string {
	return fmt.Sprintf("NodeStatsUpdated,node=%s", e.Node)
}

func (e *NodeStatusArbitratorsUpdated) Kind() string {
	return "NodeStatusArbitratorsUpdated"
}

func (e *NodeStatusArbitratorsUpdated) Key() string {
	return fmt.Sprintf("NodeStatusArbitratorsUpdated,node=%s", e.Node)
}

func (e *NodeStatusGenUpdates) Kind() string {
	return "NodeStatusGenUpdates"
}

func (e *NodeStatusGenUpdates) Key() string {
	return fmt.Sprintf("NodeStatusGenUpdates,node=%s", e.Node)
}

func (e *NodeLabelsCommited) Kind() string {
	return "NodeLabelsCommited"
}

func (e *NodeLabelsUpdated) Kind() string {
	return "NodeLabelsUpdated"
}

func (e *NodeLabelsUpdated) Key() string {
	return fmt.Sprintf("NodeLabelsUpdated,node=%s", e.Node)
}

func (e *NodeStale) Kind() string {
	return "NodeStale"
}

func (e *NodeStatusUpdated) Kind() string {
	return "NodeStatusUpdated"
}

func (e *NodeStatusUpdated) Key() string {
	return fmt.Sprintf("NodeStatusUpdated,node=%s", e.Node)
}

func (e *ObjectCreated) Kind() string {
	return "ObjectCreated"
}

func (e *ObjectDeleted) Kind() string {
	return "ObjectDeleted"
}

func (e *NodeOrchestrationAccepted) Kind() string {
	return "NodeOrchestrationAccepted"
}

func (e *NodeOrchestrationEnd) Kind() string {
	return "NodeOrchestrationEnd"
}

func (e *NodeOrchestrationRefused) Kind() string {
	return "NodeOrchestrationRefused"
}

func (e *ObjectOrchestrationAccepted) Kind() string {
	return "ObjectOrchestrationAccepted"
}

func (e *ObjectOrchestrationEnd) Kind() string {
	return "ObjectOrchestrationEnd"
}

func (e *ObjectOrchestrationRefused) Kind() string {
	return "ObjectOrchestrationRefused"
}

func (e *ObjectStatusDeleted) Kind() string {
	return "ObjectStatusDeleted"
}

func (e *ObjectStatusDeleted) KeysToDelete() []string {
	return []string{
		fmt.Sprintf("ObjectStatusUpdated,path=%s", e.Path),
	}
}

func (e *ObjectStatusDone) Kind() string {
	return "ObjectStatusDone"
}

func (e *ObjectStatusUpdated) Key() string {
	return fmt.Sprintf("ObjectStatusUpdated,path=%s", e.Path)
}

func (e *ObjectStatusUpdated) Kind() string {
	return "ObjectStatusUpdated"
}

// KeysToDelete returns the key the status of the network is cached under,
// for the diff output to forget it.
func (e *NodeNetworkStatusDeleted) KeysToDelete() []string {
	return []string{
		fmt.Sprintf("NetworkStatusUpdated,node=%s,name=%s", e.Node, e.Name),
	}
}

func (e *NodeNetworkStatusDeleted) Kind() string {
	return "NodeNetworkStatusDeleted"
}

func (e *NodeNetworkStatusUpdated) Key() string {
	return fmt.Sprintf("NetworkStatusUpdated,node=%s,name=%s", e.Node, e.Name)
}

func (e *NodeNetworkStatusUpdated) Kind() string {
	return "NodeNetworkStatusUpdated"
}

// KeysToDelete returns the key the status of the pool is cached under, for
// the diff output to forget it.
func (e *NodePoolStatusDeleted) KeysToDelete() []string {
	return []string{
		fmt.Sprintf("PoolStatusUpdated,node=%s,name=%s", e.Node, e.Name),
	}
}

func (e *NodePoolStatusDeleted) Kind() string {
	return "NodePoolStatusDeleted"
}

func (e *NodePoolStatusUpdated) Key() string {
	return fmt.Sprintf("PoolStatusUpdated,node=%s,name=%s", e.Node, e.Name)
}

func (e *NodePoolStatusUpdated) Kind() string {
	return "NodePoolStatusUpdated"
}

func (e *NodeTombstoneDeleted) Key() string {
	return fmt.Sprintf("NodeTombstoneDeleted,node=%s,id=%s", e.Node, e.ID)
}

func (e *NodeTombstoneDeleted) Kind() string {
	return "NodeTombstoneDeleted"
}

func (e *NodeTombstoneUpdated) Key() string {
	return fmt.Sprintf("NodeTombstoneUpdated,node=%s,id=%s", e.Node, e.ID)
}

func (e *NodeTombstoneUpdated) Kind() string {
	return "NodeTombstoneUpdated"
}

func (e *ProgressInstanceMonitor) Kind() string {
	return "ProgressInstanceMonitor"
}

func (e *NodeRejoin) Kind() string {
	return "NodeRejoin"
}

func (e *RemoteFileConfig) Kind() string {
	return "RemoteFileConfig"
}

func (e *RunFileRemoved) Kind() string {
	return "RunFileRemoved"
}

func (e *InstanceStateFileUpdated) Kind() string {
	return "InstanceStateFileUpdated"
}

func (e *RunFileUpdated) Kind() string {
	return "RunFileUpdated"
}

func (e *FileInstalled) Kind() string {
	return "FileInstalled"
}

func (e *FileInstalled) Key() string {
	return fmt.Sprintf("FileInstalled,node=%s,path=%s,rid=%s", e.Node, e.Path, e.RID)
}

func (e *SetInstanceMonitor) Kind() string {
	return "SetInstanceMonitor"
}

func (e *SetInstanceMonitorRefused) Kind() string {
	return "SetInstanceMonitorRefused"
}

func (e *SetNodeMonitor) Kind() string {
	return "SetNodeMonitor"
}

func (e *WatchDog) Kind() string {
	return "WatchDog"
}

func (e *ZoneRecordDeleted) Kind() string {
	return "ZoneRecordDeleted"
}

func (e *ZoneRecordDeleted) KeysToDelete() []string {
	return []string{
		fmt.Sprintf("ZoneRecordUpdated,path=%s,node=%s,name=%s,type=%s", e.Path, e.Node, e.Name, e.Type),
	}
}

func (e *ZoneRecordUpdated) Kind() string {
	return "ZoneRecordUpdated"
}

func (e *ZoneRecordUpdated) Key() string {
	return fmt.Sprintf("ZoneRecordUpdated,path=%s,node=%s,name=%s,type=%s", e.Path, e.Node, e.Name, e.Type)
}

func (e *NetLinkDown) Kind() string {
	return "NetLinkDown"
}

func (e *NetLinkDown) Key() string {
	return fmt.Sprintf("NetLinkDown,node=%s,link_name=%s", e.Node, e.LinkName)
}

func (e *NetworkSetupRequest) Kind() string {
	return "NetworkSetupRequest"
}

// NewNetworkSetupRequestWithErr returns the request of the setup of the
// networks names on nodename, and the receiver of its error.
func NewNetworkSetupRequestWithErr(ctx context.Context, nodename string, names []string, sessionID uuid.UUID) (*NetworkSetupRequest, errcontext.ErrReceiver) {
	err := errcontext.New(ctx)
	return &NetworkSetupRequest{Node: nodename, Names: names, SessionID: sessionID, Err: err}, err
}

func (e *NetLinkUp) Kind() string {
	return "NetLinkUp"
}

func (e *NetLinkUp) Key() string {
	return fmt.Sprintf("NetLinkUp,node=%s,link_name=%s", e.Node, e.LinkName)
}

func (e *NetworkPeersUpdated) Kind() string {
	return "NetworkPeersUpdated"
}

func (e *NetworkPeersUpdated) Key() string {
	return fmt.Sprintf("NetworkPeersUpdated,node=%s,name=%s", e.Node, e.Name)
}

func (e *NetIPAddrAdded) Kind() string {
	return "NetIPAddrAdded"
}

func (e *NetIPAddrAdded) Key() string {
	return fmt.Sprintf("NetIPAddrAdded,node=%s,%slink_name=%s,address=%s", e.Node, nsidKey(e.NSID), e.LinkName, e.Address)
}

func (e *NetIPAddrDeleted) Kind() string {
	return "NetIPAddrDeleted"
}

func (e *NetIPAddrDeleted) Key() string {
	return fmt.Sprintf("NetIPAddrDeleted,node=%s,%slink_name=%s,address=%s", e.Node, nsidKey(e.NSID), e.LinkName, e.Address)
}

// nsidKey is the nsid part of the key of a network event, empty for an
// event of the namespace of the daemon.
func nsidKey(nsid *int) string {
	if nsid == nil {
		return ""
	}
	return fmt.Sprintf("nsid=%d,", *nsid)
}

func (e *FSMounted) Kind() string {
	return "FSMounted"
}

func (e *FSMounted) Key() string {
	return fmt.Sprintf("FSMounted,node=%s,mount_point=%s", e.Node, e.MountPoint)
}

func (e *FSUmounted) Kind() string {
	return "FSUmounted"
}

func (e *FSUmounted) Key() string {
	return fmt.Sprintf("FSUmounted,node=%s,mount_point=%s", e.Node, e.MountPoint)
}

func (e *FSRemounted) Kind() string {
	return "FSRemounted"
}

func (e *FSRemounted) Key() string {
	return fmt.Sprintf("FSRemounted,node=%s,mount_point=%s", e.Node, e.MountPoint)
}

func (e *DrbdResourceUpdated) Kind() string {
	return "DrbdResourceUpdated"
}

func (e *DrbdResourceUpdated) Key() string {
	return fmt.Sprintf("DrbdResourceUpdated,node=%s,res=%s", e.Node, e.Res)
}

func (e *VirtDomainUpdated) Kind() string {
	return "VirtDomainUpdated"
}

func (e *VirtDomainUpdated) Key() string {
	return fmt.Sprintf("VirtDomainUpdated,node=%s,name=%s", e.Node, e.Name)
}

func (e *ContainerUpdated) Kind() string {
	return "ContainerUpdated"
}

func (e *ContainerUpdated) Key() string {
	return fmt.Sprintf("ContainerUpdated,node=%s,type=%s,name=%s", e.Node, e.Type, e.Name)
}

func (e *ContainerImageRemoved) Kind() string {
	return "ContainerImageRemoved"
}

func (e *ContainerImageRemoved) Key() string {
	return fmt.Sprintf("ContainerImageRemoved,node=%s,type=%s,store=%s,name=%s,id=%s", e.Node, e.Type, e.Store, e.Name, e.ID)
}

func (e *ImagePrefetchUpdated) Kind() string {
	return "ImagePrefetchUpdated"
}

func (e *ImagePrefetchUpdated) Key() string {
	return fmt.Sprintf("ImagePrefetchUpdated,node=%s,key=%s", e.Node, e.Pull.Hash())
}

func (e *MdArrayUpdated) Kind() string {
	return "MdArrayUpdated"
}

func (e *MdArrayUpdated) Key() string {
	return fmt.Sprintf("MdArrayUpdated,node=%s,name=%s", e.Node, e.Name)
}

func NewSetInstanceMonitorWithErr(ctx context.Context, p naming.Path, nodename string, value instance.MonitorUpdate) (*SetInstanceMonitor, errcontext.ErrReceiver) {
	err := errcontext.New(ctx)
	return &SetInstanceMonitor{Path: p, Node: nodename, Value: value, Err: err}, err
}

func NewSetNodeMonitorWithErr(ctx context.Context, nodename string, value node.MonitorUpdate) (*SetNodeMonitor, errcontext.ErrReceiver) {
	err := errcontext.New(ctx)
	return &SetNodeMonitor{Node: nodename, Value: value, Err: err}, err
}
