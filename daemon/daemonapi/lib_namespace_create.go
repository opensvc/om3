package daemonapi

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/opensvc/om3/v3/core/clusternode"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/daemon/rbac"
	"github.com/opensvc/om3/v3/util/file"
	"github.com/opensvc/om3/v3/util/key"
	"github.com/opensvc/om3/v3/util/pubsub"
)

// namespaceExists says whether a namespace exists: it has a configuration,
// or an object. The root and system ones always do.
func namespaceExists(namespace string) bool {
	switch namespace {
	case naming.NsRoot, naming.NsSys:
		return true
	}
	p := naming.NamespaceConfigPath(namespace)
	if instance.ConfigData.HasPath(p) || file.Exists(p.ConfigFile()) {
		return true
	}
	found := false
	instance.ConfigData.Range(func(p naming.Path, _ string, _ *instance.Config) bool {
		found = p.Namespace == namespace
		return !found
	})
	return found
}

// namespace checks the caller may create the namespace of the object, when
// the object is the first one of a namespace that does not exist: the object
// creates the namespace, with an empty configuration, which limits nothing
// the objects take of the cluster.
//
// Creating a namespace is the squatter's, or root's, whatever admin the
// caller holds: see assertNamespaceConfigWriter. An administrator of all the
// namespaces would else leave a namespace of its own making for another, and
// its limits with it. The caller is an administrator of the namespace
// already, as every creation of an object asks.
func (c *configCheck) namespace() bool {
	if c.p.Kind == naming.KindNscfg || namespaceExists(c.p.Namespace) {
		return true
	}
	c.newNamespace = true
	if grantsFromContext(c.ctx).HasGrant(rbac.GrantSquatter, rbac.GrantRoot) {
		return true
	}
	c.denied = true
	detail := fmt.Sprintf("namespace %s does not exist: ask a squatter or root to create it", c.p.Namespace)
	return c.refuse(configRefusal{
		status: http.StatusForbidden,
		title:  "Forbidden",
		detail: detail,
		err:    fmt.Errorf("%w: %s", ErrDenied, detail),
	}, c.alert(api.ConfigAlertKindDenied, key.T{}, detail))
}

// namespaceCreation is the creation of a namespace by the write of its first
// object, nil when the namespace exists.
type namespaceCreation struct {
	a  *DaemonAPI
	p  naming.Path
	at time.Time

	knownSub, propagationSub *pubsub.Subscription
}

// createNamespace creates the configuration of the namespace of the object
// written, when check found the namespace does not exist. It is created
// before the object, so an object is never in a namespace the limits can not
// be set on, and a failure leaves no object.
//
// The subscriptions the waits need are made before the write, as the ones of
// the object are.
//
// A delete of the former configuration in progress on a node refuses it, and
// so does one a node away may hold still, but with force: they are looked at
// again as the file lands, as the checks before may have run for long.
func (a *DaemonAPI) createNamespace(ctx echo.Context, check *configCheck, waitKnown, waiting, force bool) (*namespaceCreation, error) {
	if !check.newNamespace {
		return nil, nil
	}
	t := &namespaceCreation{a: a, p: naming.NamespaceConfigPath(check.p.Namespace)}
	if waitKnown {
		t.knownSub = a.subscribeObjectKnown(fmt.Sprintf("api.create_namespace.known %s %s", t.p, ctx.Get("uuid")), t.p)
	}
	if waiting {
		t.propagationSub = a.subscribeConfigPropagation(fmt.Sprintf("api.create_namespace %s %s", t.p, ctx.Get("uuid")), t.p)
	}
	created, err := object.CreateNamespaceConfig(t.p.Namespace, func(p naming.Path) error {
		if err := objectBeingDeleted(p); err != nil {
			return err
		}
		if force {
			return nil
		}
		if reason := tombstoneCreateRefusal(p, ""); reason != "" {
			return fmt.Errorf("%w: %s", ErrConfigChanged, reason)
		}
		return nil
	})
	if err != nil {
		t.stop()
		return nil, err
	}
	if created {
		LogHandler(ctx, "createNamespace").Infof("%s: created the configuration of the new namespace %s", check.p, t.p.Namespace)
		a.announceConfigFileWritten(t.p)
	}
	t.at = file.ModTime(t.p.ConfigFile())
	return t, nil
}

func (t *namespaceCreation) stop() {
	if t == nil {
		return
	}
	for _, sub := range []*pubsub.Subscription{t.knownSub, t.propagationSub} {
		if sub != nil {
			_ = sub.Stop()
		}
	}
}

// waitKnown holds until this daemon knows the configuration of the
// namespace, so it can be set by the request that follows.
func (t *namespaceCreation) waitKnown(ctx context.Context) bool {
	return t == nil || t.a.waitObjectKnown(ctx, t.knownSub, t.p)
}

// waitPropagated holds until the configuration of the namespace reached every
// cluster node here, and says which it has not otherwise.
//
// A node away, as one in maintenance whose data this daemon still holds, is not
// waited for: it fetches the configuration as it comes back, and a creation on
// other nodes would hold until its grace period ends.
func (t *namespaceCreation) waitPropagated(ctx context.Context) (lagging []string) {
	if t == nil || t.at.IsZero() {
		return nil
	}
	return t.a.waitConfigPropagatedTo(ctx, t.propagationSub, func() []string {
		return t.a.configLaggardsIn(t.p, t.at, t.a.nodesHere())
	})
}

// nodesHere returns the cluster nodes that are not away, this one included.
func (a *DaemonAPI) nodesHere() []string {
	l := make([]string, 0)
	for _, nodename := range clusternode.Get() {
		mon := node.MonitorData.GetByNode(nodename)
		if nodename == a.localhost || (mon != nil && !mon.State.IsAwayFromObjects()) {
			l = append(l, nodename)
		}
	}
	return l
}

// laggingDetail says where the configuration has not landed.
func (t *namespaceCreation) laggingDetail(lagging []string) string {
	return fmt.Sprintf("the configuration of the new namespace %s is committed as of %s, and has not reached %s before the wait expired",
		t.p.Namespace, t.at.Format(time.RFC3339Nano), strings.Join(lagging, ", "))
}
