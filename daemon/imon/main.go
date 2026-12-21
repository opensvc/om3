// Package imon is responsible for of local instance state
//
//	It provides the cluster data:
//		["cluster", "node", <localhost>, "services", "status", <instance>, "monitor"]
//		["cluster", "node", <localhost>, "services", "imon", <instance>]
//
//	imon are created by the local instcfg, with parent context instcfg context.
//	instcfg done => imon done
//
//	worker watches on local instance status updates to clear reached status
//		=> unsetStatusWhenReached
//		=> orchestrate
//		=> pub new state if change
//
//	worker watches on remote instance imon updates converge global expects
//		=> convergeGlobalExpectFromRemote
//		=> orchestrate
//		=> pub new state if change
package imon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"golang.org/x/time/rate"

	"github.com/opensvc/om3/v3/daemon/daemonctx"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/priority"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/core/tombstone"
	"github.com/opensvc/om3/v3/daemon/daemondata"
	"github.com/opensvc/om3/v3/daemon/daemonenv"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/bootid"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/pubsub"
	"github.com/opensvc/om3/v3/util/xsession"
)

type (
	Manager struct {
		state         instance.Monitor
		previousState instance.Monitor

		path    naming.Path
		id      string
		ctx     context.Context
		cancel  context.CancelFunc
		cmdC    chan any
		databus *daemondata.T
		log     *plog.Logger

		// logBase is log without an orchestration_id attribute, so entering
		// and leaving an orchestration swaps the attribute instead of
		// appending another one. zerolog contexts only grow.
		logBase *plog.Logger

		pendingCtx    context.Context
		pendingCancel context.CancelFunc

		// instConfig is the instance config value for path, it is updated on
		// ObjectStatusUpdated for path events where srcEvent is InstanceConfigUpdated.
		instConfig instance.Config

		// volumeSeen holds the vol objects the volume resources of the
		// local instance use, whose local instance status updates are
		// subscribed to, with what was last seen of them.
		volumeSeen map[naming.Path]string

		// affinitySubscribed holds the objects the affinities name, whose
		// instance status updates are subscribed to, and affinityAvail the
		// last avail status of their instances, by path@node.
		affinitySubscribed map[naming.Path]struct{}
		affinityAvail      map[string]status.T

		// instStatus is the instance status value for path, it is updated on
		// ObjectStatusUpdated for path events where srcEvent is InstanceStatusDeleted
		// or InstanceStatusUpdated.
		instStatus map[string]instance.Status

		files *filesManager

		// instMonitor tracks instance.Monitor for path on other nodes, iit is updated on
		// ObjectStatusUpdated for path events where srcEvent is InstanceMonitorDeleted
		// or InstanceMonitorUpdated from other nodes.
		instMonitor map[string]instance.Monitor

		// seenCarrying is the orchestration id the monitor of each peer
		// was last seen carrying, see recordTombstone.
		seenCarrying map[string]uuid.UUID

		// seenDone is the last orchestration id the monitor of each peer
		// was seen done with: a peer clears its monitor once every node
		// is done, maybe before this node, the one accepting the
		// orchestration, makes its verdict, and the cleared monitor of
		// a peer ignored since then is held as is.
		seenDone map[string]uuid.UUID

		// killers are the tombstone records killing the local config,
		// see refreshTombstones.
		killers []tombstone.Killer

		// adoptedTombstone is the id of the tombstone the monitor took
		// the orchestration of, see adoptTombstone.
		adoptedTombstone string

		// evictReason is the StateReason of the instance the monitor
		// action switch stops, set once the stop lands it in the evicted
		// state.
		evictReason string

		// carried are the orchestrations the instance carried since the
		// monitor started: a tombstone of one is never adopted, as of a
		// purge failed and aborted, the abort another orchestration, see
		// adoptTombstone.
		carried map[uuid.UUID]bool

		// awayStatus is the last instance status of the peers deleted
		// while their node was away, see noteAwayStatus.
		awayStatus map[string]instance.Status

		// tombstoneStopped is the id of the tombstone the instance was
		// flagged stopped for, see applyTombstoneIssue.
		tombstoneStopped string

		nodeMonitor map[string]node.Monitor
		nodeStats   map[string]node.Stats
		nodeStatus  map[string]node.Status

		// ignoredPeers holds the peers this node ignores the data of, for
		// being of another data format level: their instance data is the
		// last applied, frozen.
		ignoredPeers map[string]bool

		readyDuration time.Duration
		scopeNodes    []string

		objStatus object.Status

		cancelReady context.CancelFunc
		localhost   string
		change      bool

		// outdatedTimer fires when the local instance status goes
		// outdated with no event to tell, and outdatedRefreshedAt is
		// when it last asked a refresh.
		outdatedTimer       *time.Timer
		outdatedRefreshedAt time.Time

		// eventRefreshTimer fires the refresh of the local instance status
		// the events it depends on asked for, and eventRefreshScheduled
		// says it is armed. It is not the outdated timer, which every local
		// status update arms again or stops, and would drop it.
		eventRefreshTimer     *time.Timer
		eventRefreshScheduled bool

		// eventRefreshDeferred says a refresh the events asked for was
		// refused, an action running on an instance, to be replayed once
		// no instance runs one: see replayDeferredEventRefresh.
		eventRefreshDeferred bool

		// leaderWaited is the leader of a provision the local instance
		// waits for, as it was when it began to: see hasLeaderProvisioned.
		leaderWaited leaderWaited

		// waitSyncsTimer fires when a stop has waited long enough for
		// the syncs running, waiting since waitSyncsSince.
		waitSyncsTimer *time.Timer
		waitSyncsSince time.Time

		// stopRefusedForSyncs says the last stop failure is a stop
		// refused, the syncs running past the wait: nothing stopped.
		stopRefusedForSyncs bool

		// waitDestinationTimer fires when a switch source has waited long
		// enough for the destination to be ready to start, waiting since
		// waitDestinationSince.
		waitDestinationTimer *time.Timer
		waitDestinationSince time.Time

		// waitFilesTimer fires when the destination of a placement has
		// waited long enough for the resource files of the source it takes
		// over from, waiting since waitFilesSince.
		waitFilesTimer *time.Timer
		waitFilesSince time.Time

		// waitVolumesTimer fires when a follower has waited long enough
		// for the configuration of the vol objects the leader made, as
		// waitVolumes says since when, for which orchestration.
		waitVolumesTimer *time.Timer
		waitVolumes      struct {
			since           time.Time
			orchestrationID uuid.UUID
		}

		// waitAffinityTimer fires when an orchestration starting the
		// object has waited waitAffinityGrace, since waitAffinitySince,
		// for an object the hard affinities name to show it comes up.
		// waitAffinityFailedID is the orchestration such a wait failed.
		waitAffinityTimer    *time.Timer
		waitAffinitySince    time.Time
		waitAffinityFailedID uuid.UUID

		// placedStatusTimer fires when a placement wait reaches
		// placedStatusGrace. Two waits use it:
		//   - placedStopWait: the source waits for its instance status
		//     to say stopped, before it says done;
		//   - placedGiveUpWait: the destination waits for the status of
		//     the source, before it ends the placement failed.
		placedStatusTimer *time.Timer
		placedStopWait    placedStatusWait
		placedGiveUpWait  placedStatusWait

		// orchestrationEnding is the end of the orchestration this node
		// accepted, held back from orchestrationEndingSince until every
		// peer cleared the orchestration: the requester waiting for the
		// end then finds every node ready for its next request.
		orchestrationEnding      *msgbus.ObjectOrchestrationEnd
		orchestrationEndingSince time.Time

		// heldRequest is a request for a new orchestration received from
		// heldRequestSince while the orchestration of this monitor is done
		// here and not cleared yet, as its peers are not seen done: it is
		// taken on once the orchestration clears, or refused as already
		// in progress after heldRequestTimeout.
		heldRequest      *msgbus.SetInstanceMonitor
		heldRequestSince time.Time

		// orchestrationClearTimer bounds the waits of orchestrationEnding
		// and heldRequest.
		orchestrationClearTimer *time.Timer

		// globalExpectSeenAt is the time of the local clock this monitor
		// set or adopted its global expect at: the stamp of the global
		// expect orders the requests, and may be of the clock of a peer.
		globalExpectSeenAt time.Time

		// fetchHoldTimer fires when the orchestration has held its actions
		// for the resource files fetch and ingest long enough.
		fetchHoldTimer *time.Timer

		// unprovisionStatusAskedFor is the end of the unprovision a status
		// refresh was asked for, the status of the instance read
		// provisioned after it succeeded: asked once.
		unprovisionStatusAskedFor time.Time

		// restartStatusAskedFor is the end of the failed action of a
		// restart a status refresh was asked for, the status held being
		// from before it: asked once.
		restartStatusAskedFor time.Time

		// statusQueued is true when a background status is running
		// TODO: need review
		statusQueued atomic.Bool

		// peerDrop stores which node needs a stonith before starting the local instance, if any
		peerDrop   string
		peerDropAt time.Time

		// needStatusQ is the status refresh pending request queue. A buffered
		// channel with 1 slot (If a status refresh is triggered twice (or more) before
		// the previous one starts, the extra status refresh is skipped). This happen
		// on sequential InstanceConfigUpdated events.
		needStatusQ chan priority.T

		// priors is the list of peer instance nodenames that need restarting before we can restart locally
		priors []string

		// restartStandbyOnly says the forced restart running found the
		// local instance stdby up, its standby resources the only ones
		// up: its start is a start of these, the instance left as it was
		// found. The avail after the shutdown does not tell, stdby down
		// either way.
		restartStandbyOnly bool

		sub *pubsub.Subscription

		publisher pubsub.Publisher

		// waitConvergedOrchestrationMsg is a map indexed by nodename to latest waitConvergedOrchestrationMsg.
		// It is used while we are waiting for orchestration reached
		waitConvergedOrchestrationMsg map[string]string

		// waitPeersStartingMsg is the last message logged waiting for
		// the instance monitors of peers starting.
		waitPeersStartingMsg string

		// waitLocalStatusMsg is the last message logged waiting for a
		// status of the local instance computed from its configuration.
		waitLocalStatusMsg string

		// servedAt is the local time this node served the config of the
		// object to each peer, as one installing it, its instance coming.
		servedAt map[string]time.Time

		// orchestrationPending represents the ObjectOrchestrationEnd event for the
		// orchestration that has been accepted
		// It will be used to notify the end of orchestration
		orchestrationPending *msgbus.ObjectOrchestrationEnd

		// orchestrationAborted represents the ObjectOrchestrationEnd event for
		// an orchestration process that was prematurely aborted.
		orchestrationAborted *msgbus.ObjectOrchestrationEnd

		// idleAfterOrchestration has the instance go back to idle, its
		// monitoring on, when the orchestration ends: a failed state kept
		// until then says the orchestration failed.
		idleAfterOrchestration bool

		// deleteTried says the monitor ran the delete of the delete
		// orchestration deleteTriedID: a delete failed is its failure,
		// which ends it, and not the one of an orchestration before,
		// see deletedFromDeleteFailed.
		deleteTried   bool
		deleteTriedID uuid.UUID

		// purgeTried says the monitor acted for the purge orchestration
		// purgeTriedID: a purge failed is its failure, which ends it,
		// see purgedFromFailed.
		purgeTried   bool
		purgeTriedID uuid.UUID

		// deletedAgain says the instance was deleted a second time, its
		// config file back after the first delete of the orchestration
		// deletedAgainID, see deletedFromDeleted.
		deletedAgain   bool
		deletedAgainID uuid.UUID

		// endWithDeletion holds the end of the orchestration back until the
		// instance monitor is deleted, as a purge that deleted the instance
		// asks, see purgedFromDeleted.
		endWithDeletion bool

		drainDuration time.Duration

		updateLimiter *rate.Limiter

		labelLocalhost pubsub.Label
		labelPath      pubsub.Label
		pubLabels      []pubsub.Label

		// delayDuration is the minimum duration between two imon orchestrate,
		// update.
		delayDuration time.Duration

		// delayOrchestrateEnabled a delayed orchestration has been asked
		// and will be run on next delayTimer hit.
		delayOrchestrateEnabled bool

		// delayPreUpdateEnabled a delayed pre update has been asked
		// and will be run on next delayTimer hit.
		delayPreUpdateEnabled bool

		// delayUpdateEnabled a delayed update has been asked
		// and will be run on next delayTimer hit.
		delayUpdateEnabled bool

		// delayTimer it the timer for the next delay task run:
		// onDelayTimer()
		delayTimer *time.Timer

		// delayTimerEnabled is true when the delay timer is already armed.
		// It is used during enableDelayTimer():
		// When false the delay timer is reset with delayDuration
		delayTimerEnabled bool

		// initialMonitorAction specifies the initial (stage 0) monitor action
		// for monitoring as defined by the MonitorAction type.
		// Its Value is created/refreshed during func initResourceMonitor.
		initialMonitorAction instance.MonitorAction

		// shutdownID is the id of the daemon shutdown that last asked
		// the local expect shutdown, and localExpectBeforeShutdown the
		// local expect left for it, which the revert of this shutdown
		// gives back. Both are kept here, not read from the monitor
		// published by the requester: published with a delay, it may
		// be the one from before a change the shutdown was asked after.
		shutdownID                uuid.UUID
		localExpectBeforeShutdown instance.MonitorLocalExpect

		// shutdownFromBusy says the daemon shutdown was asked while the
		// instance was not idle, as during an action or at its end: the
		// instance status held may be the one from before the action,
		// and does not say the instance is shut down.
		shutdownFromBusy bool

		// reporters counts, by session, the reports of the state of the
		// action running by commands whose process may still run, nil
		// when the state is not one a command reported running: the
		// end of the process of the last one, without a report of the
		// end of the action, ends the action. Several commands may
		// run the same action at once, as two freeze, which take no
		// action lock, or two start with --nolock, and two of them may
		// share a session, exported by a script: the end of one says
		// nothing of the others. The session id of the monitor
		// published does not say it: it outlives the failure a command
		// reported, and a clear, so it may be the one of a command
		// that ran before the action the monitor runs.
		reporters map[xsession.ID]int

		// monitorSwitchPaused says a monitor action switch was held for
		// the pause of the orchestration, to plan again once it is over.
		monitorSwitchPaused bool

		// standbyResourceOrchestrate is the orchestrationResource for standby resources
		standbyResourceOrchestrate orchestrationResource

		// standbyResourceOrchestrate is the orchestrationResource for regular resources
		regularResourceOrchestrate orchestrationResource

		// isPeerFrozenMerged remembers we already mirrored locally a peer instance freeze
		// that happened during this daemon last blackout (crash time => rejoin).
		// i.e. this boolean shortcuts the t.mergePeerFrozen func.
		isPeerFrozenMerged bool

		// isPeerStoppedMerged remembers we already mirrored locally a peer
		// instance stopped flag raised while this daemon was down, the way
		// isPeerFrozenMerged does for the frozen flag.
		isPeerStoppedMerged bool

		// isBootStartPending says this daemon start follows a node boot, and
		// that the start an orchestrate=start object is due has not been
		// decided yet.
		//
		// That decision is what orchestrate=start is: the object is started
		// when its node comes up, and never moved afterwards. The decision is
		// taken once, on a view of the object complete enough to know whether
		// it already runs elsewhere, and the window closes with it, so a peer
		// instance going down hours later is not a reason to start here.
		isBootStartPending bool

		// bootStartWaitSince is when the boot start decision began
		// waiting for a peer instance to end what it was doing, zero when
		// it is not waiting.
		bootStartWaitSince time.Time
	}

	// cmdOrchestrate can be used from post action go routines
	cmdOrchestrate struct {
		state    instance.MonitorState
		newState instance.MonitorState
	}

	// cmdResourceRestart is a structure representing a command to restart resources.
	// It can be used from imon goroutines to schedule a future resource restart
	// handled during imon main loop.
	// rids is a slice of resource IDs to restart.
	// standby indicates whether the resources should restart in standby mode.
	cmdResourceRestart struct {
		rids    []string
		standby bool
	}

	cmdFetchDone struct {
		Files ridFiles
	}

	// cmdStatusDone says a status evaluation the status runner ran is over.
	cmdStatusDone struct{}

	Factory struct {
		DrainDuration time.Duration
		SubQS         pubsub.QueueSizer
		DelayDuration time.Duration

		// Workers, when set, counts the workers of the monitors started,
		// each done when its worker returns: a test waits on it after
		// cancelling the daemon, before the next one resets the paths and
		// the data the workers read. The daemon leaves it nil.
		Workers *sync.WaitGroup
	}
)

