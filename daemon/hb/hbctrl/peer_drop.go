package hbctrl

import (
	"context"
	"time"

	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/daemon/daemondata"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/key"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/pubsub"
)

// dropGraceReason returns why the drop of a stale peer is delayed by the
// maintenance grace period, or "" when it is not:
//
//   - the peer is in a maintenance state (node.MonitorState.IsMaintenance),
//     as a daemon restarting is;
//   - the peer is ignored, for being of another data format level: it says
//     nothing of its maintenance in the data this node ignores, and its node
//     monitor is the last applied, frozen. Such a peer is one upgraded, or to
//     be, and restarts for it.
func dropGraceReason(peer string) string {
	if peerMon := node.MonitorData.GetByNode(peer); peerMon != nil && peerMon.State.IsMaintenance() {
		return "in maintenance state"
	}
	if compat := node.CompatData.GetByNode(peer); compat != nil && compat.IsIgnored {
		return "of another data format level"
	}
	return ""
}

// peerDropper is responsible for dropping peer data on msgbus.NodeStale{Node: <peer>}.
// If <peer> node is in a maintenance state, or of another data format level
// (see dropGraceReason), the drop is delayed until maintenanceGracePeriod is
// reached.
// The delayed <peer> node drop is canceled on msgbus.NodeAlive{Node: <peer>}.
func peerDropper(ctx context.Context) {
	databus := daemondata.FromContext(ctx)
	log := plog.NewDefaultLogger().Attr("pkg", "daemon/hbctrl").WithPrefix("daemon: hb: peer_dropper: ")
	sub := pubsub.SubFromContext(ctx, "daemon.hb.peer_dropper")
	sub.AddFilter(&msgbus.AuditStart{})
	sub.AddFilter(&msgbus.AuditStop{})
	sub.AddFilter(&msgbus.ConfigFileUpdated{}, pubsub.Label{"path", "cluster"})
	sub.AddFilter(&msgbus.ConfigFileUpdated{}, pubsub.Label{"path", ""})
	sub.AddFilter(&msgbus.NodeAlive{})
	sub.AddFilter(&msgbus.NodeStale{})
	sub.Start()
	defer sub.Stop()

	type (
		dropCall struct {
			cancel context.CancelFunc
			at     time.Time
		}
	)
	var (
		config *xconfig.T

		maintenanceGracePeriod time.Duration
	)
	if n, err := object.NewNode(object.WithVolatile(true)); err != nil {
		panic(err)
	} else {
		config = n.MergedConfig()
		maintenanceGracePeriod = *config.GetDuration(key.New("node", "maintenance_grace_period"))
	}

	dropM := make(map[string]dropCall)

	dropPeer := func(peer string) {
		err := databus.DropPeerNode(peer)
		if err != nil {
			log.Errorf("drop peer node %s data: %s", peer, err)
		}
	}

	delayDropPeer := func(peer string) {
		if reason := dropGraceReason(peer); reason != "" {
			delay := maintenanceGracePeriod
			if drop, ok := dropM[peer]; ok {
				drop.cancel()
				delay = drop.at.Add(maintenanceGracePeriod).Sub(time.Now())
				log.Infof("maintenance grace period timer reset to %s for %s", delay, peer)
			} else {
				log.Infof("maintenance grace period timer set to %s for %s", delay, peer)
			}
			dropCtx, cancel := context.WithTimeout(ctx, delay)
			dropM[peer] = dropCall{cancel: cancel, at: time.Now()}
			log.Infof("all hb rx stale for %s %s => delay drop peer node %s data", peer, reason, peer)
			go func(ctx context.Context, peer string) {
				<-ctx.Done()
				if ctx.Err() == context.Canceled {
					return
				}
				log.Infof("all hb rx stale for %s and maintenance grace period expired => drop peer node %s data", peer, peer)
				dropPeer(peer)
			}(dropCtx, peer)
		} else {
			log.Infof("all hb rx stale for %s => drop peer node %s data", peer, peer)
			dropPeer(peer)
		}
	}

	onConfigFileUpdated := func(c *msgbus.ConfigFileUpdated) {
		if err := config.Reload(); err == nil {
			maintenanceGracePeriod = *config.GetDuration(key.New("node", "maintenance_grace_period"))
			for peer := range dropM {
				delayDropPeer(peer)
			}
		}
	}

	onNodeAlive := func(c *msgbus.NodeAlive) {
		peer := c.Node
		if drop, ok := dropM[peer]; ok {
			drop.cancel()
		}
		delete(dropM, peer)
	}

	onNodeStale := func(c *msgbus.NodeStale) {
		delayDropPeer(c.Node)
	}

	for {
		select {
		case <-ctx.Done():
			return
		case i := <-sub.C:
			switch c := i.(type) {
			case *msgbus.AuditStart:
				log.HandleAuditStart(c.Q, c.Subsystems, "hb", "hb.peer_dropper")
			case *msgbus.AuditStop:
				log.HandleAuditStop(c.Q, c.Subsystems, "hb", "hb.peer_dropper")
			case *msgbus.ConfigFileUpdated:
				onConfigFileUpdated(c)
			case *msgbus.NodeAlive:
				onNodeAlive(c)
			case *msgbus.NodeStale:
				onNodeStale(c)
			}
		}
	}
}
