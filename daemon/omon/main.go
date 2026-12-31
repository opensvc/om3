// Package omon is responsible for of object.Status
//
// It provides the cluster data cluster.objects.<path>
//
// worker ends when context is done or when no more service instance config exist
//
// worker is responsible for local imon startup when local instance config is detected
//
// worker watch on instance status, monitor, config updates to refresh object.Status
package omon

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/core/topology"
	"github.com/opensvc/om3/v3/daemon/daemonctx"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/pubsub"
)

type (
	Manager struct {
		path naming.Path

		isActor bool

		status object.Status

		// imonCancel is the cancel function for the local imon we have started
		// We start imon on local instance config received or exists (when instConfig[o.localhost] is created)
		// We cancel imon when local instance config is deleted (when instConfig[o.localhost] is deleted)
		imonCancel  context.CancelFunc
		imonStarter IMonStarter

		// instStatus is internal cache for nodes instance status.
		//
		//   The map starts with zero value for the instance.Config node that have
		//   been used to create omon.
		//
		//   Then instStatus map is updated from:
		//      * msgbus.InstanceConfigDeleted
		//      * msgbus.InstanceStatusUpdated,
		instStatus map[string]instance.Status

		// instMonitor is internal cache for nodes instance monitor.
		instMonitor map[string]instance.Monitor

		// instConfig tracks the known instance configs.
		// It is used to start imon (when instConfig[o.localhost] is [re]created)
		instConfig map[string]instance.Config

		// instConfigFor has a copy of the latest InstanceConfigFor events where
		// recent InstanceConfigUpdated peers have been removed from scope.
		instConfigFor msgbus.InstanceConfigFor

		// srcEvent is the source event that triggered the object status update
		srcEvent any

		ctx context.Context
		log *plog.Logger

		publisher pubsub.Publisher
		sub       *pubsub.Subscription

		// pubLabel is the list of this imon publication labels
		pubLabel []pubsub.Label

		localhost string

		// orchestrationEnd saves any pending ObjectOrchestrationEnd events from
		// the InstanceMonitorDeleted event.
		// It is used to publish any pending ObjectOrchestrationEnd events that
		// have been lost during purge/delete orchestration.
		orchestrationEnd *msgbus.ObjectOrchestrationEnd

		// nsWatch follows what the namespace holds, for a namespace
		// configuration claiming limits, and is nil otherwise.
		nsWatch *namespaceWatch
		subQS   pubsub.QueueSizer
	}

	IMonStarter interface {
		Start(parent context.Context, p naming.Path, nodes []string) error
	}
)

// Start a goroutine responsible for the status of an object
func Start(ctx context.Context, subQS pubsub.QueueSizer, p naming.Path, cfg instance.Config, imonStarter IMonStarter) error {
	localhost := hostname.Hostname()
	status := object.Status{
		Scope:     cfg.Scope,
		Priority:  cfg.Priority,
		DataStore: cfg.DataStore,
		Registry:  cfg.Registry,
		Store:     cfg.Store,
	}
	if cfg.VolConfig != nil {
		status.VolStatus = &object.VolStatus{
			Pool: cfg.VolConfig.Pool,
			Size: cfg.VolConfig.Size,
		}
	}
	if cfg.ActorConfig != nil {
		status.ActorStatus = &object.ActorStatus{
			Orchestrate:     cfg.ActorConfig.Orchestrate,
			PlacementPolicy: cfg.ActorConfig.PlacementPolicy,
			Topology:        cfg.ActorConfig.Topology,
		}
		if cfg.ActorConfig.Flex != nil {
			status.ActorStatus.Flex = &object.FlexStatus{
				Min:    cfg.Flex.Min,
				Max:    cfg.Flex.Max,
				Target: cfg.Flex.Target,
			}
		}
	}
	t := &Manager{
		path:      p,
		isActor:   cfg.ActorConfig != nil,
		status:    status,
		publisher: pubsub.PubFromContext(ctx),
		// set initial instStatus value for cfg.Nodename to avoid early termination because of len 0 map
		instStatus:  make(map[string]instance.Status),
		instMonitor: make(map[string]instance.Monitor),
		instConfig:  make(map[string]instance.Config),
		ctx:         ctx,
		pubLabel: []pubsub.Label{
			{"namespace", p.Namespace},
			{"path", p.String()},
			{"node", localhost},
		},
		localhost:   localhost,
		subQS:       subQS,
		imonStarter: imonStarter,
		log: naming.LogWithPath(plog.NewDefaultLogger(), p).
			Attr("pkg", "daemon/omon").
			WithPrefix("daemon: omon: " + p.String() + ": "),
	}
	t.startSubscriptions(subQS)

	go func() {
		defer func() {
			if err := t.sub.Stop(); err != nil && !errors.Is(err, context.Canceled) {
				t.log.Warnf("subscription stop: %s", err)
			}
		}()
		t.worker()
	}()
	return nil
}

