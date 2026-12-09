// Package nmon is responsible for the local node states
//
// It provides the cluster data:
//
//	.cluster.node.<localhost>.monitor
//	.cluster.node.<localhost>.stats
//	.cluster.node.<localhost>.status (except gen)
//
// # It maintains the nodes_info.json
//
// The worker watches local status updates and clear reached status
//
//	=> unsetStatusWhenReached
//	=> orchestrate
//	=> pub new state if change
//
// The worker watches remote nmon updates and converge global expects
//
//	=> convergeGlobalExpectFromRemote
//	=> orchestrate
//	=> pub new state if change
package nmon

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/procfs"

	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/freeze"
	"github.com/opensvc/om3/v3/core/hbsecret"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/nodesinfo"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/pool"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/daemon/daemondata"
	"github.com/opensvc/om3/v3/daemon/daemonenv"
	"github.com/opensvc/om3/v3/daemon/daemonsubsystem"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/bootid"
	"github.com/opensvc/om3/v3/util/btime"
	"github.com/opensvc/om3/v3/util/file"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/key"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/pubsub"
	"github.com/opensvc/om3/v3/util/san"
	"github.com/opensvc/om3/v3/util/xmap"
)

type (
	Manager struct {
		// config is the node merged config
		config *xconfig.T

		drainDuration time.Duration

		// prKeyPeers are the peers last seen announcing the prkey of
		// this node, so that the warning is written when the collision
		// appears and not on every config change until it is fixed.
		prKeyPeers []string

		// certIssues are the certificate issues of this node, as last
		// said, so that a warning is written when it appears and not
		// on every config change until it is fixed.
		certIssues []string

		// caTrustTimer fires at the end of caTrustIssueDelay since this
		// node bootstrapped its ca, nil when not armed.
		caTrustTimer *time.Timer

		// nodeConfig is the published node.Config. It is refreshed when config is
		// created or reloaded.
		nodeConfig node.Config

		state         node.Monitor
		previousState node.Monitor

		ctx    context.Context
		cancel context.CancelFunc
		cmdC   chan any
		poolC  chan any

		// loadPoolInterval is the node.load_pool_interval the pool worker
		// loads the pools at, set by loadConfig and read by the worker,
		// which a config change wakes through poolC.
		loadPoolInterval atomic.Int64

		// volumeFootprints is what the local instance of each vol object
		// was last seen taking in its pool, a change loading the pools.
		volumeFootprints map[naming.Path]string

		databus      *daemondata.T
		publisher    pubsub.Publisher
		log          *plog.Logger
		rejoinTicker *time.Ticker
		startedAt    time.Time

		// logBase is log without an orchestration_id attribute, so entering
		// and leaving an orchestration swaps the attribute instead of
		// appending another one. zerolog contexts only grow.
		logBase *plog.Logger

		// orchestrationPending is the NodeOrchestrationEnd of the
		// orchestration being run, held until it ends.
		orchestrationPending *msgbus.NodeOrchestrationEnd

		// orchestrationEnding is the end of a cluster orchestration done
		// here, held back from orchestrationEndingSince until no live peer
		// carries the orchestration any more: a --wait ending as the node
		// answering it is done said the cluster frozen with its peers
		// still freezing, and a thaw asked then reached them mid-way.
		orchestrationEnding      *msgbus.NodeOrchestrationEnd
		orchestrationEndingSince time.Time

		// orchestrationClearTimer bounds the hold of orchestrationEnding.
		orchestrationClearTimer *time.Timer

		pendingCtx    context.Context
		pendingCancel context.CancelFunc

		// frozen is true when local node is frozen
		frozen bool

		// upgradeWaiting is what the upgrade of the packages waits for, as
		// last logged, so that it is logged when it changes and not on
		// every event.
		upgradeWaiting string

		// upgradeFlagSettled says the upgrade flag file was looked at
		// since the daemon started or last wrote it, so a flag left
		// behind is removed once and not looked for on every event.
		upgradeFlagSettled bool

		// upgradeFlagEnding is the id of the upgrade orchestration the
		// flag file says this node ran before its daemon restarted, and
		// whose end is to be told: see registerUpgradeFromFlag.
		upgradeFlagEnding string

		nodeMonitor map[string]node.Monitor

		// clusterConfig is a cache of published ClusterConfigUpdated
		clusterConfig cluster.Config

		// networkPeersSigs is the signature of the peers of each network
		// of the node, the NetworkPeersUpdated events are published from.
		networkPeersSigs map[string]string

		// hbSecret defines the local heartbeat secret
		hbSecret hbsecret.Secret

		// livePeers is a map of peer nodes
		// exists when we receive msgbus.NodeMonitorUpdated or
		// msgbus.HeartbeatPeerCompatUpdated
		// removed when we receive msgbus.ForgetPeer
		livePeers map[string]bool

		// ignoredPeers holds the peers this node ignores the data of, for
		// being of another data format level: their node monitor is the
		// last applied, frozen, and they apply nothing of this node.
		ignoredPeers map[string]bool

		// ignoredPeerLevels holds the data format level of the peers
		// ignored.
		ignoredPeerLevels map[string]uint64

		// networkSetupC receives the end of a network setup run off the
		// loop.
		networkSetupC chan networkSetupResult

		// networkSetupRunning says a network setup runs.
		networkSetupRunning bool

		// networkSetupQueue are the setups asked while one runs, run in
		// turn when it ends.
		networkSetupQueue []*networkSetupJob

		// networksReady says the first network setup ended: the node goes
		// idle, and its instances start, once it did.
		networksReady bool

		// idleWanted says the node ended its rejoin before the first
		// network setup ended: it goes idle when it does.
		idleWanted bool

		// arbitrators is a map for arbitratorConfig
		arbitrators map[string]arbitratorConfig

		// arbitratorC receives the status of the arbitrators a background
		// check found, the check running out of the loop, which an
		// arbitrator not answering held for its whole timeout.
		arbitratorC chan arbitratorCheck

		// arbitratorChecking says a background check runs, and
		// arbitratorRecheck that another is wanted once it ends, the
		// configuration having changed since it began.
		arbitratorChecking bool
		arbitratorRecheck  bool

		// arbitratorGen numbers the background checks, and
		// arbitratorFreshGen is the last one begun before the check of a
		// split, whose fresher answer a result of it or of one before
		// does not overwrite.
		arbitratorGen      int
		arbitratorFreshGen int

		localhost string
		change    bool

		sub   *pubsub.Subscription
		subQS pubsub.QueueSizer

		labelLocalhost pubsub.Label

		// cacheNodesInfo is a map of nodes to node.NodeInfo, it is used to
		// maintain the nodes_info.json file.
		// local values are computed by nmon.
		// peer values are updated from msgbus events NodeLabelsUpdated, NodeConfigUpdated, NodeOsPathsUpdated
		// and ForgetPeer.
		cacheNodesInfo nodesinfo.M

		// nodeStatus is the node.Status for localhost that is the source of publication of msgbus.NodeStatusUpdated for
		// localhost.
		nodeStatus node.Status

		wg sync.WaitGroup

		hbSecretRotating           bool
		hbSecretRotatingAt         time.Time
		hbSecretRotatingUUID       uuid.UUID
		hbSecretChecksumByNodename map[string]string
	}

	// cmdOrchestrate can be used from post action go routines
	cmdOrchestrate struct {
		state    node.MonitorState
		newState node.MonitorState
	}
)

