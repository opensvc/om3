package daemondata

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"runtime"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/opensvc/om3/v3/core/event"
	"github.com/opensvc/om3/v3/core/hbtype"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/daemon/daemonenv"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/durationlog"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/pubsub"
)

type (
	// Caller defines interface to implement for daemondata loop cmd processing
	// the function will hold the daemondata loop while running
	//    err := Caller.call(ctx, d)
	//    Caller.SetError(err)
	Caller interface {
		call(context.Context, *data) error
		SetError(error)
	}

	data struct {
		// previousRemoteInfo map[node] of remoteInfo from clusterData data just
		// after full message applied (used to publish detected diff on full message applied).
		previousRemoteInfo map[string]remoteInfo

		// clusterData is the live current data (after apply msg from patch or subscription)
		clusterData *msgbus.ClusterData

		pendingEvs    []event.Event // list of local events for peers (not yet committed to eventQueue)
		eventQueue    eventQueue    // queues of local data events for peers
		gen           uint64        // gen of local TNodeData
		hbMessageType string        // latest created hb message type
		localNode     string

		// clusterNodes tracks the set of valid cluster members.
		// It is used to determine whether a heartbeat message should be accepted
		// (if its node name is a member of the cluster) or dropped
		// (if it is not a member).
		// The map is updated in response to msgbus.ClusterConfigUpdated events,
		// which include NodesAdded and NodesRemoved notifications.
		clusterNodes map[string]struct{}

		log       *plog.Logger
		publisher pubsub.Publisher
		sub       *pubsub.Subscription

		// msgLocalGen hold the latest published msg gen for localhost
		msgLocalGen node.Gen
		hbSendQ     chan<- hbtype.Msg

		// hbMsgPatchLength holds the hb mode of cluster nodes:
		//
		// for local node: value is set during func (d *data) getHbMessage()
		// for peer:  value it set during func (d *data) onReceiveHbMsg
		hbMsgPatchLength map[string]int

		// hbMsgType track the hb message type of cluster nodes
		// - localhost associated value is changed during setNextMsgType
		// - other nodes associated value is changed during onReceiveHbMsg
		hbMsgType map[string]string

		// hbGens holds the cluster nodes node.Gen
		//
		// values are used for the choice of next message type choice
		// - map[peer]node.Gen it set from the received node.Gen of peer
		// - map[localnode]node.Gen it from local gen after successful
		//   apply full, apply patch, or during commitPendingOps
		hbGens map[string]node.Gen

		// hbPatchMsgUpdated track last applied kind patch hb message
		// It is used to drop outdated patch messages
		hbPatchMsgUpdated map[string]time.Time

		// runID identifies this daemon run in the hb messages it sends.
		runID string

		// peerRuns is the daemon run of each peer, as its latest hb message
		// told, to detect a peer restart.
		peerRuns map[string]peerRun

		// peerRunCandidates is, for each peer, the run of its messages
		// stamped before the latest message of its known run: a run to
		// confirm before switching to it.
		peerRunCandidates map[string]peerRunCandidate

		// peerCompat is, for each peer, the data format level its latest
		// hb message says, and whether the body of its messages is ignored
		// for being of another level than this node's.
		peerCompat map[string]node.PeerCompat

		// awaitFull holds the peers ignored, back at the level of this
		// node, whose full data is awaited: their patches apply to data
		// this node does not have.
		awaitFull map[string]struct{}

		// needMsg is set to true when a peer node doesn't know localnode current data gen
		// set to false after a hb message is created
		needMsg bool

		// hbStatusChanged says the heartbeat status changed on an event: a
		// heartbeat went stale or alive, or the cluster configuration
		// changed, which the heartbeats start or stop streams on. The status
		// is then republished soon, rather than at the backed off interval.
		hbStatusChanged bool

		labelLocalhost pubsub.Label

		// localTrust is what this node says of its cluster ca in its hb
		// messages, as its listener published it: nil until then.
		localTrust *node.Trust
	}

	// peerRun is the daemon run of a peer, and the update time of its
	// latest hb message of that run.
	peerRun struct {
		id        string
		updatedAt time.Time
	}

	// peerRunCandidate is a run of a peer whose messages are stamped
	// before the latest message of its known run: either messages of a
	// previous run delivered late, or the messages of a new run of a peer
	// whose clock was stepped back. count is the number of its messages
	// received with increasing stamps, seenAt the local time the latest was
	// received.
	peerRunCandidate struct {
		id        string
		updatedAt time.Time
		count     int
		seenAt    time.Time
	}

	eventQueue map[string][]event.Event

	// remoteInfo struct holds information about remote node used to publish diff on full message received
	remoteInfo struct {
		collectorUpdated  time.Time
		daemondataUpdated time.Time
		dnsUpdated        time.Time
		listenerUpdated   time.Time
		runnerImon        time.Time
		scheduler         time.Time

		nmonUpdated       time.Time
		nodeStats         node.Stats
		nodeStatus        node.Status
		nodeConfig        node.Config
		imonUpdated       map[string]time.Time
		instConfigUpdated map[string]time.Time
		instStatusUpdated map[string]time.Time
		poolStatusUpdated map[string]time.Time
	}

	errC chan<- error
)