// startSubscriptions starts the subscriptions for omon.
// For each component Updated subscription, we need a component Deleted subscription to maintain internal cache.
func (t *Manager) startSubscriptions(subQS pubsub.QueueSizer) {
	pathString := t.path.String()

	sub := pubsub.SubFromContext(t.ctx, "daemon.omon "+pathString, subQS)
	// One operation of the bus for all the filters: see pubsub.Subscription.AddFilters.
	var filters pubsub.Filters

	labelPath := pubsub.Label{"path", pathString}
	filters.Add(&msgbus.AuditStart{})
	filters.Add(&msgbus.AuditStop{})

	filters.Add(&msgbus.InstanceMonitorDeleted{}, labelPath)
	filters.Add(&msgbus.InstanceMonitorUpdated{}, labelPath)

	// msgbus.InstanceConfigDeleted is also used to detected msgbus.InstanceStatusDeleted (see forwarded srcEvent to imon)
	filters.Add(&msgbus.InstanceConfigDeleted{}, labelPath)
	filters.Add(&msgbus.InstanceConfigFor{}, labelPath)
	filters.Add(&msgbus.InstanceConfigUpdated{}, labelPath)

	filters.Add(&msgbus.InstanceStatusDeleted{}, labelPath)
	filters.Add(&msgbus.InstanceStatusUpdated{}, labelPath)

	sub.AddFilters(filters)
	sub.Start()
	t.sub = sub
}