var (
	// statsInterval is the interval duration between 2 stats refresh
	statsInterval = 60 * time.Second

	// arbitratorInterval is the interval duration between 2 arbitrator checks
	arbitratorInterval = 60 * time.Second

	// To ensure no actions are performed during the split analyse
	// splitActionDelay + arbitratorCheckDuration must be lower than daemonenv.ReadyDuration

	// splitActionDelay is the duration to wait before call split action when
	// we are split and don't have majority
	splitActionDelay = daemonenv.ReadyDuration / 3

	// abitratorCheckDuration is the maximum duration to wait while
	// checking arbitrators
	arbitratorCheckDuration = daemonenv.ReadyDuration / 3

	// unexpectedDelay is a delay duration to wait on unexpected situation
	unexpectedDelay = 500 * time.Millisecond
)

func NewManager(drainDuration time.Duration, subQS pubsub.QueueSizer) *Manager {
	localhost := hostname.Hostname()
	m := &Manager{
		drainDuration: drainDuration,
		state: node.Monitor{
			LocalExpect:  node.MonitorLocalExpectNone,
			GlobalExpect: node.MonitorGlobalExpectNone,
			State:        node.MonitorStateRejoin, // this prevents imon orchestration
		},
		previousState: node.Monitor{
			LocalExpect:  node.MonitorLocalExpectNone,
			GlobalExpect: node.MonitorGlobalExpectNone,
			State:        node.MonitorStateRejoin,
		},
		cmdC:        make(chan any),
		arbitratorC: make(chan arbitratorCheck, 1),

		networkSetupC:     make(chan networkSetupResult, 1),
		poolC:             make(chan any, 1),
		logBase:           plog.NewDefaultLogger().Attr("pkg", "daemon/nmon").WithPrefix("daemon: nmon: "),
		localhost:         localhost,
		change:            true,
		nodeMonitor:       make(map[string]node.Monitor),
		nodeStatus:        node.Status{},
		livePeers:         map[string]bool{localhost: true},
		ignoredPeers:      make(map[string]bool),
		ignoredPeerLevels: make(map[string]uint64),

		cacheNodesInfo: nodesinfo.M{localhost: {}},
		labelLocalhost: pubsub.Label{"node", localhost},

		subQS: subQS,

		hbSecretChecksumByNodename: make(map[string]string),
	}
	m.logSetOrchestrationID(uuid.Nil)
	if bt, err := btime.GetBootTime(); err != nil {
		m.log.Warnf("get boot time: %s", err)
	} else {
		m.nodeStatus.BootedAt = bt
	}
	return m
}