var (
	cmdDurationWarn = time.Second

	// propagationInterval is the minimum interval of:
	// - commit clusterData ops (update event queue, send local events to event.Event subscribers)
	// - pub applied changes from peers
	// - queueNewHbMsg (hb message type change, push msg to hb send queue)
	propagationInterval = 250 * time.Millisecond

	countRoutineInterval = 1 * time.Second

	ErrDrained = errors.New("drained command")

	labelFromPeer = pubsub.Label{"from", "peer"}

	onReceiveQueueOperationTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "opensvc_daemondata_receive_queue_operation_total",
			Help: "The total number of daemondata on receive queue operations",
		},
		[]string{"operation"})
)

func PropagationInterval() time.Duration {
	return propagationInterval
}

// run function loop on external events (op, hb) to updates data
// and queue hb message for hb sender
//
// the loop does following action in order
//
//			 1- on propagate ticker:
//			   commitPendingOps
//			   pubPeerDataChanges
//			   update sub hb stat on adaptive ticker (from 250ms to 25s)
//			   queueNewHbMsg when hb message is needed
//
//			 2- read hbrx message from queue -> onReceiveHbMsg
//			    apply ping
//			    or apply full
//			    or apply patch
//
//			3- process daemondata op commands from <-cmdC (chan <- caller)
//
//	       err := caller.call(ctx, d)
//	       caller.SetError(err)
//
//	     Note: client functions that send op caller to cmdC must use buffered
//	           channel to prevent daemondata loop hang during
//	           <client> <-channel-> <daemondata op processing>
//
//		During drain clusterData op commands (not yet processed by cmdC loop) will receive ErrDrained.
//	 => exposed caller clients can read the error channel to know if op commands succeed, failed or drained
//
//	 caller examples:
//
//	     type opGetX struct {
//	         errC
//	         resultC chan<- X
//	     }
//
//	     type opDoX struct {
//	         errC    // chan <- error
//	     }
//
//	     func (o opGetX) call(ctx context.Context, d *data) error {
//	         //
//	         return err
//	     }
//
//	    // client function
//	     func (t T) DoX() error {
//	          eC := make(chan err, 1)
//	          t.cmdC <- opDoX{errC: eC}
//	          return <- eC
//	     }
//
//	     // client function
//	     func (t T) GetX(...) X {
//	        eC := make(chan err, 1) // buffered channel to prevent hang
//	        resC := make(chan X, 1) // buffered channel to prevent hang
//	        t.cmdC <- opGetX{errC: eC, resultC: resC}
//	        if <-eC != nil {
//	            return X{}
//	        }
//	        // err is nil, we can read on resC
//	        return <- resC
//	     }
//
//	     // client function
//	     func (t T) GetXError(...) (x X, err error) {
//	        eC := make(chan err, 1) // buffered channel to prevent hang
//	        resC := make(chan X, 1) // buffered channel to prevent hang
//	        t.cmdC <- opGetY{errC: eC, resultC: resC}
//	        err = <- eC
//	        if err != nil {
//	            return
//	        }
//	        // err is nil, we can read on resC
//	        x <- resC
//	        return
//	     }
func (d *data) run(ctx context.Context, cmdC <-chan Caller, hbRecvQ <-chan *hbtype.Msg, drainDuration time.Duration) {
	d.log = plog.NewDefaultLogger().WithPrefix("daemon: data: ").Attr("pkg", "daemon/daemondata")
	d.log.Infof("starting")
	defer d.log.Infof("stopped")
	watchCmd := &durationlog.T{Log: d.log}
	watchDurationCtx, watchDurationCancel := context.WithCancel(context.Background())
	defer watchDurationCancel()
	var beginCmd = make(chan interface{})
	var endCmd = make(chan bool)
	go func() {
		watchCmd.WarnExceeded(watchDurationCtx, beginCmd, endCmd, cmdDurationWarn, "data")
	}()

	propagationTicker := time.NewTicker(propagationInterval)
	defer propagationTicker.Stop()

	subHbRefreshAdaptiveInterval := propagationInterval
	subHbRefreshTicker := time.NewTicker(subHbRefreshAdaptiveInterval)

	defer subHbRefreshTicker.Stop()
	d.msgLocalGen = make(node.Gen)

	countRoutineTicker := time.NewTicker(countRoutineInterval)
	defer countRoutineTicker.Stop()

	doDrain := func() {
		d.log.Tracef("draining")
		defer d.log.Tracef("drained")

		tC := time.After(drainDuration)
		for {
			select {
			case <-hbRecvQ:
				// don't hang hbRecvQ writers
			case c := <-cmdC:
				c.SetError(ErrDrained)
			case <-tC:
				d.log.Tracef("drop clusterData cmds done")
				return
			}
		}
	}
	isCtxDone := func() bool {
		select {
		case <-ctx.Done():
			return true
		default:
			return false
		}
	}
	defer doDrain()
	for {
		select {
		case <-ctx.Done():
			return
		case <-propagationTicker.C:
			needMessage := d.commitPendingOps()
			if isCtxDone() {
				return
			}
			lgens := node.GenData.GetByNode(d.localNode)
			if !needMessage && !gensEqual(d.msgLocalGen, *lgens) {
				needMessage = true
				if isCtxDone() {
					return
				}
				node.GenData.Set(d.localNode, d.msgLocalGen.DeepCopy())
				d.publisher.Pub(&msgbus.NodeStatusGenUpdates{Node: d.localNode, Value: *d.msgLocalGen.DeepCopy()},
					d.labelLocalhost,
				)
			}
			if isCtxDone() {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-subHbRefreshTicker.C:
				d.setDaemonHeartbeat()
				d.log.Tracef("current hb msg mode %d", d.hbMsgPatchLength[d.localNode])
				needMessage = true
				if subHbRefreshAdaptiveInterval < daemonenv.HeartbeatStatusRefreshMaximumInterval {
					subHbRefreshAdaptiveInterval = min(2*subHbRefreshAdaptiveInterval, daemonenv.HeartbeatStatusRefreshMaximumInterval)
					subHbRefreshTicker.Reset(subHbRefreshAdaptiveInterval)
					d.log.Debugf("adapt interval for sub hb stat: %s", subHbRefreshAdaptiveInterval)
				}
				d.hbStatusChanged = false
			default:
			}
			select {
			case <-ctx.Done():
				return
			case <-countRoutineTicker.C:
				d.clusterData.Daemon.Routines = runtime.NumGoroutine()
			default:
			}
			if needMessage || d.needMsg {
				hbMsgType := d.hbMessageType
				if isCtxDone() {
					return
				}
				if err := d.queueNewHbMsg(ctx); err != nil {
					d.log.Errorf("queue hb message: %s %s", err)
				} else {
					d.needMsg = false
					needHbRefresh := false
					if hbMsgType != d.hbMessageType {
						hbMsgType = d.hbMessageType
						needHbRefresh = true
					}
					if needHbRefresh || d.hbStatusChanged {
						if subHbRefreshAdaptiveInterval > 4*propagationInterval {
							subHbRefreshAdaptiveInterval = 4 * propagationInterval
							d.log.Debugf("hb mg type changed, adapt interval for sub hb stat: %s", subHbRefreshAdaptiveInterval)
							subHbRefreshTicker.Reset(subHbRefreshAdaptiveInterval)
						}
						d.hbStatusChanged = false
					}
				}
			}
			propagationTicker.Reset(propagationInterval)
		case msg := <-hbRecvQ:
			if isCtxDone() {
				return
			}
			if _, ok := d.clusterNodes[msg.Nodename]; ok {
				d.onReceiveHbMsg(msg)
			} else {
				d.log.Warnf("drop rx message: %s is not cluster member, cluster nodes: %+v", msg.Nodename, d.clusterNodes)
			}
		case cmd := <-cmdC:
			if c, ok := cmd.(Caller); ok {
				select {
				case <-ctx.Done():
					c.SetError(ctx.Err())
					return
				case beginCmd <- cmd:
				}
				err := c.call(ctx, d)
				c.SetError(err)
				select {
				case <-ctx.Done():
					return
				case endCmd <- true:
				}
			} else {
				d.log.Tracef("%s{...} is not a caller-interface cmd", reflect.TypeOf(cmd))
			}
		case i := <-d.sub.C:
			d.onSubEvent(i)
		}
	}
}