// Start creates a new imon and starts worker goroutine to manage local instance monitor
func (f Factory) Start(parent context.Context, p naming.Path, nodes []string) error {
	return start(parent, f.SubQS, p, nodes, f.DelayDuration, f.DrainDuration, f.Workers)
}

var (
	// defaultReadyDuration is pickup from daemonenv.ReadyDuration. It should not be
	// changed without verify possible impacts on cluster split detection.
	defaultReadyDuration = daemonenv.ReadyDuration

	// updateRate is the limit rate for imon publish updates per second
	// when orchestration loop occur on an object, too many events/commands may block
	// databus or event bus. We must prevent such situations
	// TODO: no longer used, replaced by delayTimer
	updateRate rate.Limit = 25
)

// start launch goroutine imon worker for a local instance state
func start(parent context.Context, qs pubsub.QueueSizer, p naming.Path, nodes []string, delayDuration, drainDuration time.Duration, workers *sync.WaitGroup) error {
	ctx, cancel := context.WithCancel(parent)
	id := p.String()

	previousState := instance.Monitor{
		LocalExpect:    instance.MonitorLocalExpectNone,
		GlobalExpect:   instance.MonitorGlobalExpectNone,
		State:          instance.MonitorStateIdle,
		Resources:      make(instance.ResourceMonitors, 0),
		Children:       make(map[string]status.T),
		Parents:        make(map[string]status.T),
		StateUpdatedAt: time.Now(),
	}
	state := previousState
	databus := daemondata.FromContext(ctx)

	localhost := hostname.Hostname()
	t := &Manager{
		state:         state,
		previousState: previousState,
		path:          p,
		id:            id,
		ctx:           ctx,
		cancel:        cancel,
		cmdC:          make(chan any),
		databus:       databus,
		publisher:     pubsub.PubFromContext(ctx),
		files:         newFilesManager(),
		instStatus:    make(map[string]instance.Status),
		instMonitor:   make(map[string]instance.Monitor),
		seenCarrying:  make(map[string]uuid.UUID),
		nodeMonitor:   make(map[string]node.Monitor),
		nodeStats:     make(map[string]node.Stats),
		nodeStatus:    make(map[string]node.Status),
		ignoredPeers:  make(map[string]bool),
		priors:        make([]string, 0),
		localhost:     localhost,
		scopeNodes:    nodes,
		change:        true,
		readyDuration: defaultReadyDuration,

		waitConvergedOrchestrationMsg: make(map[string]string),

		drainDuration: drainDuration,

		updateLimiter: rate.NewLimiter(updateRate, int(updateRate)),
		delayDuration: delayDuration,

		labelLocalhost: pubsub.Label{"node", localhost},
		labelPath:      pubsub.Label{"path", id},
		pubLabels: []pubsub.Label{
			{"namespace", p.Namespace},
			{"path", id},
			{"node", localhost},
		},

		needStatusQ: make(chan priority.T, 1),
	}

	t.logBase = naming.LogWithPath(plog.NewDefaultLogger(), t.path).
		Attr("pkg", "daemon/imon").
		WithPrefix(fmt.Sprintf("daemon: imon: %s: ", t.path.String()))
	t.logSetOrchestrationID(uuid.Nil)
	t.regularResourceOrchestrate.log = t.log.AddPrefix("regular resource: ")
	t.standbyResourceOrchestrate.log = t.log.AddPrefix("standby resource: ")

	t.startSubscriptions(qs)

	if workers != nil {
		workers.Add(1)
	}
	go func() {
		if workers != nil {
			defer workers.Done()
		}
		t.worker(nodes)
	}()

	return nil
}

