package daemonapi

import (
	"context"
	"sort"
	"time"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/pubsub"
)

// configPropagationSafetyTick is how often the propagation of a
// configuration is looked at when no event says it changed. A configuration
// reaches a peer in a quarter of a second, and the events of its instance
// configurations say so as it happens: this only covers what no event says,
// as a node dropping out of the cluster while it is waited for.
var configPropagationSafetyTick = time.Second

// wakeSubscriptionTimeout is the time the bus gives a handler to take an
// event that only wakes its wait up, past which it stops the subscription,
// the wait paced by configPropagationSafetyTick then.
const wakeSubscriptionTimeout = time.Second

// subscribeConfigPropagation subscribes to what changes where the
// configuration of p has landed. It is subscribed before the configuration is
// written, so that no landing happens between the write and the wait.
//
// Its events only wake the wait up, which reads the data of the daemon: the
// subscription has a timeout, an object busy while the configuration is
// written not leaving them to wait for a handler that reads none yet, see
// waitConfigPropagatedTo.
func (a *DaemonAPI) subscribeConfigPropagation(name string, p naming.Path) *pubsub.Subscription {
	sub := a.Bus.Sub(name, pubsub.Timeout(wakeSubscriptionTimeout))
	label := pubsub.Label{"path", p.String()}
	var filters pubsub.Filters
	filters.Add(&msgbus.InstanceConfigUpdated{}, label)
	filters.Add(&msgbus.InstanceConfigDeleted{}, label)
	filters.Add(&msgbus.NodeMonitorDeleted{})
	sub.AddFilters(filters)
	sub.Start()
	return sub
}

// waitConfigPropagated holds until the configuration of p that carries the
// timestamp at has reached every live node of the object, or ctx ends, and
// returns the nodes it has not reached.
//
// It looks again on every event of an instance configuration of the object,
// so it answers as the last node lands rather than at the next poll: at a
// quarter of a second a landing takes, a poll would be most of the wait.
func (a *DaemonAPI) waitConfigPropagated(ctx context.Context, sub *pubsub.Subscription, p naming.Path, at time.Time) []string {
	return a.waitConfigPropagatedTo(ctx, sub, func() []string { return a.configLaggards(p, at) })
}

// waitConfigPropagatedTo waits until laggards names no node, and returns the
// nodes it still names when the context ends.
func (a *DaemonAPI) waitConfigPropagatedTo(ctx context.Context, sub *pubsub.Subscription, laggards func() []string) []string {
	ticker := time.NewTicker(configPropagationSafetyTick)
	defer ticker.Stop()
	wake := sub.C
	for {
		lagging := laggards()
		if len(lagging) == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return lagging
		case _, ok := <-wake:
			if !ok {
				// The bus stopped the subscription, its events
				// not taken in time: the ticker paces the wait.
				wake = nil
			}
		case <-ticker.C:
		}
	}
}

// configLaggards returns the live nodes of the scope of p still holding a
// configuration older than at.
//
// A peer fetches a configuration and keeps the timestamp it was written with,
// so the one it holds is the one written at or after that time.
//
// The scope is the one of the configuration written, as this node read it
// back: it may name nodes the configuration it replaces did not, which have
// to receive it too, and until this node has read it back, the scope is not
// known and this node is the one it has not reached.
//
// A node is live while this daemon holds its data, which it drops when all
// the heartbeats of the node went stale: a node that is down fetches the
// configuration when it comes back, and is not waited for.
// configLaggardsIn is configLaggards over the scope of the configuration a
// write gave, which the node that wrote it need not be part of: a whole
// configuration file is written by the node the request reached, and a node
// out of the scope holds no instance configuration to read the scope from.
func (a *DaemonAPI) configLaggardsIn(p naming.Path, at time.Time, scope []string) []string {
	configs := instance.ConfigData.GetByPath(p)
	l := make([]string, 0)
	for _, nodename := range scope {
		if nodename != a.localhost && node.MonitorData.GetByNode(nodename) == nil {
			continue
		}
		if cfg, ok := configs[nodename]; !ok || cfg.UpdatedAt.Before(at) {
			l = append(l, nodename)
		}
	}
	sort.Strings(l)
	return l
}

func (a *DaemonAPI) configLaggards(p naming.Path, at time.Time) []string {
	configs := instance.ConfigData.GetByPath(p)
	local, ok := configs[a.localhost]
	if !ok || local.UpdatedAt.Before(at) {
		return []string{a.localhost}
	}
	l := make([]string, 0)
	for _, nodename := range local.Scope {
		if nodename == a.localhost {
			continue
		}
		if node.MonitorData.GetByNode(nodename) == nil {
			continue
		}
		if cfg, ok := configs[nodename]; !ok || cfg.UpdatedAt.Before(at) {
			l = append(l, nodename)
		}
	}
	sort.Strings(l)
	return l
}
