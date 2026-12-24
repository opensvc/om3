// Package icfg is responsible for local instance.Config
//
// instConfig are created by daemon discover.
// It provides the cluster data at cluster.node.<localhost>.instance.<path>.config
// It reloads config updates:
//   - for not cluster config
//   - when on ConfigFileUpdated is fired
//   - when on InstanceConfigUpdated for local cluster is fired (scope may need refresh)
//   - for cluster config
//   - when on ClusterConfigUpdated for local node is fired
//
// The worker routine is terminated when ConfigFileUpdated is fired, or
// when daemon discover context is done.
package icfg

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/opensvc/om3/v3/core/clusternode"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/placement"
	"github.com/opensvc/om3/v3/core/pool"
	"github.com/opensvc/om3/v3/core/priority"
	"github.com/opensvc/om3/v3/core/resourceset"
	"github.com/opensvc/om3/v3/core/schedule"
	"github.com/opensvc/om3/v3/core/topology"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/daemon/daemonctx"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/file"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/key"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/pubsub"
)

type (
	Manager struct {
		path         naming.Path
		configure    object.Configurer
		filename     string
		log          *plog.Logger
		lastMtime    time.Time
		localhost    string
		forceRefresh bool

		// nodePullConfig is what the images the resources prefetch
		// were evaluated with, of the config of the node: nil for an
		// object with no container resource, which no change of the
		// node config refreshes.
		nodePullConfig *nodePullConfig

		// pubLabel is the list of labels for this icfg publications (path and node)
		pubLabel  []pubsub.Label
		published bool
		publisher pubsub.Publisher
		sub       *pubsub.Subscription

		instanceConfig           instance.Config
		instanceMonitorCtx       context.Context
		isInstanceMonitorStarted bool

		// ctx is a context created from parent context
		ctx context.Context
		// cancel is a cancel func for icfg, used to stop ifg if error occurs
		cancel context.CancelFunc
	}

	// volPoolCharger is implemented by a volume, and says what it takes of pools
	// other than the one that served it.
	volPoolCharger interface {
		PoolCharges() map[string]int64
	}
)

var (
	clusterPath = naming.Path{Name: "cluster", Kind: naming.KindCcfg}

	errConfigFileCheck = errors.New("config file check")

	// standbyDefaultRestart defines the default minimum restart threshold for
	// standby resources.
	standbyDefaultRestart = 2

	keyApp              = key.New("DEFAULT", "app")
	keyID               = key.New("DEFAULT", "id")
	keyChildren         = key.New("DEFAULT", "children")
	keyDisable          = key.New("DEFAULT", "disable")
	keyEnv              = key.New("DEFAULT", "env")
	keyFlexMax          = key.New("DEFAULT", "flex_max")
	keyFlexMin          = key.New("DEFAULT", "flex_min")
	keyFlexTarget       = key.New("DEFAULT", "flex_target")
	keyMonitorAction    = key.New("DEFAULT", "monitor_action")
	keyNodes            = key.New("DEFAULT", "nodes")
	keyDRPNodes         = key.New("DEFAULT", "drpnodes")
	keyOrchestrate      = key.New("DEFAULT", "orchestrate")
	keyParents          = key.New("DEFAULT", "parents")
	keyPool             = key.New("DEFAULT", "pool")
	keyPlacement        = key.New("DEFAULT", "placement")
	keyPreMonitorAction = key.New("DEFAULT", "pre_monitor_action")
	keyWaitSyncsTimeout = key.New("DEFAULT", "wait_syncs_timeout")
	keyStartTimeout     = key.New("DEFAULT", "start_timeout")
	keyTimeout          = key.New("DEFAULT", "timeout")
	keyPriority         = key.New("DEFAULT", "priority")
	keySize             = key.New("DEFAULT", "size")
	keyTopology         = key.New("DEFAULT", "topology")
	keyStonith          = key.New("DEFAULT", "stonith")
	keyProvision        = key.New("DEFAULT", "provision")
	keyUnprovision      = key.New("DEFAULT", "unprovision")

	keyHardAffinity     = key.New("DEFAULT", "hard_affinity")
	keyHardAntiAffinity = key.New("DEFAULT", "hard_anti_affinity")
	keySoftAffinity     = key.New("DEFAULT", "soft_affinity")
	keySoftAntiAffinity = key.New("DEFAULT", "soft_anti_affinity")
)