// logSetOrchestrationID names in the logs the orchestration this instance
// monitor is running, and names none when it is running none: an id of
// zeroes would match nothing a client can ask for, and every entry of every
// idle monitor would carry it. It remembers the orchestration as one the
// instance carried, see adoptTombstone.
func (t *Manager) logSetOrchestrationID(i uuid.UUID) {
	if i == uuid.Nil {
		t.log = t.logBase
		return
	}
	if t.carried == nil {
		t.carried = make(map[uuid.UUID]bool)
	}
	t.carried[i] = true
	t.log = t.logBase.Attr("orchestration_id", i.String())
}

func (t *Manager) startSubscriptions(qs pubsub.QueueSizer) {
	sub := pubsub.SubFromContext(t.ctx, "daemon.imon "+t.id, qs)
	// One operation of the bus for all the filters: see pubsub.Subscription.AddFilters.
	var filters pubsub.Filters
	filters.Add(&msgbus.AuditStart{})
	filters.Add(&msgbus.AuditStop{})
	filters.Add(&msgbus.ForgetPeer{})
	filters.Add(&msgbus.HeartbeatPeerCompatUpdated{})
	filters.Add(&msgbus.NodeConfigUpdated{}, t.labelLocalhost)
	filters.Add(&msgbus.NodeMonitorUpdated{})
	filters.Add(&msgbus.NodeRejoin{}, t.labelLocalhost)
	filters.Add(&msgbus.NodeStatusUpdated{})
	filters.Add(&msgbus.NodeStatsUpdated{})
	filters.Add(&msgbus.ObjectStatusUpdated{}, t.labelPath)
	filters.Add(&msgbus.ProgressInstanceMonitor{}, t.labelPath)
	filters.Add(&msgbus.SetInstanceMonitor{}, t.labelPath)
	filters.Add(&msgbus.InstanceConfigServed{}, t.labelPath, t.labelLocalhost)
	filters.Add(&msgbus.NetIPAddrAdded{}, t.labelLocalhost)
	filters.Add(&msgbus.NetIPAddrDeleted{}, t.labelLocalhost)
	filters.Add(&msgbus.FSMounted{}, t.labelLocalhost)
	filters.Add(&msgbus.FSUmounted{}, t.labelLocalhost)
	filters.Add(&msgbus.FSRemounted{}, t.labelLocalhost)
	filters.Add(&msgbus.DrbdResourceUpdated{}, t.labelLocalhost)
	filters.Add(&msgbus.VirtDomainUpdated{}, t.labelLocalhost)
	filters.Add(&msgbus.ContainerUpdated{}, t.labelLocalhost)
	filters.Add(&msgbus.ImagePrefetchUpdated{}, t.labelLocalhost)
	filters.Add(&msgbus.MdArrayUpdated{}, t.labelLocalhost)
	filters.Add(&msgbus.InstanceStateFileUpdated{}, t.labelPath, t.labelLocalhost)
	// A peer lost: its instance writes the data of the object no more.
	filters.Add(&msgbus.InstanceStatusDeleted{}, t.labelPath)
	// A tombstone killing the local config hands the instance its
	// delete, or blocks it.
	filters.Add(&msgbus.NodeTombstoneUpdated{}, t.labelPath)
	filters.Add(&msgbus.NodeTombstoneDeleted{}, t.labelPath)
	sub.AddFilters(filters)
	sub.Start()
	t.sub = sub
}