// Start launches the nmon worker goroutine
func (t *Manager) Start(parent context.Context) error {
	t.log.Infof("starting")
	t.ctx, t.cancel = context.WithCancel(parent)
	t.databus = daemondata.FromContext(t.ctx)
	t.publisher = pubsub.PubFromContext(t.ctx)

	// The frozen state is read from the flag file now, rather than waiting
	// for discover to scan it, so the node is not seen unfrozen meanwhile.
	// It is not assumed frozen since now either: the peers take a node
	// frozen after they went down for a freeze they missed, and freeze
	// themselves when they rejoin, so every daemon restart froze the nodes
	// restarting with it.
	t.nodeStatus.FrozenAt = file.ModTime(nodeFrozenFile())
	t.nodeStatus.FrozenScope = nodeFrozenScope()
	t.frozen = !t.nodeStatus.FrozenAt.IsZero()

	// trigger an initial pool status eval
	t.poolC <- nil

	// load the nodesinfo cache to avoid losing the cached information
	// of peer nodes.
	// TODO: need publish peer info from loaded cache ?
	if data, err := nodesinfo.Load(); errors.Is(err, os.ErrNotExist) {
		t.log.Infof("nodes info cache does not exist ... init with only the local node info")
	} else if err != nil {
		t.log.Warnf("nodes info cache load error: %s ... reset with only the local node info", err)
	} else {
		data[t.localhost] = t.cacheNodesInfo[t.localhost]
		t.cacheNodesInfo = data
	}

	// bootstrap initial node config
	if err := t.bootstrapConfig(); err != nil {
		return fmt.Errorf("bootstrap initial node config: %w", err)
	}

	// we are responsible for publication or node config, don't wait for
	// first ConfigFileUpdated event to do the job.
	if err := t.loadConfigAndPublish(); err != nil {
		return err
	}

	bootID := bootid.Get()
	if len(bootID) > 0 {
		var (
			lastBootID     string
			fileLastBootID = filepath.Join(rawconfig.Paths.Var, "node", "last_boot_id")
		)
		if b, err := os.ReadFile(fileLastBootID); err == nil && len(b) > 0 {
			lastBootID = string(b)
			if lastBootID != bootID {
				t.log.Infof("first daemon startup since node boot")
				if osBootedWithOpensvcFreeze() {
					t.log.Infof("will freeze node due to kernel cmdline flag")
					err := t.crmFreeze()
					if err != nil {
						t.log.Errorf("freeze node due to kernel cmdline flag: %s", err)
						return err
					}
				}
			}
		}
		if lastBootID != bootID {
			if err := os.WriteFile(fileLastBootID, []byte(bootID), 0644); err != nil {
				t.log.Errorf("unable to write %s '%s': %s", fileLastBootID, bootID, err)
			}
		}
	}

	t.setArbitratorConfig()

	t.startSubscriptions()

	if clusterConfig := cluster.ConfigData.Get(); clusterConfig != nil {
		t.clusterConfig = *clusterConfig
	}

	// The configuration was loaded before the cluster config was known,
	// with no node to elect the speaker from.
	t.updateSpeakerAndPublish()

	t.wg.Add(1)
	go func() {
		defer t.wg.Done()
		defer func() {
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
			if err := t.sub.Stop(); err != nil && !errors.Is(err, context.Canceled) {
				t.log.Errorf("subscription stop: %s", err)
			}
		}()
		t.worker()
	}()

	// pool status janitor
	t.wg.Add(1)
	go func() {
		defer t.wg.Done()
		defer func() {
			go func() {
				tC := time.After(t.drainDuration)
				for {
					select {
					case <-tC:
						return
					case <-t.poolC:
					}
				}
			}()
		}()
		t.poolWorker()
	}()
	t.log.Infof("started")
	return nil
}

func (t *Manager) Stop() error {
	t.log.Infof("stopping")
	defer t.log.Infof("stopped")
	t.cancel()
	t.wg.Wait()
	return nil
}

func (t *Manager) startSubscriptions() {
	sub := pubsub.SubFromContext(t.ctx, "daemon.nmon", t.subQS)

	sub.AddFilter(&msgbus.AuditStart{})
	sub.AddFilter(&msgbus.AuditStop{})
	// watching for ClusterConfigUpdated (so we get notified when cluster config file
	// has been changed and reloaded
	sub.AddFilter(&msgbus.ClusterConfigUpdated{})

	// We don't need to watch for ConfigFileUpdated on path cluster, instead
	// we watch for ClusterConfigUpdated.
	sub.AddFilter(&msgbus.ConfigFileUpdated{}, pubsub.Label{"path", ""})

	sub.AddFilter(&msgbus.DaemonListenerUpdated{})

	// The network objects, offered from the system namespace, are set up
	// again when their configuration changes or is deleted, as the network
	// sections of the cluster configuration are.
	labelSystem := pubsub.Label{"namespace", naming.NsSys}
	sub.AddFilter(&msgbus.InstanceConfigUpdated{}, labelSystem, t.labelLocalhost)
	sub.AddFilter(&msgbus.InstanceConfigDeleted{}, labelSystem, t.labelLocalhost)

	sub.AddFilter(&msgbus.ForgetPeer{})
	sub.AddFilter(&msgbus.HeartbeatMessageTypeUpdated{})
	sub.AddFilter(&msgbus.HeartbeatPeerCompatUpdated{})
	sub.AddFilter(&msgbus.HeartbeatRotateRequest{}, t.labelLocalhost)
	sub.AddFilter(&msgbus.InstanceConfigUpdated{}, pubsub.Label{"path", naming.SecHb.String()})
	sub.AddFilter(&msgbus.InstanceStatusDeleted{}, t.labelLocalhost)
	sub.AddFilter(&msgbus.InstanceStatusUpdated{}, t.labelLocalhost)
	sub.AddFilter(&msgbus.InstanceConfigUpdated{}, pubsub.Label{"path", naming.SecCert.String()}, t.labelLocalhost)
	sub.AddFilter(&msgbus.InstanceConfigUpdated{}, pubsub.Label{"path", naming.SecCa.String()}, t.labelLocalhost)
	sub.AddFilter(&msgbus.JoinRequest{}, t.labelLocalhost)
	sub.AddFilter(&msgbus.NodeTrustUpdated{})
	sub.AddFilter(&msgbus.LeaveRequest{}, t.labelLocalhost)
	sub.AddFilter(&msgbus.NodeConfigUpdated{}, pubsub.Label{"from", "peer"})
	sub.AddFilter(&msgbus.NodeFrozenFileRemoved{})
	sub.AddFilter(&msgbus.NodeFrozenFileUpdated{})
	sub.AddFilter(&msgbus.NodeMonitorDeleted{})
	sub.AddFilter(&msgbus.NodeMonitorUpdated{}, pubsub.Label{"from", "peer"})
	sub.AddFilter(&msgbus.NodeOsPathsUpdated{}, pubsub.Label{"from", "peer"})
	sub.AddFilter(&msgbus.NodeRejoin{}, t.labelLocalhost)
	sub.AddFilter(&msgbus.NodeStatusGenUpdates{}, t.labelLocalhost)
	sub.AddFilter(&msgbus.NodeLabelsUpdated{}, pubsub.Label{"from", "peer"})
	sub.AddFilter(&msgbus.SetNodeMonitor{})
	sub.AddFilter(&msgbus.NetLinkUp{})
	sub.AddFilter(&msgbus.NetworkSetupRequest{}, t.labelLocalhost)
	sub.Start()
	t.sub = sub
}