// Start launch goroutine instConfig worker for a local instance config
func Start(parent context.Context, p naming.Path, filename string, svcDiscoverCmd chan<- any) error {
	localhost := hostname.Hostname()
	ctx, cancel := context.WithCancel(parent)

	t := &Manager{
		instanceConfig: instance.Config{Path: p},
		path:           p,
		localhost:      localhost,
		forceRefresh:   false,
		publisher:      pubsub.PubFromContext(ctx),
		filename:       filename,

		ctx:    ctx,
		cancel: cancel,

		log: naming.LogWithPath(plog.NewDefaultLogger(), p).
			Attr("pkg", "daemon/icfg").
			WithPrefix("daemon: icfg: " + p.String() + ": "),

		pubLabel: []pubsub.Label{
			{"namespace", p.Namespace},
			{"path", p.String()},
			{"node", localhost},
		},
	}

	if err := t.setConfigure(); err != nil {
		return err
	}

	t.startSubscriptions()

	go func() {
		t.log.Tracef("starting")
		defer t.log.Tracef("stopped")
		defer func() {
			cancel()
			if err := t.sub.Stop(); err != nil && !errors.Is(err, context.Canceled) {
				t.log.Errorf("subscription stop: %s", err)
			}
			t.done(parent, svcDiscoverCmd)
		}()
		t.worker()
	}()

	return nil
}

func (t *Manager) startSubscriptions() {
	clusterPathString := clusterPath.String()

	labelPath := pubsub.Label{"path", t.path.String()}
	labelPathCluster := pubsub.Label{"path", clusterPathString}
	labelLocalhost := pubsub.Label{"node", t.localhost}

	t.sub = pubsub.SubFromContext(t.ctx, "daemon.icfg "+t.path.String())
	// One operation of the bus for all the filters: see pubsub.Subscription.AddFilters.
	var filters pubsub.Filters
	filters.Add(&msgbus.AuditStart{})
	filters.Add(&msgbus.AuditStop{})
	filters.Add(&msgbus.ConfigFileRemoved{}, labelPath)
	if t.path.String() != clusterPathString {
		filters.Add(&msgbus.ConfigFileUpdated{}, labelPath)

		// the scope value may depend on cluster nodes values: *, clusternodes ...
		// so we must also watch for cluster config updates to configFileCheckRefresh non cluster instance config scope
		filters.Add(&msgbus.InstanceConfigUpdated{}, labelPathCluster, labelLocalhost)
		filters.Add(&msgbus.NodeLabelsCommited{})

		// the images the resources prefetch depend on the engine of
		// the node and on its prefetch default, so we must also watch
		// for the config updates of the local node.
		if t.path.Kind == naming.KindSvc {
			filters.Add(&msgbus.NodeConfigUpdated{}, labelLocalhost)
		}

		// what an object claims of the cpu and memory depends on the
		// default caps of its namespace claims, so we must also watch for
		// its namespace config updates.
		if t.path.Namespace != naming.NsRoot && t.path.Kind != naming.KindNscfg {
			nscfgPath := naming.Path{Namespace: t.path.Namespace, Kind: naming.KindNscfg, Name: "namespace"}
			filters.Add(&msgbus.InstanceConfigUpdated{}, pubsub.Label{"path", nscfgPath.String()}, labelLocalhost)
		}
	} else {
		// Special note for cluster instance config: we don't subscribe for ConfigFileUpdated, instead we subscribe for
		// ClusterConfigUpdated.
		// The cluster instance config scope is computed from cached cluster nodes.
		// cached cluster nodes is updated by ccfg on ConfigFileUpdated event:
		//     on ConfigFileUpdated -> update cached cluster nodes -> publish ClusterConfigUpdated
		// So watch ConfigFileUpdated is replaced by ClusterConfigUpdated to ensure sequence:
		//     ccfg: ConfigFileUpdated =>  - update cached cluster nodes
		//                                 - ClusterConfigUpdated
		//     icfg:                         ClusterConfigUpdated         => cluster InstanceConfigUpdated
		filters.Add(&msgbus.ClusterConfigUpdated{}, labelLocalhost)
	}
	t.sub.AddFilters(filters)
	t.sub.Start()
}