// worker watch for local imon updates
func (t *Manager) worker(initialNodes []string) {
	t.attachActiveAuditIfAny()
	defer t.log.Tracef("worker stopped")

	// runStatus and requestStatusRefresh will need instance config Priority
	if iConfig := instance.ConfigData.GetByPathAndNode(t.path, t.localhost); iConfig != nil {
		t.instConfig = *iConfig
		t.scopeNodes = append([]string{}, t.instConfig.Scope...)
	} else {
		t.log.Infof("return on empty instance config")
		return
	}

	// Initiate a CRM status refresh first, this will update our instance status cache
	// as soon as possible.
	// runStatus => publish instance status update
	//   => data update (so available from next GetInstanceStatus)
	//   => omon update with srcEvent: instance status update (we watch omon updates)
	if err := t.runStatus(t.instConfig.Priority); err != nil {
		t.log.Errorf("error during initial crm status: %s", err)
	}

	t.statusRunner()

	if t.bootAble() {
		t.ensureBooted()
	}

	// Populate caches (published messages before subscription startup are lost)
	for _, v := range node.StatusData.GetAll() {
		t.nodeStatus[v.Node] = *v.Value
	}
	for _, v := range node.CompatData.GetAll() {
		if v.Value.IsIgnored {
			t.ignoredPeers[v.Node] = true
		}
	}
	for _, v := range node.StatsData.GetAll() {
		t.nodeStats[v.Node] = *v.Value
	}
	for _, v := range node.MonitorData.GetAll() {
		t.nodeMonitor[v.Node] = *v.Value
	}
	for n, v := range instance.MonitorData.GetByPath(t.path) {
		if n == t.localhost {
			// skip localhost, t.instMonitor tracks t.path instance monitor of peers
			continue
		}
		t.instMonitor[n] = *v
		t.noteCarrying(n, *v)
	}
	for n, v := range instance.StatusData.GetByPath(t.path) {
		t.instStatus[n] = *v
	}
	// After the statuses: whether the instance is flagged stopped depends
	// on whether it is up.
	if !t.instConfig.UpdatedAt.IsZero() {
		t.killers = tombstone.Data.KilledBy(t.path.String(), t.instConfig.UpdatedAt)
	}
	t.applyTombstoneIssue()
	// A peer up under an orchestration as the worker starts is the source
	// of the placement it does, as recordFilesSource would have recorded it
	// on the events published before the subscription.
	for n := range t.instMonitor {
		t.recordFilesSource(n)
	}

	// force retrieval of possible lost global expectation from the peer
	// instance monitor cache.
	// This is usually checked on InstanceMonitorUpdated, but
	// perhaps such events have been published before the subscription is running.
	t.convergeGlobalExpectFromRemote()

	t.delayTimer = time.NewTimer(time.Second)
	if !t.delayTimer.Stop() {
		<-t.delayTimer.C
	}
	t.outdatedTimer = time.NewTimer(time.Hour)
	t.outdatedTimer.Stop()
	t.eventRefreshTimer = time.NewTimer(time.Hour)
	t.eventRefreshTimer.Stop()
	t.waitSyncsTimer = time.NewTimer(time.Hour)
	t.waitSyncsTimer.Stop()
	t.waitDestinationTimer = time.NewTimer(time.Hour)
	t.waitDestinationTimer.Stop()
	t.waitFilesTimer = time.NewTimer(time.Hour)
	t.waitFilesTimer.Stop()
	t.waitVolumesTimer = time.NewTimer(time.Hour)
	t.waitVolumesTimer.Stop()
	t.waitAffinityTimer = time.NewTimer(time.Hour)
	t.waitAffinityTimer.Stop()
	t.placedStatusTimer = time.NewTimer(time.Hour)
	t.placedStatusTimer.Stop()
	t.orchestrationClearTimer = time.NewTimer(time.Hour)
	t.orchestrationClearTimer.Stop()
	t.fetchHoldTimer = time.NewTimer(time.Hour)
	t.fetchHoldTimer.Stop()

	t.mergePeerFrozen()
	t.initRelationAvailStatus()
	t.affinitySubscribed = make(map[naming.Path]struct{})
	t.affinityAvail = make(map[string]status.T)
	t.janitorAffinities()
	t.janitorVolumes()
	// The write records of the peers follow their statuses from the start,
	// a peer back writing while this monitor was down included.
	for node, instStatus := range t.instStatus {
		if node != t.localhost {
			t.onPeerWrites(node, instStatus)
		}
	}
	t.initResourceMonitor()
	t.initLocalResourceFiles()
	t.updateIsLeader()
	t.updateIfChange()

	defer func() {
		go func() {
			err := t.sub.Stop()
			if err != nil && !errors.Is(err, context.Canceled) {
				t.log.Errorf("subscription stop: %s", err)
			}
		}()
		instance.StatusData.Unset(t.path, t.localhost)
		t.publisher.Pub(&msgbus.InstanceStatusDeleted{Path: t.path, Node: t.localhost}, t.pubLabels...)
		instance.MonitorData.Unset(t.path, t.localhost)

		// a last chance to publish any pending aborted orchestration
		t.publishOrchestrationAborted()

		// The orchestration ended: its peers clearing it are not waited
		// for any more. A request held is refused, no monitor to take it.
		t.publishOrchestrationEnding()
		t.refuseHeldRequest("the instance monitor is stopping")

		t.abortPendingNotEndedByDeletion()

		t.publisher.Pub(&msgbus.InstanceMonitorDeleted{Path: t.path, Node: t.localhost, OrchestrationEnd: t.orchestrationPending}, t.pubLabels...)

		go func() {
			tC := time.After(t.drainDuration)
			for {
				select {
				case <-tC:
					return
				case <-t.cmdC:
				}
			}
		}()
	}()
	t.log.Tracef("started")
	for {
		select {
		case <-t.ctx.Done():
			return
		case i := <-t.sub.C:
			if t.ctx.Err() != nil {
				t.log.Tracef("skipping event due to canceled context")
				return
			}
			switch c := i.(type) {
			case *msgbus.AuditStart:
				t.log.HandleAuditStart(c.Q, c.Subsystems, "imon", "imon:"+t.path.String())
				t.regularResourceOrchestrate.log = t.log.AddPrefix("regular resource: ")
				t.standbyResourceOrchestrate.log = t.log.AddPrefix("standby resource: ")
			case *msgbus.AuditStop:
				t.log.HandleAuditStop(c.Q, c.Subsystems, "imon", "imon:"+t.path.String())
				t.regularResourceOrchestrate.log = t.log.AddPrefix("regular resource: ")
				t.standbyResourceOrchestrate.log = t.log.AddPrefix("standby resource: ")
			case *msgbus.ForgetPeer:
				t.onForgetPeer(c)
			case *msgbus.HeartbeatPeerCompatUpdated:
				t.onHeartbeatPeerCompatUpdated(c)
			case *msgbus.InstanceStatusDeleted:
				t.onInstanceStatusDeleted(c)
			case *msgbus.NodeTombstoneUpdated:
				t.refreshTombstones()
			case *msgbus.NodeTombstoneDeleted:
				t.refreshTombstones()
			case *msgbus.InstanceStatusUpdated:
				t.onRelationInstanceStatusUpdated(c)
			case *msgbus.InstanceMonitorUpdated:
				if c.Path != t.path {
					t.onAffinityChange(c.Path)
				}
			case *msgbus.ObjectStatusDeleted:
				t.onObjectStatusDeleted(c)
			case *msgbus.ObjectStatusUpdated:
				t.onObjectStatusUpdated(c)
			case *msgbus.ProgressInstanceMonitor:
				t.onProgressInstanceMonitor(c)
			case *msgbus.InstanceConfigServed:
				t.onInstanceConfigServed(c)
			case *msgbus.SetInstanceMonitor:
				t.onSetInstanceMonitor(c)
			case *msgbus.NodeConfigUpdated:
				t.onNodeConfigUpdated(c)
			case *msgbus.NodeMonitorUpdated:
				t.onNodeMonitorUpdated(c)
			case *msgbus.NodeRejoin:
				t.onNodeRejoin(c)
			case *msgbus.NodeStatusUpdated:
				t.onNodeStatusUpdated(c)
			case *msgbus.NodeStatsUpdated:
				t.onNodeStatsUpdated(c)
			case *msgbus.NetIPAddrAdded:
				t.onNetIPAddrAdded(c)
			case *msgbus.NetIPAddrDeleted:
				t.onNetIPAddrDeleted(c)
			case *msgbus.DrbdResourceUpdated:
				t.onDrbdResourceUpdated(c)
			case *msgbus.VirtDomainUpdated:
				t.onVirtDomainUpdated(c)
			case *msgbus.ContainerUpdated:
				t.onContainerUpdated(c)
			case *msgbus.ImagePrefetchUpdated:
				t.onImagePrefetchUpdated(c)
			case *msgbus.MdArrayUpdated:
				t.onMdArrayUpdated(c)
			case *msgbus.FSMounted:
				t.onFSMounted(c)
			case *msgbus.FSUmounted:
				t.onFSUmounted(c)
			case *msgbus.FSRemounted:
				t.onFSRemounted(c)
			case *msgbus.InstanceStateFileUpdated:
				t.onInstanceStateFileUpdated(c)
			}
		case i := <-t.cmdC:
			if t.ctx.Err() != nil {
				t.log.Tracef("skipping cmd due to canceled context")
				return
			}
			switch c := i.(type) {
			case cmdOrchestrate:
				t.needOrchestrate(c)
			case cmdResourceRestart:
				t.resourceRestart(c.rids, c.standby)
			case cmdFetchDone:
				t.onFetchDone(c)
			case cmdStatusDone:
				t.onStatusDone()
			}
		case <-t.delayTimer.C:
			t.onDelayTimer()
		case <-t.outdatedTimer.C:
			t.onOutdatedTimer()
		case <-t.eventRefreshTimer.C:
			t.onEventRefreshTimer()
		case <-t.waitSyncsTimer.C:
			t.onWaitSyncsTimer()
		case <-t.waitDestinationTimer.C:
			t.onWaitDestinationTimer()
		case <-t.waitFilesTimer.C:
			t.onWaitFilesTimer()
		case <-t.waitVolumesTimer.C:
			t.onChange()
		case <-t.waitAffinityTimer.C:
			t.onChange()
		case <-t.placedStatusTimer.C:
			t.onPlacedStatusTimer()
		case <-t.orchestrationClearTimer.C:
			t.onOrchestrationClearTimer()
		case <-t.fetchHoldTimer.C:
			t.onChange()
		}
	}
}