func (c errC) SetError(err error) {
	c <- err
}

func gensEqual(a, b node.Gen) bool {
	if len(a) != len(b) {
		return false
	} else {
		for n, v := range a {
			if b[n] != v {
				return false
			}
		}
	}
	return true
}

// startSubscriptions subscribes to label local node messages that change the cluster data view
// or that must be forwarded to peers
func (d *data) startSubscriptions(ctx context.Context, qs pubsub.QueueSizer) {
	sub := pubsub.SubFromContext(ctx, "daemon.data", qs)
	sub.AddFilter(&msgbus.AuditStart{})
	sub.AddFilter(&msgbus.AuditStop{})

	sub.AddFilter(&msgbus.ClusterConfigUpdated{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.ClusterStatusUpdated{}, d.labelLocalhost)

	sub.AddFilter(&msgbus.DaemonCollectorUpdated{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.DaemonDataUpdated{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.DaemonDnsUpdated{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.DaemonHeartbeatUpdated{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.DaemonListenerCertificateUpdated{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.DaemonListenerUpdated{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.DaemonRunnerImonUpdated{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.DaemonSchedulerUpdated{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.DaemonStatusUpdated{}, d.labelLocalhost)

	sub.AddFilter(&msgbus.HeartbeatAlive{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.HeartbeatRotateError{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.HeartbeatRotateSuccess{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.HeartbeatSecretUpdated{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.HeartbeatStale{}, d.labelLocalhost)

	sub.AddFilter(&msgbus.ClusterDataSnapshotRequest{})

	sub.AddFilter(&msgbus.InstanceActionPending{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.InstanceActionSent{}, d.labelLocalhost)

	sub.AddFilter(&msgbus.InstanceConfigDeleted{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.InstanceConfigFor{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.InstanceConfigUpdated{}, d.labelLocalhost)

	sub.AddFilter(&msgbus.InstanceMonitorDeleted{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.InstanceMonitorUpdated{}, d.labelLocalhost)

	sub.AddFilter(&msgbus.InstanceResourceInfoUpdated{}, d.labelLocalhost)

	sub.AddFilter(&msgbus.InstanceStatusUpdated{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.InstanceStatusDeleted{}, d.labelLocalhost)

	sub.AddFilter(&msgbus.NodeConfigUpdated{}, d.labelLocalhost)

	sub.AddFilter(&msgbus.NodeMonitorDeleted{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.NodeMonitorUpdated{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.NodeOsPathsUpdated{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.NodeStatsUpdated{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.NodeStatusUpdated{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.NodeLabelsUpdated{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.NodeTrustUpdated{}, d.labelLocalhost)

	// need forward to peers
	sub.AddFilter(&msgbus.ObjectCreated{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.ObjectStatusDeleted{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.ObjectOrchestrationAccepted{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.ObjectOrchestrationEnd{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.ObjectOrchestrationRefused{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.ObjectStatusUpdated{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.NodeNetworkStatusDeleted{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.NodeNetworkStatusUpdated{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.NodePoolStatusDeleted{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.NodePoolStatusUpdated{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.NodeTombstoneDeleted{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.NodeTombstoneUpdated{}, d.labelLocalhost)

	sub.AddFilter(&msgbus.EnterOverloadPeriod{}, d.labelLocalhost)
	sub.AddFilter(&msgbus.LeaveOverloadPeriod{}, d.labelLocalhost)

	sub.Start()
	d.sub = sub
}

func marshalEventData(v any) json.RawMessage {
	var b json.RawMessage
	b, _ = json.Marshal(v)
	return b
}

func (d *data) forwardEvent(i event.Kinder) {
	eventID++
	d.pendingEvs = append(d.pendingEvs, event.Event{
		Kind: i.Kind(),
		ID:   eventID,
		At:   time.Now(),
		Data: marshalEventData(i),
	})
}

// localEventMustBeForwarded returns true when local event i must be forwarded to peers
func localEventMustBeForwarded(i interface{}) bool {
	switch i.(type) {
	// daemon...
	case *msgbus.DaemonCollectorUpdated:
	case *msgbus.DaemonDataUpdated:
	case *msgbus.DaemonDnsUpdated:
	case *msgbus.DaemonHeartbeatUpdated:
	case *msgbus.DaemonListenerCertificateUpdated:
	case *msgbus.DaemonListenerUpdated:
	case *msgbus.DaemonRunnerImonUpdated:
	case *msgbus.DaemonSchedulerUpdated:
	case *msgbus.DaemonStatusUpdated:

	// instances...
	case *msgbus.InstanceActionPending:
	case *msgbus.InstanceActionSent:
	case *msgbus.InstanceConfigDeleted:
	case *msgbus.InstanceConfigFor:
	case *msgbus.InstanceConfigUpdated:
	case *msgbus.InstanceMonitorDeleted:
	case *msgbus.InstanceMonitorUpdated:
	case *msgbus.InstanceResourceInfoUpdated:
	case *msgbus.InstanceStatusUpdated:
	case *msgbus.InstanceStatusDeleted:

	// heartbeat
	case *msgbus.HeartbeatRotateError:
	case *msgbus.HeartbeatRotateSuccess:
	case *msgbus.HeartbeatSecretUpdated:

	// node...
	case *msgbus.NodeConfigUpdated:
	case *msgbus.NodeMonitorDeleted:
	case *msgbus.NodeMonitorUpdated:
	case *msgbus.NodeOsPathsUpdated:
	case *msgbus.NodeStatsUpdated:
	case *msgbus.NodeStatusUpdated:
	case *msgbus.NodeLabelsUpdated:

	// object...
	case *msgbus.ObjectCreated:
	case *msgbus.ObjectOrchestrationAccepted:
	case *msgbus.ObjectOrchestrationEnd:
	case *msgbus.ObjectOrchestrationRefused:
	case *msgbus.ObjectStatusDeleted:

	// network...
	case *msgbus.NodeNetworkStatusDeleted:
	case *msgbus.NodeNetworkStatusUpdated:

	// pool...
	case *msgbus.NodePoolStatusDeleted:
	case *msgbus.NodePoolStatusUpdated:

	// tombstone...
	case *msgbus.NodeTombstoneDeleted:
	case *msgbus.NodeTombstoneUpdated:

	// overload
	case *msgbus.EnterOverloadPeriod:
	case *msgbus.LeaveOverloadPeriod:
	default:
		return false
	}
	return true
}

func (d *data) updateClusterNodes(added, removed []string) {
	for _, s := range added {
		d.clusterNodes[s] = struct{}{}
	}
	for _, s := range removed {
		delete(d.clusterNodes, s)
	}
}

// onSubEvent is called on events emitted from localhost (has label node=localhost).
// It forwards events to peer (if localEventMustBeForwarded)
//
// when the event is ClusterConfigUpdated: d.clusterNodes is refreshed,
// and d.dropPeer is called for NodesRemoved
//
// finally event is applied to d.clusterData
func (d *data) onSubEvent(i interface{}) {
	if localEventMustBeForwarded(i) {
		if k, ok := i.(event.Kinder); ok {
			d.forwardEvent(k)
		}
	}

	switch c := i.(type) {
	case *msgbus.AuditStart:
		d.log.HandleAuditStart(c.Q, c.Subsystems, "daemondata")
	case *msgbus.AuditStop:
		d.log.HandleAuditStop(c.Q, c.Subsystems, "daemondata")
	case *msgbus.ClusterConfigUpdated:
		ev := i.(*msgbus.ClusterConfigUpdated)
		d.updateClusterNodes(ev.NodesAdded, ev.NodesRemoved)
		for _, s := range ev.NodesRemoved {
			d.log.Infof("removed cluster node => drop peer node %s data", s)
			d.dropPeer(s)
		}
		// A hb section added or removed starts or stops its streams,
		// which the heartbeat status lists.
		d.hbStatusChanged = true
	case *msgbus.HeartbeatStale, *msgbus.HeartbeatAlive:
		d.hbStatusChanged = true
	case *msgbus.NodeTrustUpdated:
		d.onLocalTrustUpdated(c)
	case *msgbus.ClusterDataSnapshotRequest:
		select {
		case c.ReplyC <- d.clusterData.DeepCopy():
		default:
			// the requester gave up, or was answered already
		}
	}

	if msg, ok := i.(pubsub.Messager); ok {
		d.clusterData.ApplyMessage(msg)
	}
}