func (t *Manager) startRejoin() {
	hbMessageType := t.databus.GetHbMessageType()
	l := missingNodes(hbMessageType.Nodes, hbMessageType.JoinedNodes)
	if (hbMessageType.Type == "patch") && len(l) == 0 {
		// Skip the rejoin state phase.
		t.log.Infof("we are late to the party, immediate rejoin")
		leftAt := file.ModTime(rawconfig.Paths.LastShutdown)
		t.rejoinTicker = time.NewTicker(time.Second)
		t.rejoinTicker.Stop()
		t.nodeStatus.LeftAt = leftAt
		t.nodeStatus.RejoinedAt = time.Now()
		_ = os.Unsetenv("OPENSVC_AGENT_UPGRADE")
		t.rejoined()
		t.publisher.Pub(&msgbus.NodeRejoin{
			Nodes:          hbMessageType.Nodes,
			LastShutdownAt: leftAt,
			IsUpgrading:    os.Getenv("OPENSVC_AGENT_UPGRADE") != "",
		}, t.labelLocalhost)
	} else {
		// Begin the rejoin state phase.
		// Arm the re-join grace period ticker.
		// The onHeartbeatMessageTypeUpdated() event handler can stop it.
		rejoinGracePeriod := t.nodeConfig.RejoinGracePeriod
		t.rejoinTicker = time.NewTicker(rejoinGracePeriod)
		t.log.Infof("rejoin grace period timer set to %s", rejoinGracePeriod)
		t.transitionTo(node.MonitorStateRejoin)
	}
}

func (t *Manager) touchLastShutdown() {
	// remember the last shutdown date via a file mtime
	if err := file.Touch(rawconfig.Paths.LastShutdown, time.Now()); err != nil {
		t.log.Warnf("touch %s: %s", rawconfig.Paths.LastShutdown, err)
	} else {
		t.log.Tracef("touch %s", rawconfig.Paths.LastShutdown)
	}
}

// poolWorker loads the pools status every node.load_pool_interval, and on
// demand through poolC: on a config change, which also applies a new
// interval, and when the local instance of a vol object changes what it
// takes in its pool.
func (t *Manager) poolWorker() {
	interval := t.getLoadPoolInterval()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-t.ctx.Done():
			return
		case <-t.poolC:
			t.loadPools()
		case <-ticker.C:
			t.loadPools()
		}
		if d := t.getLoadPoolInterval(); d != interval {
			t.log.Infof("load pool interval changed %s -> %s", interval, d)
			interval = d
			ticker.Reset(interval)
		}
	}
}

// getLoadPoolInterval returns the node.load_pool_interval, the default one
// before the config is loaded.
func (t *Manager) getLoadPoolInterval() time.Duration {
	if d := time.Duration(t.loadPoolInterval.Load()); d > 0 {
		return d
	}
	return node.DefaultLoadPoolInterval
}