func (t *Manager) attachActiveAuditIfAny() {
	reg := daemonctx.AuditRegistry(t.ctx)
	if reg == nil {
		return
	}
	sess, ok := reg.Snapshot()
	if !ok {
		return
	}
	t.log.HandleAuditStart(sess.Q, sess.Subsystems, "imon", "imon:"+t.path.String())
	t.regularResourceOrchestrate.log = t.log.AddPrefix("regular resource: ")
	t.standbyResourceOrchestrate.log = t.log.AddPrefix("standby resource: ")
}

// ensureBooted runs the boot action on not yet booted object
func (t *Manager) ensureBooted() {
	instanceLastBootID := lastBootID(t.path)
	nodeLastBootID := bootid.Get()
	if instanceLastBootID == "" {
		// no last instance boot file, create it
		t.log.Infof("set last object boot id")
		if err := updateLastBootID(t.path, nodeLastBootID); err != nil {
			t.log.Errorf("can't update instance last boot id file: %s", err)
		}
	} else if instanceLastBootID != bootid.Get() {
		// last instance boot id differ from current node boot id
		// try boot and refresh last instance boot id if succeed
		t.log.Infof("need boot (node boot id differ from last object boot id)")
		// This daemon start follows a node boot, which is when an
		// orchestrate=start object is started. A failed boot does not close
		// the window: what the boot action cleans up is what a crash left
		// behind, and the start is refused later if the instance is not in a
		// state to take it.
		t.isBootStartPending = true
		t.transitionTo(instance.MonitorStateBootProgress)
		if err := t.queueBoot(); err == nil {
			t.log.Infof("set last object boot id")
			if err := updateLastBootID(t.path, nodeLastBootID); err != nil {
				t.log.Errorf("can't update instance last boot id file: %s", err)
			}
			t.transitionTo(instance.MonitorStateBootSuccess)
			t.transitionTo(instance.MonitorStateIdle)
		} else {
			// boot failed, next daemon restart will retry boot
			t.transitionTo(instance.MonitorStateBootFailed)
		}
	}
}

