package discover

import (
	"errors"
	"slices"
	"time"

	"github.com/opensvc/om3/v3/core/clusternode"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/tombstone"
	"github.com/opensvc/om3/v3/daemon/configannounce"
	"github.com/opensvc/om3/v3/daemon/msgbus"
)

// A namespace has a configuration from its first object on: the api creates
// it before the object. A namespace may have objects and none still: one made
// by a former release, an object created without the daemon, or a file
// installed by hand, and one whose configuration was deleted with objects
// left in it, which resets its limits.
//
// The configuration is then created here, by one node only, the first of the
// cluster, so no two nodes make one each. A node away may hold the
// configuration, with the limits set in it, which the one created would
// replace as the most recent: it is created only once every node is here, and
// has been for namespaceConfigGrace with none of them publishing one.
var (
	// namespaceConfigGrace is how long a namespace is seen with no
	// configuration and every node here before one is created: a
	// configuration created with its first object, or fetched from a peer,
	// may be known a moment after the object.
	namespaceConfigGrace = 10 * time.Second

	// namespaceConfigRetryDelay is how often the namespaces whose
	// configuration can not be created yet are looked at.
	namespaceConfigRetryDelay = time.Minute

	errNamespaceConfigDeleted = errors.New("the configuration of the namespace is being deleted")
)

// checkNamespaceConfig has the namespace of the object p looked at if its
// configuration is not known.
func (t *Manager) checkNamespaceConfig(p naming.Path) {
	if p.Kind == naming.KindNscfg {
		return
	}
	if instance.ConfigData.HasPath(naming.NamespaceConfigPath(p.Namespace)) {
		return
	}
	t.addMissingNamespaceConfig(p.Namespace)
}

// onInstanceConfigDeleted has the namespace looked at when no node holds its
// configuration any more. The event is of any node, as a peer deleting it last,
// or dropped with the only one known, leaves the namespace with none as well.
func (t *Manager) onInstanceConfigDeleted(c *msgbus.InstanceConfigDeleted) {
	if c.Path.Kind != naming.KindNscfg || instance.ConfigData.HasPath(c.Path) {
		return
	}
	t.addMissingNamespaceConfig(c.Path.Namespace)
}

func (t *Manager) addMissingNamespaceConfig(namespace string) {
	if _, ok := t.missingNamespaceConfigs[namespace]; ok {
		return
	}
	if t.missingNamespaceConfigs == nil {
		t.missingNamespaceConfigs = make(map[string]time.Time)
	}
	// The grace runs from now, or from the first look finding every node here.
	var since time.Time
	if allNodesHere(clusternode.Get()) {
		since = time.Now()
	}
	t.missingNamespaceConfigs[namespace] = since
	t.armMissingNamespaceConfigs(namespaceConfigGrace)
}

// onNodeMonitorUpdated has the grace of the namespaces start again when a node
// goes away without leaving the cluster, as one restarting its daemon does.
func (t *Manager) onNodeMonitorUpdated(c *msgbus.NodeMonitorUpdated) {
	if c.Value.State.IsAwayFromObjects() {
		t.restartNamespaceConfigGrace()
	}
}

// restartNamespaceConfigGrace has the grace of the namespaces start again, from
// the first look finding every node here: a node gone may come back, between
// two looks, with a configuration no look waited for.
func (t *Manager) restartNamespaceConfigGrace() {
	for namespace := range t.missingNamespaceConfigs {
		t.missingNamespaceConfigs[namespace] = time.Time{}
	}
}

// armMissingNamespaceConfigs has the namespaces looked at after delay, or
// sooner if they already are to be: a namespace found missing its
// configuration does not wait for the retry of another.
func (t *Manager) armMissingNamespaceConfigs(delay time.Duration) {
	at := time.Now().Add(delay)
	if t.missingNamespaceConfigsC != nil && !at.Before(t.missingNamespaceConfigsAt) {
		return
	}
	t.missingNamespaceConfigsAt = at
	t.missingNamespaceConfigsC = time.After(delay)
}