// worker watch for local nmon updates
func (t *Manager) worker() {
	defer t.log.Tracef("done")

	t.startedAt = time.Now()
	t.registerUpgradeFromFlag()
	t.loadPeerCompat()

	// cluster nodes at the time the worker starts
	initialNodes := t.config.GetStrings(key.New("cluster", "nodes"))
	for _, name := range initialNodes {
		if nodeMon := node.MonitorData.GetByNode(name); nodeMon != nil {
			t.nodeMonitor[name] = *nodeMon
		} else {
			t.nodeMonitor[name] = node.Monitor{}
		}
	}
	t.updateStats()
	t.refreshSanPaths()
	t.updateIfChange()
	t.networkPeersSigs = t.getNetworkPeersSigs(nil)

	// The networks are set up before the node goes idle, and its instances
	// start: an ip.cni needs the cni configuration of its network.
	t.requestNetworkSetup(nil, nil, uuid.Nil)
	defer t.publisher.Pub(&msgbus.NodeMonitorDeleted{Node: t.localhost}, t.labelLocalhost)
	defer node.MonitorData.Unset(t.localhost)

	t.refreshArbitrators()

	if len(initialNodes) > 1 {
		t.startRejoin()
	} else {
		t.rejoinTicker = time.NewTicker(time.Millisecond)
		t.rejoinTicker.Stop()
		t.log.Infof("single cluster node, transition to idle")
		t.rejoined()
	}

	statsTicker := time.NewTicker(statsInterval)
	defer statsTicker.Stop()

	t.orchestrationClearTimer = time.NewTimer(time.Hour)
	t.orchestrationClearTimer.Stop()
	defer t.orchestrationClearTimer.Stop()
	// The end held back is announced as the monitor stops: its part is
	// done, and nothing would announce it later.
	defer t.publishOrchestrationEnding()

	arbitratorTicker := time.NewTicker(arbitratorInterval)
	defer arbitratorTicker.Stop()
	defer t.touchLastShutdown()

	// lastShutdownFileTouchTicker is used to periodically touch LastShutdown file
	// when the daemon is in a state where rejoinTicker has been stopped
	lastShutdownFileTouchTicker := time.NewTicker(10 * time.Second)
	defer lastShutdownFileTouchTicker.Stop()

	// certTicker checks the expiry of the certificates again.
	certTicker := time.NewTicker(certCheckInterval)
	defer certTicker.Stop()

	// TODO refreshSanPaths should be refreshed on events,  on ticker ?
	for {
		select {
		case <-t.ctx.Done():
			return
		case i := <-t.sub.C:
			switch c := i.(type) {
			case *msgbus.AuditStart:
				t.log.HandleAuditStart(c.Q, c.Subsystems, "nmon")
			case *msgbus.AuditStop:
				t.log.HandleAuditStop(c.Q, c.Subsystems, "nmon")
			case *msgbus.ClusterConfigUpdated:
				t.onClusterConfigUpdated(c)
			case *msgbus.ConfigFileUpdated:
				t.onConfigFileUpdated(c)
			case *msgbus.DaemonListenerUpdated:
				t.onDaemonListenerUpdated(c)
			case *msgbus.InstanceConfigDeleted:
				t.onNetworkObjectChanged(c.Path)
			case *msgbus.ForgetPeer:
				t.onForgetPeer(c)
			case *msgbus.HeartbeatPeerCompatUpdated:
				t.onHeartbeatPeerCompatUpdated(c)
			case *msgbus.JoinRequest:
				t.onJoinRequest(c)
			case *msgbus.NodeTrustUpdated:
				t.onNodeTrustUpdated()
			case *msgbus.HeartbeatRotateRequest:
				t.onHeartbeatRotateRequest(c)
			case *msgbus.HeartbeatMessageTypeUpdated:
				t.onHeartbeatMessageTypeUpdated(c)
			case *msgbus.InstanceConfigUpdated:
				switch {
				case c.Path.Kind == naming.KindNetwork:
					t.onNetworkObjectChanged(c.Path)
				case c.Path == naming.SecCert || c.Path == naming.SecCa:
					t.onCertChanged(c.Node)
				case c.Path == naming.SecHb:
					t.onInstanceConfigUpdated(c)
				}
			case *msgbus.InstanceStatusDeleted:
				t.onInstanceStatusDeleted(c)
			case *msgbus.InstanceStatusUpdated:
				t.onInstanceStatusUpdated(c)
			case *msgbus.NodeConfigUpdated:
				t.onPeerNodeConfigUpdated(c)
			case *msgbus.NodeMonitorDeleted:
				t.onNodeMonitorDeleted(c)
			case *msgbus.NodeMonitorUpdated:
				t.onPeerNodeMonitorUpdated(c)
			case *msgbus.NodeOsPathsUpdated:
				t.onPeerNodeOsPathsUpdated(c)
			case *msgbus.NodeFrozenFileRemoved:
				t.onNodeFrozenFileRemoved(c)
			case *msgbus.NodeFrozenFileUpdated:
				t.onNodeFrozenFileUpdated(c)
			case *msgbus.NodeLabelsUpdated:
				t.onPeerNodeLabelsUpdated(c)
			case *msgbus.NodeStatusGenUpdates:
				t.onNodeStatusGenUpdates(c)
			case *msgbus.LeaveRequest:
				t.onLeaveRequest(c)
			case *msgbus.NodeRejoin:
				t.onNodeRejoin(c)
			case *msgbus.SetNodeMonitor:
				t.onSetNodeMonitor(c)
			case *msgbus.NetLinkUp:
				t.onNetLinkUp(c)
			case *msgbus.NetworkSetupRequest:
				t.onNetworkSetupRequest(c)
			}
		case i := <-t.cmdC:
			switch c := i.(type) {
			case cmdOrchestrate:
				t.onOrchestrate(c)
			}
		case <-statsTicker.C:
			t.updateStats()
		case <-arbitratorTicker.C:
			t.onArbitratorTicker()
		case c := <-t.arbitratorC:
			t.onArbitratorsChecked(c)
		case r := <-t.networkSetupC:
			t.onNetworkSetupDone(r)
		case <-t.rejoinTicker.C:
			t.onRejoinGracePeriodExpire()
		case <-lastShutdownFileTouchTicker.C:
			t.onLastShutdownFileTouchTicker()
		case <-certTicker.C:
			t.checkCert()
			t.refreshNodeIssues()
		case <-t.caTrustTimerC():
			t.checkCert()
			t.refreshNodeIssues()
		case <-t.orchestrationClearTimer.C:
			t.onOrchestrationEndingCheck()
		}
	}
}

func (t *Manager) onLastShutdownFileTouchTicker() {
	if t.state.State == node.MonitorStateRejoin {
		return
	}
	t.touchLastShutdown()
}

// nodeFrozenFile is the flag file of the node frozen state.
func nodeFrozenFile() string {
	return filepath.Join(rawconfig.Paths.Var, "node", "frozen")
}