func (t *Manager) worker() {
	t.log.Infof("started")
	defer t.log.Infof("done")
	t.attachActiveAuditIfAny()

	// Initiate cache
	for n, v := range instance.MonitorData.GetByPath(t.path) {
		t.instMonitor[n] = *v
	}
	for n, v := range instance.StatusData.GetByPath(t.path) {
		t.instStatus[n] = *v
	}
	for n, v := range instance.ConfigData.GetByPath(t.path) {
		t.instConfig[n] = *v
	}
	if !t.instStatus[t.localhost].UpdatedAt.IsZero() {
		t.srcEvent = &msgbus.InstanceStatusUpdated{Path: t.path, Node: t.localhost, Value: t.instStatus[t.localhost]}
	}

	t.watchNamespace()
	defer t.unwatchNamespace()
	t.updateStatus()

	if localCfg, ok := t.instConfig[t.localhost]; ok && len(localCfg.Scope) > 0 {
		var err error
		cancel, err := t.startInstanceMonitor(localCfg.Scope)
		if err != nil {
			t.log.Errorf("initial startInstanceMonitor: %s", err)
			cancel()
		} else {
			t.imonCancel = cancel
		}
	}

	defer func() {
		if t.imonCancel != nil {
			t.imonCancel()
			t.imonCancel = nil
		}
		t.delete()
	}()
	for {
		// len of instConfigFor.Scope participate in the decision of omon
		// goroutine exit:
		// The omon goroutine doesn't have to return during the transitory period
		// when all object nodes have been replaced. There are no more instance
		// configs, monitors and statuses until the new peer nodes have fetched
		// the config and published the config, monitor or status.
		if len(t.instConfig)+len(t.instStatus)+len(t.instMonitor)+len(t.instConfigFor.Scope) == 0 {
			t.log.Infof("no more instance config, status and monitor")
			return
		}

		t.srcEvent = nil
		select {
		case <-t.ctx.Done():
			return
		case ev := <-t.nsWatch.events():
			t.nsWatch.onEvent(ev)
		case <-t.nsWatch.due():
			t.onNamespaceDue()
		case i := <-t.sub.C:
			switch c := i.(type) {
			case *msgbus.AuditStart:
				t.log.HandleAuditStart(c.Q, c.Subsystems, "omon", "omon:"+t.path.String())
			case *msgbus.AuditStop:
				t.log.HandleAuditStop(c.Q, c.Subsystems, "omon", "omon:"+t.path.String())
			case *msgbus.InstanceMonitorUpdated:
				t.srcEvent = c
				t.instMonitor[c.Node] = c.Value
				t.updateStatus()

			case *msgbus.InstanceMonitorDeleted:
				t.srcEvent = c
				delete(t.instMonitor, c.Node)
				t.updateStatus()
				if c.Node == t.localhost {
					t.orchestrationEnd = c.OrchestrationEnd
				}

			case *msgbus.InstanceStatusDeleted:
				t.srcEvent = c
				delete(t.instStatus, c.Node)
				t.updateStatus()

			case *msgbus.InstanceConfigFor:
				if c.UpdatedAt.After(t.instConfigFor.UpdatedAt) {
					l := make([]string, 0)
					for _, peer := range c.Scope {
						if t.instConfig[peer].UpdatedAt.Before(c.UpdatedAt) {
							// absent or older peer are retained in scope
							l = append(l, peer)
						}
					}
					t.instConfigFor = msgbus.InstanceConfigFor{
						Scope:     l,
						UpdatedAt: c.UpdatedAt,
					}
				}

			case *msgbus.InstanceStatusUpdated:
				t.srcEvent = c
				t.instStatus[c.Node] = c.Value
				t.updateStatus()

			case *msgbus.InstanceConfigUpdated:
				if !c.Value.UpdatedAt.Before(t.instConfigFor.UpdatedAt) {
					if i := slices.Index(t.instConfigFor.Scope, c.Node); i >= 0 {
						t.instConfigFor.Scope = slices.Delete(t.instConfigFor.Scope, i, i+1)
						t.log.Tracef("remaining missing instance config update for nodes (%s)",
							strings.Join(t.instConfigFor.Scope, ","))
					}
				}
				t.status.Priority = c.Value.Priority
				t.status.Scope = c.Value.Scope
				if c.Value.ActorConfig != nil {
					if t.status.ActorStatus == nil {
						t.status.ActorStatus = &object.ActorStatus{
							Orchestrate:     c.Value.Orchestrate,
							PlacementPolicy: c.Value.PlacementPolicy,
							Topology:        c.Value.Topology,
						}
					} else {
						t.status.ActorStatus.Orchestrate = c.Value.Orchestrate
						t.status.ActorStatus.PlacementPolicy = c.Value.PlacementPolicy
						t.status.ActorStatus.Topology = c.Value.Topology
					}

					if c.Value.ActorConfig.Flex != nil {
						t.status.ActorStatus.Flex = &object.FlexStatus{
							Target: c.Value.ActorConfig.Flex.Target,
							Min:    c.Value.ActorConfig.Flex.Min,
							Max:    c.Value.ActorConfig.Flex.Max,
						}
					} else {
						t.status.ActorStatus.Flex = nil
					}
				} else {
					t.status.ActorStatus = nil
				}

				if c.Value.VolConfig != nil {
					t.status.VolStatus = &object.VolStatus{
						Pool: c.Value.Pool,
						Size: c.Value.Size,
					}
				} else {
					t.status.VolStatus = nil
				}
				t.status.DataStore = c.Value.DataStore
				t.status.Registry = c.Value.Registry
				t.status.Store = c.Value.Store

				t.srcEvent = c

				t.instConfig[c.Node] = c.Value

				// update local cache for instance status & monitor from cfg node
				// It will be updated on InstanceStatusUpdated, or InstanceMonitorUpdated
				if c.Node == t.localhost && t.imonCancel == nil && len(c.Value.Scope) > 0 {
					var err error
					cancel, err := t.startInstanceMonitor(c.Value.Scope)
					if err != nil {
						t.log.Errorf("startInstanceMonitor from %+v: %s", c.Value, err)
						cancel()
					} else {
						t.imonCancel = cancel
					}
				}
				if c.Node == t.localhost {
					t.watchNamespace()
				}
				t.updateStatus()

			case *msgbus.InstanceConfigDeleted:
				if c.Node == t.localhost && t.imonCancel != nil {
					t.log.Infof("local instance config deleted: cancel associated imon")
					t.imonCancel()
					t.imonCancel = nil
				}
				delete(t.instConfig, c.Node)
				t.srcEvent = c
				t.updateStatus()
			}
		}
	}
}

