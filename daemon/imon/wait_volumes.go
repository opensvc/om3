package imon

import (
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
)

// waitVolumesTimeout bounds the wait of a follower for the configuration of
// the vol objects the leader made. The configuration is a fetch away once
// the leader published it: a wait longer than that is a vol the leader did
// not make for this node.
const waitVolumesTimeout = time.Minute

// pendingVolumes returns, sorted, the vol objects the volume resources of
// the local instance use whose configuration this node has not received,
// though the leader made them for it: no configuration of the vol is known
// on any node yet, as when the leader just made it and its daemon did not
// publish it yet, or a known one names this node.
//
// A vol known on other nodes only, none naming this node, is not waited
// for: it was made before this node was added to the object, and the
// volume resource says to add the node to it.
func (t *Manager) pendingVolumes() []string {
	l := make([]string, 0)
	for _, p := range t.volumePaths() {
		if instance.ConfigData.GetByPathAndNode(p, t.localhost) != nil {
			continue
		}
		if !t.isVolumeMadeForLocalhost(p) {
			continue
		}
		l = append(l, p.String())
	}
	slices.Sort(l)
	return l
}

// isVolumeMadeForLocalhost says whether a vol with no local configuration
// is one the leader made, or makes, for this node: no configuration of it
// is known on any node, or one names this node.
func (t *Manager) isVolumeMadeForLocalhost(p naming.Path) bool {
	configs := instance.ConfigData.GetByPath(p)
	if len(configs) == 0 {
		return true
	}
	for _, cfg := range configs {
		if cfg != nil && slices.Contains(cfg.Scope, t.localhost) {
			return true
		}
	}
	return false
}

// holdForVolumes holds the provision of a follower until this node holds
// the configuration of the vol objects the leader made, and reports
// whether it holds it.
//
// The leader makes the vol of a volume resource in its provision, and its
// daemon publishes the configuration once it discovered the file, after
// the provision is done: a follower leaving the wait of the leader on its
// provisioned state, as soon as it is published, provisioned before the
// configuration of the vol reached its node, "volume has no configuration
// on node", provision failed. The arrival of the vol configuration starts
// the local instance of the vol, whose status updates wake this instance
// monitor (see janitorVolumes).
//
// The wait lasts waitVolumesTimeout at most. Past it, the follower
// provisions, and the volume resource says what is missing.
func (t *Manager) holdForVolumes() bool {
	pending := t.pendingVolumes()
	waiting := !t.waitVolumes.since.IsZero() && t.waitVolumes.orchestrationID == t.state.OrchestrationID
	if len(pending) == 0 {
		if waiting {
			t.log.Infof("volume configurations received, provision")
			t.stopWaitVolumes()
		}
		return false
	}
	if !waiting {
		t.log.Infof("wait for the configuration of the volumes %s the leader made before provisioning, %s at most",
			strings.Join(pending, ","), waitVolumesTimeout)
		t.waitVolumes.since = time.Now()
		t.waitVolumes.orchestrationID = t.state.OrchestrationID
		t.waitVolumesTimer.Reset(waitVolumesTimeout)
		return true
	}
	if time.Since(t.waitVolumes.since) > waitVolumesTimeout {
		t.log.Warnf("configuration of the volumes %s not received after %s, provision", strings.Join(pending, ","), waitVolumesTimeout)
		t.stopWaitVolumes()
		return false
	}
	return true
}

// stopWaitVolumes ends the wait for the volume configurations.
func (t *Manager) stopWaitVolumes() {
	t.waitVolumes.since = time.Time{}
	t.waitVolumes.orchestrationID = uuid.Nil
	t.waitVolumesTimer.Stop()
}
