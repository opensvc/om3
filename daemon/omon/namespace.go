package omon

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/opensvc/om3/v3/core/claim"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/daemon/nsusage"
	"github.com/opensvc/om3/v3/util/pubsub"
)

// namespaceDelay is how long the changes of the objects of a namespace are
// gathered before what it holds is counted again: a deployment changes many at
// once.
const namespaceDelay = 2 * time.Second

type (
	// namespaceWatch follows the objects of a namespace claiming limits.
	// events and due are safe on a nil one, which has no event and is never
	// due.
	namespaceWatch struct {
		sub *pubsub.Subscription

		// withNetwork is true when a network is claimed: the addresses are
		// read from the instance statuses, which change far more often than
		// the configurations, so they are followed for this one only.
		withNetwork bool

		// addresses are the ones each instance was last seen with, for a
		// status changing none of them to count nothing again.
		addresses map[instanceID]string

		timer *time.Timer
	}

	instanceID struct {
		path naming.Path
		node string
	}
)

func (w *namespaceWatch) events() <-chan any {
	if w == nil {
		return nil
	}
	return w.sub.C
}

func (w *namespaceWatch) due() <-chan time.Time {
	if w == nil || w.timer == nil {
		return nil
	}
	return w.timer.C
}

// arm has the namespace counted after the delay, from the first change.
func (w *namespaceWatch) arm() {
	if w.timer == nil {
		w.timer = time.NewTimer(namespaceDelay)
	}
}

func (w *namespaceWatch) onEvent(ev any) {
	switch c := ev.(type) {
	case *msgbus.InstanceConfigUpdated, *msgbus.InstanceConfigDeleted:
		w.arm()
	case *msgbus.InstanceStatusUpdated:
		w.setAddresses(instanceID{c.Path, c.Node}, addressesOf(c.Value))
	case *msgbus.InstanceStatusDeleted:
		w.setAddresses(instanceID{c.Path, c.Node}, "")
	}
}

func (w *namespaceWatch) setAddresses(id instanceID, addresses string) {
	if w.addresses[id] == addresses {
		return
	}
	if addresses == "" {
		delete(w.addresses, id)
	} else {
		w.addresses[id] = addresses
	}
	w.arm()
}

func addressesOf(v instance.Status) string {
	var l []string
	for _, r := range v.Resources {
		l = append(l, r.IPAddrs()...)
	}
	slices.Sort(l)
	return strings.Join(l, ",")
}

// watchNamespace follows the objects of the namespace when its configuration
// claims a limit, and stops when it claims none. The claims are the ones of the
// file this node holds, so it is called again as the file changes.
func (t *Manager) watchNamespace() {
	if t.path.Kind != naming.KindNscfg {
		return
	}
	claims, err := claim.List(t.path.Namespace)
	if err != nil {
		t.log.Warnf("read the claims of the namespace: %s", err)
		return
	}
	var limited, withNetwork bool
	for _, c := range claims {
		if c.Limit != "" {
			limited = true
			withNetwork = withNetwork || c.Type == "network"
		}
	}
	if !limited {
		t.unwatchNamespace()
		t.setNamespaceIssues(nil)
		return
	}
	if t.status.Namespace == nil {
		t.setNamespaceIssues(nil)
	}
	if t.nsWatch == nil || t.nsWatch.withNetwork != withNetwork {
		t.unwatchNamespace()
		t.nsWatch = &namespaceWatch{
			sub:         t.subscribeNamespace(withNetwork),
			withNetwork: withNetwork,
			addresses:   make(map[instanceID]string),
		}
	}
	// The limits may be others.
	t.nsWatch.arm()
}

func (t *Manager) subscribeNamespace(withNetwork bool) *pubsub.Subscription {
	var filters pubsub.Filters
	label := pubsub.Label{"namespace", t.path.Namespace}
	filters.Add(&msgbus.InstanceConfigUpdated{}, label)
	filters.Add(&msgbus.InstanceConfigDeleted{}, label)
	if withNetwork {
		filters.Add(&msgbus.InstanceStatusUpdated{}, label)
		filters.Add(&msgbus.InstanceStatusDeleted{}, label)
	}
	sub := pubsub.SubFromContext(t.ctx, "daemon.omon.namespace "+t.path.String(), t.subQS)
	sub.AddFilters(filters)
	sub.Start()
	return sub
}

func (t *Manager) unwatchNamespace() {
	if t.nsWatch == nil {
		return
	}
	if t.nsWatch.timer != nil {
		t.nsWatch.timer.Stop()
	}
	if err := t.nsWatch.sub.Stop(); err != nil && !errors.Is(err, context.Canceled) {
		t.log.Warnf("namespace subscription stop: %s", err)
	}
	t.nsWatch = nil
}

// onNamespaceDue counts what the namespace holds, and publishes the status when
// its issues are others.
func (t *Manager) onNamespaceDue() {
	t.nsWatch.timer = nil
	if t.setNamespaceIssues(nsusage.Load(t.path.Namespace).Get(t.path.Namespace).Issues) {
		t.update()
	}
}

// setNamespaceIssues sets the status of the namespace from its issues, and
// returns true when it changes.
func (t *Manager) setNamespaceIssues(issues []string) bool {
	next := &object.NamespaceStatus{Overall: status.NotApplicable}
	if len(issues) > 0 {
		next.Overall, next.Issues = status.Warn, issues
	}
	prev := t.status.Namespace
	if prev != nil && slices.Equal(prev.Issues, next.Issues) {
		return false
	}
	t.status.Namespace = next
	if len(issues) > 0 {
		t.log.Warnf("namespace issues: %s", strings.Join(issues, "; "))
	} else if prev != nil {
		t.log.Infof("no more namespace issues")
	}
	return true
}