// worker watch for local instConfig config file updates until file is removed
func (t *Manager) worker() {
	t.attachActiveAuditIfAny()

	// do once what we do later on msgbus.ConfigFileUpdated
	if err := t.configFileCheck(); err != nil {
		t.log.Tracef("initial: %s", err)
		return
	}
	defer t.delete()

	t.log.Tracef("started")
	for {
		select {
		case <-t.ctx.Done():
			return
		case i := <-t.sub.C:
			switch c := i.(type) {
			case *msgbus.AuditStart:
				t.log.HandleAuditStart(c.Q, c.Subsystems, "icfg", "icfg:"+t.path.String())
			case *msgbus.AuditStop:
				t.log.HandleAuditStop(c.Q, c.Subsystems, "icfg", "icfg:"+t.path.String())
			case *msgbus.ClusterConfigUpdated:
				t.onClusterConfigUpdated()
			case *msgbus.ConfigFileRemoved:
				t.onConfigFileRemoved()
			case *msgbus.ConfigFileUpdated:
				t.onConfigFileUpdated()
			case *msgbus.InstanceConfigUpdated:
				if c.Path.Kind == naming.KindNscfg {
					t.onLocalNamespaceInstanceConfigUpdated()
				} else {
					t.onLocalClusterInstanceConfigUpdated()
				}
			case *msgbus.NodeLabelsCommited:
				t.onNodeLabelsCommited()
			case *msgbus.NodeConfigUpdated:
				t.onLocalNodeConfigUpdated(c)
			}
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
	t.log.HandleAuditStart(sess.Q, sess.Subsystems, "icfg", "icfg:"+t.path.String())
}

func (t *Manager) configFileCheckRefresh(force bool) error {
	if force {
		t.forceRefresh = true
	}
	err := t.configFileCheck()
	if err != nil {
		t.log.Tracef("refresh: %s", err)
		t.cancel()
	}
	return err
}

func (t *Manager) onClusterConfigUpdated() {
	t.log.Tracef("cluster config updated => refresh")
	_ = t.configFileCheckRefresh(true)
}

func (t *Manager) onConfigFileUpdated() {
	t.log.Debugf("config file updated => refresh if csum changed")
	_ = t.configFileCheckRefresh(false)
}

func (t *Manager) onLocalClusterInstanceConfigUpdated() {
	t.log.Tracef("cluster instance config changed => refresh")
	_ = t.configFileCheckRefresh(true)
}

func (t *Manager) onLocalNamespaceInstanceConfigUpdated() {
	t.log.Tracef("namespace instance config changed => refresh")
	_ = t.configFileCheckRefresh(true)
}

func (t *Manager) onNodeLabelsCommited() {
	t.log.Tracef("node labels changed => refresh")
	_ = t.configFileCheckRefresh(true)
}

// onLocalNodeConfigUpdated refreshes the instance config when the node
// changed what the images its resources prefetch are evaluated with: its
// engine, or its prefetch default. The other changes of the node config, and
// the ones of the peers, change nothing of an instance config.
func (t *Manager) onLocalNodeConfigUpdated(c *msgbus.NodeConfigUpdated) {
	if c.Node != t.localhost || !t.nodeConfigChangesPulls(c.Value) {
		return
	}
	t.log.Tracef("node engine or prefetch default changed => refresh")
	_ = t.configFileCheckRefresh(true)
}

// nodeConfigChangesPulls says whether the images the resources prefetch are
// to be evaluated again with the config of the node: the object has
// container resources, and the config is not the one they were evaluated
// with.
func (t *Manager) nodeConfigChangesPulls(cfg node.Config) bool {
	return t.nodePullConfig != nil && *t.nodePullConfig != nodePullConfigOf(cfg)
}

func (t *Manager) onConfigFileRemoved() {
	t.cancel()
}

// updateConfig update iConfig.cfg when newConfig differ from iConfig.cfg
func (t *Manager) updateConfig(newConfig *instance.Config) {
	if instance.ConfigEqual(&t.instanceConfig, newConfig) {
		t.log.Tracef("no update required")
		return
	}
	if !t.published {
		t.publisher.Pub(&msgbus.ObjectCreated{Path: t.path, Node: t.localhost}, t.pubLabel...)
	}
	t.instanceConfig = *newConfig
	instance.ConfigData.Set(t.path, t.localhost, newConfig.DeepCopy())
	t.publisher.Pub(&msgbus.InstanceConfigUpdated{Path: t.path, Node: t.localhost, Value: *newConfig.DeepCopy()}, t.pubLabel...)
	t.log.Debugf("new config published")
	t.published = true
}

// configFileCheck verify if config file has been changed
//
//		if config file absent cancel worker
//		if updated time or checksum has changed:
//	       reload load config
//		   updateConfig
//
//		when localhost is not anymore in scope then ends worker
func (t *Manager) configFileCheck() error {
	mtime := file.ModTime(t.filename)
	if mtime.IsZero() {
		t.log.Infof("the config file mtime is zero")
		return errConfigFileCheck
	}
	if mtime.Equal(t.lastMtime) && !t.forceRefresh {
		t.log.Tracef("the config file mtime has not changed, keep the cached icfg")
		return nil
	}
	checksum, err := file.MD5(t.filename)
	if err != nil {
		t.log.Infof("the config file md5sum failed: %s", err)
		return errConfigFileCheck
	}
	if err := t.setConfigure(); err != nil {
		return errConfigFileCheck
	}
	t.forceRefresh = false
	cf := t.configure.Config()
	scope, err := t.getScope(cf)
	if err != nil {
		t.log.Errorf("the config file scope evaluation failed: %s", err)
		return errConfigFileCheck
	}
	if len(scope) == 0 {
		t.log.Infof("the config file scope is empty")
		return errConfigFileCheck
	}
	newMtime := file.ModTime(t.filename)
	if newMtime.IsZero() {
		t.log.Infof("the config file mtime has changed to zero")
		return errConfigFileCheck
	}
	if !newMtime.Equal(mtime) {
		t.log.Infof("the config file mtime changed, rescan after the storm")
		return nil
	}
	if !slices.Contains(scope, t.localhost) {
		t.log.Infof("the local node is not in the config file scope (%s)", strings.Join(scope, ","))
		cfg := t.instanceConfig
		cfg.Scope = scope
		cfg.UpdatedAt = mtime
		msg := msgbus.InstanceConfigFor{
			Path:      t.path,
			Node:      t.localhost,
			Scope:     append([]string{}, cfg.Scope...),
			UpdatedAt: cfg.UpdatedAt,
		}
		if cfg.ActorConfig != nil {
			msg.Orchestrate = cfg.Orchestrate
		}
		t.publisher.Pub(&msg, t.pubLabel...)
		if _, ok := any(t.configure).(object.Actor); ok {
			cfg.ActorConfig = &instance.ActorConfig{
				Orchestrate: t.getOrchestrate(cf),
			}
		}
		return errConfigFileCheck
	}

	cfg := t.instanceConfig
	cfg.ID = cf.GetString(keyID)
	cfg.Checksum = fmt.Sprintf("%x", checksum)
	cfg.Scope = scope
	cfg.UpdatedAt = mtime
	cfg.Priority = t.getPriority(cf)
	cfg.Labels = cf.SectionMap("labels")
	if t.path.Kind == naming.KindVol {
		cfg.VolConfig = &instance.VolConfig{
			Pool: pool.RefName(cf.GetString(keyPool), t.path.Namespace),
		}
		if szPtr := cf.GetSize(keySize); szPtr != nil {
			cfg.Size = *szPtr
		}
		// What the volume takes of other pools is read from what it is made
		// of, so it is answered by the object and not by a keyword. It is
		// published with the configuration because that is where a claim
		// reads what a namespace holds, and a claim is weighed before
		// anything is provisioned.
		if charger, ok := any(t.configure).(volPoolCharger); ok {
			cfg.VolConfig.Charges = charger.PoolCharges()
		}
	}
	cfg.DataStore = dataStoreConfig(t.path.Kind, cf)
	cfg.Registry = registryConfig(t.path.Kind, cf)
	cfg.Store = storeConfig(t.path.Kind, cf)
	if _, ok := any(t.configure).(object.Actor); ok {
		cfg.ActorConfig = &instance.ActorConfig{
			App:                 cf.GetString(keyApp),
			Children:            t.getChildren(cf),
			DRPNodes:            t.getDRPNodes(cf),
			Env:                 cf.GetString(keyEnv),
			IsDisabled:          cf.GetBool(keyDisable),
			MonitorAction:       t.getMonitorAction(cf),
			Orchestrate:         t.getOrchestrate(cf),
			Parents:             t.getParents(cf),
			PreMonitorAction:    cf.GetString(keyPreMonitorAction),
			PlacementPolicy:     t.getPlacementPolicy(cf),
			Resources:           t.getResources(cf),
			Subsets:             t.getSubsets(cf),
			Topology:            t.getTopology(cf),
			Stonith:             cf.GetBool(keyStonith),
			ProvisionDisabled:   !cf.GetBool(keyProvision),
			UnprovisionDisabled: !cf.GetBool(keyUnprovision),
			HardAffinity:        t.getPaths(cf, keyHardAffinity),
			HardAntiAffinity:    t.getPaths(cf, keyHardAntiAffinity),
			SoftAffinity:        t.getPaths(cf, keySoftAffinity),
			SoftAntiAffinity:    t.getPaths(cf, keySoftAntiAffinity),
			Uses:                t.getUses(cf),
		}
		if d := cf.GetDuration(keyWaitSyncsTimeout); d != nil {
			cfg.ActorConfig.WaitSyncsTimeout = *d
		}
		if d := cf.GetDuration(keyStartTimeout); d != nil {
			cfg.ActorConfig.StartTimeout = *d
		} else if d := cf.GetDuration(keyTimeout); d != nil {
			cfg.ActorConfig.StartTimeout = *d
		}
		if cfg.Topology == topology.Flex {
			instanceCount := len(scope)
			flexMin := t.getFlexMin(cf, instanceCount)
			flexMax := t.getFlexMax(cf, flexMin, instanceCount)
			flexTarget := t.getFlexTarget(cf, flexMin, flexMax)
			cfg.ActorConfig.Flex = &instance.FlexConfig{
				Min:    flexMin,
				Max:    flexMax,
				Target: flexTarget,
			}
		}
		if claimer, ok := any(t.configure).(object.ComputeClaimer); ok {
			if claims, err := claimer.ComputeClaims(); err != nil {
				t.log.Warnf("compute claims: %s", err)
			} else {
				cfg.ActorConfig.Claims = claims
			}
		}
		t.setHolds(cfg.ActorConfig.Resources)
		t.setPulls(cfg.ActorConfig.Resources)
	}
	// The jobs of the object, an actor's, or the push of an array object,
	// which is no actor.
	if scheduler, ok := any(t.configure).(interface{ Schedules() schedule.Table }); ok {
		cfg.Schedules = make([]schedule.Config, 0)
		for _, e := range scheduler.Schedules() {
			cfg.Schedules = append(cfg.Schedules, e.Config)
		}
	}

	t.lastMtime = mtime
	t.updateConfig(&cfg)
	return nil
}

// getScope return sorted scopes for object
//
// depending on object kind
// Ccfg => cluster.nodes
// else => eval DEFAULT.nodes
func (t *Manager) getScope(cf *xconfig.T) (scope []string, err error) {
	switch t.path.Kind {
	case naming.KindCcfg:
		scope = clusternode.Get()
	default:
		var evalNodes interface{}
		evalNodes, err = cf.Eval(keyNodes)
		if err != nil {
			t.log.Errorf("eval DEFAULT.nodes: %s", err)
			return
		}
		scope = evalNodes.([]string)
	}
	return
}

// getDRPNodes returns the disaster recovery nodes of the object, in the
// order DEFAULT.drpnodes lists them, or nil when it lists none.
func (t *Manager) getDRPNodes(cf *xconfig.T) []string {
	v, err := cf.Eval(keyDRPNodes)
	if err != nil {
		t.log.Warnf("eval DEFAULT.drpnodes: %s", err)
		return nil
	}
	if l, ok := v.([]string); ok && len(l) > 0 {
		return l
	}
	return nil
}

func (t *Manager) getMonitorAction(cf *xconfig.T) []instance.MonitorAction {
	l := make([]instance.MonitorAction, 0)
	for _, s := range cf.GetStrings(keyMonitorAction) {
		l = append(l, instance.MonitorAction(s))
	}
	return l
}

func (t *Manager) getChildren(cf *xconfig.T) naming.Relations {
	l := cf.GetStrings(keyChildren)
	return naming.ParseRelations(l, t.path.Namespace)
}

// getPaths returns the object paths the keyword k lists, a name alone being
// a svc of the object namespace.
func (t *Manager) getPaths(cf *xconfig.T, k key.T) naming.Paths {
	var l naming.Paths
	for _, s := range cf.GetStrings(k) {
		p, err := naming.ParsePathOf(s, t.path.Namespace)
		if err != nil {
			t.log.Warnf("%s: %s: %s", k, s, err)
			continue
		}
		l = append(l, p)
	}
	return l
}

func (t *Manager) getParents(cf *xconfig.T) naming.Relations {
	l := cf.GetStrings(keyParents)
	return naming.ParseRelations(l, t.path.Namespace)
}

func (t *Manager) getPlacementPolicy(cf *xconfig.T) placement.Policy {
	s := cf.GetString(keyPlacement)
	return placement.NewPolicy(s)
}

func (t *Manager) getTopology(cf *xconfig.T) topology.T {
	s := cf.GetString(keyTopology)
	return topology.New(s)
}

func (t *Manager) getOrchestrate(cf *xconfig.T) string {
	s := cf.GetString(keyOrchestrate)
	return s
}

func (t *Manager) getSubsets(cf *xconfig.T) map[string]instance.SubsetConfig {
	m := make(map[string]instance.SubsetConfig)
	for _, s := range cf.SectionStrings() {
		if name := resourceset.SubsetSectionToName(s); name == "" {
			continue
		}
		k := key.New(s, "parallel")
		m[s] = instance.SubsetConfig{
			Parallel: cf.GetBool(k),
		}
	}
	return m
}

// setHolds sets the values the resources of the object hold on this node,
// evaluated from the configuration alone: what references a resource's run
// time state, as its exposed devices, is held by that resource.
func (t *Manager) setHolds(m instance.ResourceConfigs) {
	oc, err := object.NewConfigurer(t.path, object.WithVolatile(true), object.WithStaticReferences())
	if err != nil {
		t.log.Warnf("holds: %s", err)
		return
	}
	for _, h := range object.Holds(t.path, oc, []string{t.localhost}) {
		rcfg := m[h.RID]
		rcfg.Holds = append(rcfg.Holds, h.Hold)
		rcfg.IsShared = rcfg.IsShared || h.Cluster
		m[h.RID] = rcfg
	}
}

// keyNodeImagePrefetch is the prefetch default of the node, in its config
// merged over the one of the cluster.
var keyNodeImagePrefetch = key.New("node", "image_prefetch")

// nodePullConfig is what the images the resources prefetch are evaluated
// with, of the config of the node.
type nodePullConfig struct {
	oci           string
	imagePrefetch bool
}

func nodePullConfigOf(cfg node.Config) nodePullConfig {
	return nodePullConfig{oci: cfg.OCI, imagePrefetch: cfg.ImagePrefetch}
}

// setPulls sets the images the container resources of the object prefetch
// on this node, the ones their start would run: evaluated as an action
// evaluates them, with the engine and the prefetch default of the node. A
// resource whose image evaluates to none prefetches none, and is logged.
func (t *Manager) setPulls(m instance.ResourceConfigs) {
	t.nodePullConfig = nil
	hasContainer := false
	for rid := range m {
		if strings.HasPrefix(rid, "container#") {
			hasContainer = true
			break
		}
	}
	if !hasContainer {
		// No resource to read the config of the node for, and no
		// update of it to follow.
		return
	}
	n, err := object.NewNode(object.WithVolatile(true))
	if err != nil {
		t.log.Warnf("pulls: %s", err)
		return
	}
	// The node config the pulls were evaluated with, as the node monitor
	// publishes it: an update saying the same refreshes nothing.
	t.nodePullConfig = &nodePullConfig{
		oci:           n.OCIEngine(),
		imagePrefetch: n.MergedConfig().GetBool(keyNodeImagePrefetch),
	}
	pulls, unevaluated := object.Pulls(t.path, t.configure, n)
	for rid, pull := range pulls {
		rcfg, ok := m[rid]
		if !ok {
			continue
		}
		rcfg.Pull = &pull
		m[rid] = rcfg
	}
	if len(unevaluated) > 0 {
		t.log.Warnf("no image prefetch for %s: the image keyword evaluates to no image on this node", strings.Join(unevaluated, ", "))
	}
}

func (t *Manager) getResources(cf *xconfig.T) instance.ResourceConfigs {
	m := make(instance.ResourceConfigs, 0)
	standbys := object.StandbyOf(cf, "")
	for _, section := range cf.SectionStrings() {
		switch section {
		case "env", "labels", "DEFAULT":
			continue
		}
		if resourceset.IsSubsetSection(section) {
			continue
		}
		restart := cf.GetInt(key.New(section, "restart"))
		_, isStandby := standbys[section]
		if isStandby && restart < standbyDefaultRestart {
			restart = standbyDefaultRestart
		}
		m[section] = instance.ResourceConfig{
			RestartDelay: cf.GetDuration(key.New(section, "restart_delay")),
			Restart:      restart,
			IsDisabled:   cf.GetBool(key.New(section, "disable")),
			IsMonitored:  cf.GetBool(key.New(section, "monitor")),
			IsStandby:    isStandby,
			Uses:         t.getSectionUses(cf, section),
		}
	}
	return m
}

func (t *Manager) getPriority(cf *xconfig.T) priority.T {
	s := cf.GetInt(keyPriority)
	return priority.T(s)
}

func (t *Manager) getFlexMin(cf *xconfig.T, maxInstanceCount int) int {
	var minInstanceCount int

	switch t.path.Kind {
	case naming.KindSvc:
		minInstanceCount = 1
	case naming.KindVol:
		minInstanceCount = 0
	default:
		return 0
	}

	i, err := cf.GetIntStrict(keyFlexMin)
	if err != nil {
		t.log.Warnf("get flex_min value: %s", err)
		return minInstanceCount
	}
	if i < minInstanceCount {
		t.log.Warnf("increase flex_min value %d to %d", i, minInstanceCount)
		return minInstanceCount
	}
	if i > maxInstanceCount {
		t.log.Warnf("decrease flex_min value %d to the instance count %d", i, maxInstanceCount)
		return maxInstanceCount
	}
	return i
}

func (t *Manager) getFlexMax(cf *xconfig.T, minInstanceCount, maxInstanceCount int) int {
	switch t.path.Kind {
	case naming.KindSvc, naming.KindVol:
		i, err := cf.GetIntStrict(keyFlexMax)
		if err != nil {
			t.log.Warnf("get flex_max value: %s", err)
			return maxInstanceCount
		}
		if i < minInstanceCount {
			t.log.Warnf("increase flex_max value %d to %d", i, minInstanceCount)
			return minInstanceCount
		}
		if i > maxInstanceCount {
			t.log.Warnf("decrease flex_max value %d to %d", i, maxInstanceCount)
			return maxInstanceCount
		}
		return i
	default:
		return 0
	}
}

func (t *Manager) getFlexTarget(cf *xconfig.T, minInstanceCount, maxInstanceCount int) (target int) {
	switch t.path.Kind {
	case naming.KindSvc, naming.KindVol:
		i, err := cf.GetIntStrict(keyFlexTarget)
		if err != nil {
			t.log.Tracef("can't get flex_target value: %s", err)
			return minInstanceCount
		}
		if i < minInstanceCount {
			t.log.Warnf("increase flex_target value %d to %d", i, minInstanceCount)
			return minInstanceCount
		}
		if i > maxInstanceCount {
			t.log.Warnf("decrease flex_target value %d to %d", i, maxInstanceCount)
			return maxInstanceCount
		}
		return i
	default:
		return 0
	}
}

func (t *Manager) setConfigure() error {
	configure, err := object.NewConfigurer(t.path)
	if err != nil {
		t.log.Warnf("configure failed: %s", err)
		return err
	}
	t.configure = configure
	return nil
}

func (t *Manager) delete() {
	if t.published {
		instance.ConfigData.Unset(t.path, t.localhost)
		t.publisher.Pub(&msgbus.InstanceConfigDeleted{Path: t.path, Node: t.localhost}, t.pubLabel...)
	}
}

func (t *Manager) done(parent context.Context, doneChan chan<- any) {
	t.publisher.Pub(&msgbus.InstanceConfigManagerDone{Path: t.path, File: t.filename}, t.pubLabel...)
}