func (t *Manager) update() {
	select {
	case <-t.ctx.Done():
		return
	default:
	}
	if err := t.updateLimiter.Wait(t.ctx); err != nil {
		return
	}

	t.state.UpdatedAt = time.Now()
	t.clearStaleStateReason()

	instance.MonitorData.Set(t.path, t.localhost, t.state.DeepCopy())
	t.publisher.Pub(&msgbus.InstanceMonitorUpdated{Path: t.path, Node: t.localhost, Value: *t.state.DeepCopy()}, t.pubLabels...)
}

// clearStaleStateReason clears the reason of a failure once the state is no
// failure, whatever set it: the state is set directly in places, as by a
// clear of the monitor or the adoption of the global expect of a peer, which
// would publish an instance idle with the reason of its former failure.
func (t *Manager) clearStaleStateReason() {
	if t.state.StateReason != "" && !t.state.State.IsOneOf(instance.MonitorStatesFailure...) {
		t.state.StateReason = ""
	}
}

func (t *Manager) transitionTo(newState instance.MonitorState) {
	t.change = true
	t.state.State = newState
	t.reporters = nil
	t.clearStaleStateReason()
	t.updateIfChange()
}

// updateIfChange log updates and publish new state value when changed
func (t *Manager) updateIfChange() {
	t.replayDeferredEventRefresh()
	select {
	case <-t.ctx.Done():
		return
	default:
	}
	if t.state.OrchestrationID == uuid.Nil &&
		t.state.State == instance.MonitorStateIdle &&
		t.state.LocalExpect != instance.MonitorLocalExpectStarted &&
		t.instStatus[t.localhost].Avail.Is(status.Up) {
		if t.instStatus[t.localhost].UpdatedAt.After(t.state.LocalExpectUpdatedAt) {
			// no orchestration, state is idle, avail is up, monitor is not yet enabled
			// and instance status is more recent than the `LocalExpectUpdatedAt`.
			//
			// Must wait for status UpdatedAt After localExpectUpdatedAt to avoid the following scenario:
			//   time 0 daemon: imon: obj1 knows local instance avail as UP
			//   11:50:17.982808 om[1849638]: instance: obj1 >>> do stop [om obj1 stop --rid app#1] (origin user,...
			//   11:50:17.984207 om[1846732]: daemon: imon: obj1 progress instance monitor state idle -> stopping
			//   11:50:17.984262 om[1846732]: daemon: imon: obj1 user is stopping some instance resources: disable resource restart and monitoring ✅
			//                            =>  daemon: imon: obj1 change local expect started -> none
			//                            =>  daemon: imon: obj1 change state idle -> stopping
			//   11:50:18.444875 om[1849638]: instance: obj1 app#1: run: ...
			//                            =>  daemon: istat: obj1 change avail up -> warn
			//                                instance avail is warn from istat, but imon doesn't know it yet.
			//   11:50:19.689713 om[1846732]: daemon: imon: obj1 progress instance monitor state stopping -> idle
			//   11:50:19.689771 om[1846732]: daemon: imon: obj1 local instance is up and idle: enable resource restart and monitoring
			//  						     🐞unexpected local expect started rearmed, we should have waited for fresher instance status
			// 			 				     before enable resource restart and monitoring
			//   11:50:19.689814 om[1846732]: daemon: imon: obj1 change local expect none -> started
			//   11:50:19.689857 om[1846732]: daemon: imon: obj1 change state stopping -> idle
			//   11:50:19.690198 om[1846732]: daemon: imon: obj1 ObjectStatusUpdated node1 from InstanceStatusUpdated on node1 update instance status with avail warn
			//							    ✅now, the instance status updated at is newer than the local expect updated at
			t.enableMonitor("local instance is up and idle")
		} else {
			t.log.Tracef("wait for fresher instance status before enable enable resource restart and monitoring")
		}
	}
	if !t.change {
		return
	}
	t.change = false
	now := time.Now()
	previousVal := t.previousState
	newVal := t.state
	if newVal.GlobalExpect != previousVal.GlobalExpect {
		// Don't update GlobalExpectUpdated here
		// GlobalExpectUpdated is updated only during cmdSetInstanceMonitorClient and
		// its value is used for convergeGlobalExpectFromRemote
		t.loggerWithState().Infof("change global expect %s -> %s", previousVal.GlobalExpect, newVal.GlobalExpect)
	}
	if newVal.LocalExpect != previousVal.LocalExpect {
		t.state.LocalExpectUpdatedAt = now
		t.loggerWithState().Infof("change local expect %s -> %s", previousVal.LocalExpect, newVal.LocalExpect)
	}
	if newVal.State != previousVal.State {
		t.state.StateUpdatedAt = now
		t.loggerWithState().Infof("change state %s -> %s", previousVal.State, newVal.State)
	}
	if newVal.IsLeader != previousVal.IsLeader {
		t.loggerWithState().Infof("change leader %t -> %t", previousVal.IsLeader, newVal.IsLeader)
	}
	if newVal.IsHALeader != previousVal.IsHALeader {
		t.loggerWithState().Infof("change ha leader %t -> %t", previousVal.IsHALeader, newVal.IsHALeader)
	}
	t.previousState = t.state
	t.update()
}