// nodeFrozenScope is the scope of the freeze of the node, empty when it is
// not frozen.
func nodeFrozenScope() freeze.Scope {
	return freeze.ScopeOf(nodeFrozenFile(), freeze.ScopeCluster, freeze.ScopeNode)
}

func (t *Manager) nodeFreeze() (bool, error) {
	frozenAt := file.ModTime(nodeFrozenFile())
	if !frozenAt.IsZero() {
		return false, nil
	}
	f, err := os.OpenFile(nodeFrozenFile(), os.O_RDONLY|os.O_CREATE, 0666)
	if err != nil {
		return false, err
	}
	if err := f.Close(); err != nil {
		return true, err
	}
	return true, nil
}

func (t *Manager) onRejoinGracePeriodExpire() {
	changed, err := t.nodeFreeze()
	msg := "rejoin grace period expired"
	if changed {
		if err != nil {
			t.log.Errorf("%s: freezing local node: %s", msg, err)
			t.rejoinTicker.Reset(2 * time.Second)
			return
		}
		t.log.Infof("%s: local node has been frozen", msg)
		t.rejoined()
	} else {
		t.log.Infof("%s: local node is already frozen", msg)
		t.rejoined()
	}
	t.rejoinTicker.Stop()
}

func (t *Manager) update() {
	newValue := t.state
	node.MonitorData.Set(t.localhost, newValue.DeepCopy())
	t.publisher.Pub(&msgbus.NodeMonitorUpdated{Node: t.localhost, Value: *newValue.DeepCopy()}, t.labelLocalhost)
	// update cache for localhost, we don't subscribe on self NodeMonitorUpdated
	t.nodeMonitor[t.localhost] = t.state
}

// updateIfChange log updates and publish new state value when changed
func (t *Manager) updateIfChange() {
	if !t.change {
		return
	}
	t.change = false
	now := time.Now()
	t.state.UpdatedAt = now
	previousVal := t.previousState
	newVal := t.state
	if newVal.State != previousVal.State {
		t.state.StateUpdatedAt = now
		t.log.Infof("change monitor state %s -> %s", previousVal.State, newVal.State)
	}
	if newVal.GlobalExpect != previousVal.GlobalExpect {
		t.log.Infof("change monitor global expect %s -> %s", previousVal.GlobalExpect, newVal.GlobalExpect)
	}
	if newVal.LocalExpect != previousVal.LocalExpect {
		t.state.LocalExpectUpdatedAt = now
		t.log.Infof("change monitor local expect %s -> %s", previousVal.LocalExpect, newVal.LocalExpect)
	}
	t.previousState = t.state
	t.update()
}

func (t *Manager) hasOtherNodeActing() bool {
	for remoteNode, remoteNodeMonitor := range t.nodeMonitor {
		if remoteNode == t.localhost {
			continue
		}
		if remoteNodeMonitor.State.IsDoing() {
			return true
		}
	}
	return false
}

func (t *Manager) createPendingWithCancel() {
	t.pendingCtx, t.pendingCancel = context.WithCancel(t.ctx)
}

func (t *Manager) createPendingWithDuration(duration time.Duration) {
	t.pendingCtx, t.pendingCancel = context.WithTimeout(t.ctx, duration)
}

func (t *Manager) clearPending() {
	if t.pendingCancel != nil {
		t.pendingCancel()
		t.pendingCancel = nil
		t.pendingCtx = nil
	}
}

func (t *Manager) getStats() (node.Stats, error) {
	stats := node.Stats{}
	if runtime.GOOS != "linux" {
		return stats, nil
	}

	fs, err := procfs.NewDefaultFS()
	if err != nil {
		return stats, err
	}
	if load, err := fs.LoadAvg(); err != nil {
		return stats, err
	} else {
		stats.Load15M = load.Load15
		stats.Score += int(100 / math.Max(load.Load15, 1))
	}
	if mem, err := fs.Meminfo(); err != nil {
		return stats, err
	} else {
		if *mem.MemTotal > 0 {
			stats.MemTotalMB = *mem.MemTotal / 1024
			stats.MemAvailPct = int(100 * *mem.MemAvailable / *mem.MemTotal)
		}
		if *mem.SwapTotal > 0 {
			stats.SwapTotalMB = *mem.SwapTotal / 1024
			stats.SwapAvailPct = int(100 * *mem.SwapFree / *mem.SwapTotal)
		}
		stats.Score += 100 + stats.MemAvailPct
		stats.Score += 2 * (100 + stats.SwapAvailPct)
	}
	stats.Score = stats.Score / 7

	return stats, nil
}

func (t *Manager) updateStats() {
	stats, err := t.getStats()
	if err != nil {
		t.log.Errorf("get stats: %s", err)
	}
	// The stats are new and only read from now on: the cache and the message
	// share them, as their readers change neither.
	node.StatsData.Set(t.localhost, &stats)
	t.publisher.Pub(&msgbus.NodeStatsUpdated{Node: t.localhost, Value: stats}, t.labelLocalhost)
	t.updateIsOverloadedAndPublish(stats)
}

func (t *Manager) updateIsOverloadedAndPublish(stats node.Stats) {
	if changed := t.updateIsOverloaded(stats); changed {
		t.publishNodeStatus()
	}
}