// onMissingNamespaceConfigs creates the configurations missing, and drops the
// namespaces whose configuration came, or that have no object left.
//
// Every node looks at them, so the one creating them may leave the cluster,
// and the next one takes over.
func (t *Manager) onMissingNamespaceConfigs() {
	t.missingNamespaceConfigsC = nil
	for namespace := range t.missingNamespaceConfigs {
		if instance.ConfigData.HasPath(naming.NamespaceConfigPath(namespace)) {
			delete(t.missingNamespaceConfigs, namespace)
		}
	}
	if len(t.missingNamespaceConfigs) == 0 {
		return
	}
	used := t.namespacesWithObjects()
	nodes := clusternode.Get()
	allHere := allNodesHere(nodes)
	isCreator := len(nodes) > 0 && slices.Min(nodes) == t.localhost
	now := time.Now()
	delay := namespaceConfigRetryDelay
	for namespace, since := range t.missingNamespaceConfigs {
		kept, ok := used[namespace]
		if !ok {
			delete(t.missingNamespaceConfigs, namespace)
			continue
		}
		if !allHere || !kept {
			// The grace is to run from the return of the last node, and
			// from the end of the deletions, one that fails leaving its
			// object. Neither is dated here: the time of this look is one
			// before it, by as much as the retry delay.
			t.missingNamespaceConfigs[namespace] = time.Time{}
			continue
		}
		if since.IsZero() {
			since = now
			t.missingNamespaceConfigs[namespace] = since
		}
		if left := namespaceConfigGrace - now.Sub(since); left > 0 {
			delay = min(delay, left)
			continue
		}
		if isCreator {
			t.createNamespaceConfig(namespace)
		}
	}
	if len(t.missingNamespaceConfigs) > 0 {
		t.armMissingNamespaceConfigs(delay)
	}
}

// createNamespaceConfig creates the configuration of a namespace, but when
// the one it had is being deleted, or was with a deletion more recent than
// this node's clock says now, which would delete the one created.
func (t *Manager) createNamespaceConfig(namespace string) {
	p := naming.NamespaceConfigPath(namespace)
	log := t.objectLogger(p)
	created, err := object.CreateNamespaceConfig(namespace, func(p naming.Path) error {
		if isBeingDeleted(p) || tombstone.Data.Kills(p.String(), time.Now()) {
			return errNamespaceConfigDeleted
		}
		return nil
	})
	if errors.Is(err, errNamespaceConfigDeleted) {
		log.Tracef("cfg: the configuration of namespace %s is being deleted, not created yet", namespace)
		return
	} else if err != nil {
		log.Warnf("cfg: create the configuration of namespace %s, which has objects and none: %s", namespace, err)
		return
	}
	if created {
		log.Infof("cfg: created the configuration of namespace %s, which had objects and none", namespace)
		configannounce.Written(t.publisher, p)
	}
}

// namespacesWithObjects returns the namespaces missing their configuration
// that have objects, and whether one of them is not being deleted: a namespace
// emptied with its configuration is not given a new one.
func (t *Manager) namespacesWithObjects() map[string]bool {
	seen := make(map[naming.Path]bool)
	instance.ConfigData.Range(func(p naming.Path, _ string, _ *instance.Config) bool {
		if _, ok := t.missingNamespaceConfigs[p.Namespace]; ok && p.Kind != naming.KindNscfg {
			seen[p] = true
		}
		return true
	})
	used := make(map[string]bool)
	for p := range seen {
		used[p.Namespace] = used[p.Namespace] || !isBeingDeleted(p)
	}
	return used
}

// isBeingDeleted says whether a delete or a purge of the object is in
// progress on a node.
func isBeingDeleted(p naming.Path) bool {
	for _, mon := range instance.MonitorData.GetByPath(p) {
		switch mon.GlobalExpect {
		case instance.MonitorGlobalExpectDeleted, instance.MonitorGlobalExpectPurged:
			return true
		}
	}
	return false
}

// allNodesHere says whether every node given is in the cluster and publishes
// the configurations of its objects.
func allNodesHere(nodes []string) bool {
	for _, nodename := range nodes {
		if mon := node.MonitorData.GetByNode(nodename); mon == nil || mon.State.IsAwayFromObjects() {
			return false
		}
	}
	return true
}