func (t *Manager) hasOtherNodeActing() bool {
	for remoteNode, remoteInstMonitor := range t.instMonitor {
		if remoteNode == t.localhost {
			continue
		}
		if remoteInstMonitor.State.IsDoing() {
			return true
		}
	}
	return false
}

func (t *Manager) createPendingWithDuration(duration time.Duration) {
	t.log.Tracef("create new pending context with duration %s", duration)
	t.pendingCtx, t.pendingCancel = context.WithTimeout(t.ctx, duration)
}

func (t *Manager) clearPending() {
	if t.pendingCancel != nil {
		t.log.Tracef("clear pending context")
		t.pendingCancel()
		t.pendingCancel = nil
		t.pendingCtx = nil
	}
}

func (t *Manager) loggerWithState() *plog.Logger {
	return t.log.
		Attr("imon_global_expect", t.state.GlobalExpect.String()).
		Attr("imon_local_expect", t.state.LocalExpect.String()).
		Attr("imon_state", t.state.State.String())
}

func lastBootIDFile(p naming.Path) string {
	if p.Namespace != naming.NsRoot && p.Namespace != "" {
		return filepath.Join(rawconfig.Paths.Var, "namespaces", p.String(), "last_boot_id")
	} else {
		return filepath.Join(rawconfig.Paths.Var, p.Kind.String(), p.Name, "last_boot_id")
	}
}

func lastBootID(p naming.Path) string {
	if b, err := os.ReadFile(lastBootIDFile(p)); err != nil {
		return ""
	} else {
		return string(b)
	}
}

func updateLastBootID(p naming.Path, s string) error {
	return os.WriteFile(lastBootIDFile(p), []byte(s), 0644)
}

func (t *Manager) bootAble() bool {
	if t.instConfig.ActorConfig == nil {
		return false
	}
	if t.instConfig.IsDisabled {
		// ensures disabled instances are not erroneously booted, aligning
		// behavior with the intended configuration.
		return false
	}
	return true
}