func (t *Manager) updateIsOverloaded(stats node.Stats) bool {
	isOverloaded := t.isOverloaded(stats)
	if isOverloaded == t.nodeStatus.IsOverloaded {
		return false
	}
	t.nodeStatus.IsOverloaded = isOverloaded
	fmtVals := func(pct, minPct int) string {
		if minPct <= 0 {
			return fmt.Sprintf("%d%%/-", pct)
		} else {
			return fmt.Sprintf("%d%%/%d%%", pct, minPct)
		}
	}
	if isOverloaded {
		t.publisher.Pub(&msgbus.EnterOverloadPeriod{}, t.labelLocalhost)
		t.log.Warnf("node is now overloaded: avail mem=%s swap=%s",
			fmtVals(stats.MemAvailPct, t.nodeConfig.MinAvailMemPct),
			fmtVals(stats.SwapAvailPct, t.nodeConfig.MinAvailSwapPct),
		)
	} else {
		t.publisher.Pub(&msgbus.LeaveOverloadPeriod{}, t.labelLocalhost)
		t.log.Infof("node is no longer overloaded: avail mem=%s swap=%s",
			fmtVals(stats.MemAvailPct, t.nodeConfig.MinAvailMemPct),
			fmtVals(stats.SwapAvailPct, t.nodeConfig.MinAvailSwapPct),
		)
	}
	return true
}

func (t *Manager) isOverloaded(stats node.Stats) bool {
	if (t.nodeConfig.MinAvailMemPct > 0) && (stats.MemAvailPct < t.nodeConfig.MinAvailMemPct) {
		return true
	}
	if (t.nodeConfig.MinAvailSwapPct > 0) && (stats.SwapAvailPct < t.nodeConfig.MinAvailSwapPct) {
		return true
	}
	return false
}

func (t *Manager) refreshSanPaths() {
	paths, err := san.GetPaths()
	if err != nil {
		t.log.Errorf("get san paths: %s", err)
		return
	}
	localNodeInfo := t.cacheNodesInfo[t.localhost]
	localNodeInfo.Paths = append(san.Paths{}, paths...)
	t.cacheNodesInfo[t.localhost] = localNodeInfo
	t.publisher.Pub(&msgbus.NodeOsPathsUpdated{Node: t.localhost, Value: paths}, t.labelLocalhost)
}

func (t *Manager) onDaemonListenerUpdated(m *msgbus.DaemonListenerUpdated) {
	if m.Value.State == "stopped" {
		// Don't update nodes info file when peer listener is stopped
		// TODO: verify the skip update nodes info file rule
		nodeInfo := t.cacheNodesInfo[m.Node]
		nodeInfo.Lsnr.UpdatedAt = m.Value.UpdatedAt
		nodeInfo.Lsnr.State = m.Value.State
		return
	}
	nodeInfo := t.cacheNodesInfo[m.Node]
	nodeInfo.Lsnr = m.Value
	t.cacheNodesInfo[m.Node] = nodeInfo
	t.saveNodesInfo()
}

func (t *Manager) onPeerNodeConfigUpdated(m *msgbus.NodeConfigUpdated) {
	peerNodeInfo := t.cacheNodesInfo[m.Node]
	peerNodeInfo.Env = m.Value.Env
	t.cacheNodesInfo[m.Node] = peerNodeInfo
	t.saveNodesInfo()
	t.checkPRKey()
	t.refreshNodeIssues()
}

func (t *Manager) onPeerNodeOsPathsUpdated(m *msgbus.NodeOsPathsUpdated) {
	peerNodeInfo := t.cacheNodesInfo[m.Node]
	peerNodeInfo.Paths = m.Value
	t.cacheNodesInfo[m.Node] = peerNodeInfo
	t.saveNodesInfo()
}

func (t *Manager) onPeerNodeLabelsUpdated(m *msgbus.NodeLabelsUpdated) {
	peerNodeInfo := t.cacheNodesInfo[m.Node]
	changed := !maps.Equal(peerNodeInfo.Labels, m.Value)
	peerNodeInfo.Labels = m.Value
	t.cacheNodesInfo[m.Node] = peerNodeInfo
	t.saveNodesInfo()
	if changed {
		t.publisher.Pub(&msgbus.NodeLabelsCommited{Node: m.Node, Value: m.Value.DeepCopy()}, t.labelLocalhost)
	}
}

// onNodeStatusGenUpdates updates the localhost node status gen from daemondata
// msgbus.NodeStatusGenUpdates publication. It is daemondata that is responsible for
// localhost gens management. The value stored here is lazy updated for debug.
// We must not publish a msgbus.NodeStatusUpdated to avoid ping pong nmon<->data
func (t *Manager) onNodeStatusGenUpdates(m *msgbus.NodeStatusGenUpdates) {
	gens := make(node.Gen)
	for k, v := range m.Value {
		gens[k] = v
	}
	t.nodeStatus.Gen = gens
}

func (t *Manager) saveNodesInfo() {
	if err := nodesinfo.Save(t.cacheNodesInfo); err != nil {
		t.log.Errorf("save nodes info: %s", err)
	} else {
		t.log.Infof("saved nodes info %s", t.cacheNodesInfo.Keys())
	}
}

func (t *Manager) publishNodeStatus() {
	node.StatusData.Set(t.localhost, t.nodeStatus.DeepCopy())
	t.publisher.Pub(&msgbus.NodeStatusUpdated{Node: t.localhost, Value: *t.nodeStatus.DeepCopy()}, t.labelLocalhost)
}