func (t *Manager) updateStatus() {
	updateAvailOverall := func() {
		statusAvailCount := make([]int, 128, 128)
		statusOverallCount := make([]int, 128, 128)

		aggregateStatusFailover := func(states []int) status.T {
			switch states[status.Up] {
			case 0:
				return status.Down
			case 1:
				return status.Up
			default:
				return status.Warn
			}
		}
		aggregateStatusFlex := func(states []int) status.T {
			if states[status.Up] == 0 {
				return status.Down
			} else if t.status.Flex == nil {
				// may happen during cluster upgrade with peers without tflex data
				return status.Warn
			} else if states[status.Up] < t.status.Flex.Min {
				return status.Warn
			} else if states[status.Up] > t.status.Flex.Max {
				return status.Warn
			}
			return status.Up
		}
		aggregateStatus := func(states []int) status.T {
			if len(t.instStatus) == 0 {
				return status.NotApplicable
			}
			if len(t.instStatus) == statusAvailCount[status.NotApplicable] {
				return status.NotApplicable
			}
			if states[status.Warn] > 0 {
				return status.Warn
			}
			switch t.status.Topology {
			case topology.Failover:
				return aggregateStatusFailover(states)
			case topology.Flex:
				return aggregateStatusFlex(states)
			default:
				return status.Undef
			}
		}

		for _, instStatus := range t.instStatus {
			statusAvailCount[instStatus.Avail]++
			statusOverallCount[instStatus.Overall]++
		}

		t.status.UpInstancesCount = statusAvailCount[status.Up]

		prev := t.status.Avail
		t.status.Avail = aggregateStatus(statusAvailCount)
		if prev != t.status.Avail {
			t.log.Infof("change avail from %s -> %s", prev, t.status.Avail)
		}

		prev = t.status.Overall
		t.status.Overall = aggregateStatus(statusOverallCount)
		if prev != t.status.Overall {
			t.log.Infof("change overall from %s -> %s", prev, t.status.Overall)
		}
	}

	updateProvisioned := func() {
		prev := t.status.Provisioned
		t.status.Provisioned = provisioned.Undef
		for _, instStatus := range t.instStatus {
			t.status.Provisioned = t.status.Provisioned.And(instStatus.Provisioned)
		}
		if prev != t.status.Provisioned {
			t.log.Infof("change provisioned from %s -> %s", prev, t.status.Provisioned)
		}
	}

	updateFrozen := func() {
		prev := t.status.Frozen
		m := map[bool]int{
			true:  0,
			false: 0,
		}
		for _, instStatus := range t.instStatus {
			m[instStatus.FrozenAt.IsZero()]++
		}
		n := len(t.instStatus)
		switch {
		case n == 0:
			t.status.Frozen = "n/a"
		case n == m[false]:
			t.status.Frozen = "frozen"
		case n == m[true]:
			t.status.Frozen = "unfrozen"
		default:
			t.status.Frozen = "mixed"
		}
		if prev != t.status.Frozen {
			t.log.Infof("change frozen from %s -> %s", prev, t.status.Frozen)
		}
	}

	updatePlacementState := func() {
		t.status.PlacementState = placementState(t.path.Kind, t.status.Avail, t.instMonitor, t.instStatus)
	}

	if t.isActor {
		updateAvailOverall()
		updateProvisioned()
		updateFrozen()
		updatePlacementState()
	}
	t.updateVolUsed()
	t.update()
}

// updateVolUsed sets what a volume holds, the most an instance measured, as
// a listing of the volumes shows it: the instances of a shared volume
// measure the same data, and the one of a volume of a node alone is the one
// holding it.
func (t *Manager) updateVolUsed() {
	if t.status.VolStatus == nil {
		return
	}
	var used *int64
	for _, instStatus := range t.instStatus {
		if instStatus.Usage == nil {
			continue
		}
		if used == nil || instStatus.Usage.Used > *used {
			v := instStatus.Usage.Used
			used = &v
		}
	}
	t.status.VolStatus.Used = used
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
	t.log.HandleAuditStart(sess.Q, sess.Subsystems, "omon", "omon:"+t.path.String())
}

func (t *Manager) delete() {
	object.StatusData.Unset(t.path)
	t.publisher.Pub(&msgbus.ObjectStatusDeleted{Path: t.path, Node: t.localhost}, t.pubLabel...)
	t.publisher.Pub(&msgbus.ObjectDeleted{Path: t.path, Node: t.localhost}, t.pubLabel...)
	t.publisher.Pub(&msgbus.ObjectStatusDone{Path: t.path}, t.pubLabel...)
	if t.orchestrationEnd != nil {
		// Clone event to avoid race:
		//    routine1: Write: Pub() -> util/pubsub.(*Msg).AddLabels()
		//    routine2: Read: daemondata.(*data).forwardEvent() -> daemon/daemondata.marshalEventData()
		ev := *t.orchestrationEnd
		// same as Pub(&msgbus.ObjectOrchestrationEnd
		t.publisher.Pub(&ev, t.pubLabel...)
	}
}

func (t *Manager) update() {
	t.status.UpdatedAt = time.Now()
	value := t.status.DeepCopy()
	object.StatusData.Set(t.path, t.status.DeepCopy())
	t.publisher.Pub(&msgbus.ObjectStatusUpdated{Path: t.path, Node: t.localhost, Value: *value, SrcEv: t.srcEvent}, t.pubLabel...)
}

// startInstanceMonitor starts the monitor of the local instance, and returns
// what stops it. The cancel function is never nil, an error included: the
// callers call it on an error.
func (t *Manager) startInstanceMonitor(scopes []string) (context.CancelFunc, error) {
	if len(t.status.Scope) == 0 {
		return func() {}, errors.New("can't call startInstanceMonitor with empty scope")
	}
	t.log.Infof("starting imon worker...")
	ctx, cancel := context.WithCancel(t.ctx)
	if err := t.imonStarter.Start(ctx, t.path, scopes); err != nil {
		t.log.Errorf("unable to start imon worker: %s", err)
		return cancel, err
	}
	return cancel, nil
}