// bootstrapConfig initializes the node configuration and generates or retrieves
// the node persistent reservation key if necessary.
func (t *Manager) bootstrapConfig() error {
	n, err := object.NewNode(object.WithVolatile(false))
	if err != nil {
		return err
	}
	t.config = n.MergedConfig()
	nodeConfig := t.getNodeConfig()
	if nodeConfig.PRKey != "" {
		t.log.Tracef("node prkey %s", nodeConfig.PRKey)
		return nil
	}
	prKey, err := n.PRKey()
	if err != nil {
		return fmt.Errorf("unable to initialize node prkey, %w", err)
	}
	t.log.Infof("initialized node prkey: %s", prKey)
	return nil
}

func (t *Manager) loadConfig() error {
	n, err := object.NewNode(object.WithVolatile(true))
	if err != nil {
		return err
	}
	t.config = n.MergedConfig()
	t.nodeConfig = t.getNodeConfig()
	t.loadPoolInterval.Store(int64(t.nodeConfig.LoadPoolInterval))
	t.checkCert()
	t.nodeConfig.Issues = t.nodeIssues(t.nodeConfig)
	localNodeInfo := t.cacheNodesInfo[t.localhost]
	localNodeInfo.Labels = t.nodeConfig.Labels
	localNodeInfo.Env = t.nodeConfig.Env

	if lsnr := daemonsubsystem.DataListener.Get(t.localhost); lsnr != nil {
		localNodeInfo.Lsnr = *lsnr
	}
	t.cacheNodesInfo[t.localhost] = localNodeInfo
	return nil
}

func (t *Manager) loadConfigAndPublish() error {
	prevNodeConfig := t.nodeConfig

	if err := t.loadConfig(); err != nil {
		return err
	}

	if stats := node.StatsData.GetByNode(t.localhost); stats != nil && stats.MemTotalMB != 0 {
		t.updateIsOverloadedAndPublish(*stats)
	}

	var labelsChanged, pathsChanged bool
	localNodeInfo := t.cacheNodesInfo[t.localhost]

	if diff := xmap.Diff(prevNodeConfig.Labels, t.nodeConfig.Labels); diff != "" {
		labelsChanged = true
		t.log.Infof("labels changed: %s", diff)
	}
	paths := node.OsPathsData.GetByNode(t.localhost)
	if paths == nil {
		paths = &san.Paths{}
	}
	if diff := paths.Diff(localNodeInfo.Paths); diff != "" {
		node.OsPathsData.Set(t.localhost, localNodeInfo.Paths.DeepCopy())
		pathsChanged = true
		t.log.Infof("paths changed: %s", diff)
	}
	if labelsChanged || pathsChanged {
		t.saveNodesInfo()
	}
	if !prevNodeConfig.Equal(t.nodeConfig) {
		node.ConfigData.Set(t.localhost, t.nodeConfig.DeepCopy())
		t.publisher.Pub(&msgbus.NodeConfigUpdated{Node: t.localhost, Value: t.nodeConfig}, t.labelLocalhost)
		if prevNodeConfig.PRKey != t.nodeConfig.PRKey {
			t.prKeyPeers = nil
		}
		t.checkPRKey()
	}

	if labelsChanged {
		t.publisher.Pub(&msgbus.NodeLabelsUpdated{Node: t.localhost, Value: localNodeInfo.Labels.DeepCopy()}, t.labelLocalhost)
		t.publisher.Pub(&msgbus.NodeLabelsCommited{Node: t.localhost, Value: localNodeInfo.Labels.DeepCopy()}, t.labelLocalhost)
	}
	if pathsChanged {
		t.publisher.Pub(&msgbus.NodeOsPathsUpdated{Node: t.localhost, Value: *localNodeInfo.Paths.DeepCopy()}, t.labelLocalhost)
	}

	// A configuration change may change the speaker, as the nodes of the
	// cluster config.
	t.updateSpeakerAndPublish()

	t.requestLoadPools()
	return nil
}

func (t *Manager) loadPools() {
	n, err := object.NewNode(object.WithVolatile(true))
	if err != nil {
		t.log.Warnf("load pools status: %s", err)
		return
	}
	renewed := make(map[string]any)

	var renewedMu sync.Mutex
	var wg sync.WaitGroup

	renew := func(p pool.Pooler) {
		defer wg.Done()

		ctx, cancel := context.WithTimeout(t.ctx, 10*time.Second)
		defer cancel()

		poolName := p.Name()
		data := pool.GetStatus(ctx, p, true)

		if ctx.Err() != nil {
			t.log.Warnf("loading pool '%s' status: %s", poolName, ctx.Err())
			return
		}
		t.log.Debugf("pool '%s' status loaded", poolName)

		renewedMu.Lock()
		renewed[poolName] = nil
		renewedMu.Unlock()

		// The status is new and only read from now on: the cache and the
		// message share it, as their readers change neither.
		pool.StatusData.Set(poolName, t.localhost, &data)
		t.publisher.Pub(&msgbus.NodePoolStatusUpdated{Node: t.localhost, Name: poolName, Value: data}, t.labelLocalhost)

	}
	for _, p := range n.Pools() {
		wg.Add(1)
		go renew(p)
	}

	wg.Wait()
	for _, e := range pool.StatusData.GetByNode(t.localhost) {
		renewedMu.Lock()
		_, ok := renewed[e.Name]
		renewedMu.Unlock()
		if !ok {
			pool.StatusData.Unset(e.Name, t.localhost)
			t.publisher.Pub(&msgbus.NodePoolStatusDeleted{Node: t.localhost, Name: e.Name}, t.labelLocalhost)
		}
	}
}
