package daemonapi

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
)

// instanceConfigTimeout bounds how long an instance action holds its answer
// for a configuration this node is fetching to land. A configuration lands in
// a fraction of a second, and the node the request was posted to, proxying it
// here, gives up after the default timeout of a client: the hold ends well
// before, for its answer to be the one the caller reads.
var instanceConfigTimeout = 10 * time.Second

// assertInstanceConfig reports whether this node has the configuration file
// an instance action of p is about to read, and answers the request when it
// has not.
//
// An action asked of every node of an object right after its creation
// reaches the peers before they fetched the configuration: the creation is
// acknowledged by the node that wrote it, and a command selects the nodes of
// the scope, whose instances the daemon has not heard of yet. The command
// forked then found no object, exited 2 after the action was answered
// accepted, with its exec id, and the caller was told nothing.
//
// The file is read rather than the data of the daemon, as the command forked
// reads the file.
//
// With no file, and a peer whose configuration of p names this node, the
// configuration is on its way: the answer is held until it lands, woken by
// the instance configuration events of p, instanceConfigTimeout at most. With
// no such peer, nothing says a configuration will ever land here, and the
// action is refused at once, as v2 answered "not found" for an object not
// installed on the node.
func (a *DaemonAPI) assertInstanceConfig(eCtx echo.Context, p naming.Path) (bool, error) {
	if p.Exists() {
		return true, nil
	}
	if !a.configExpectedHere(p) {
		return false, JSONProblemf(eCtx, http.StatusNotFound, "Object not found",
			"%s has no configuration on node %s, and no node this one hears has it in the scope of its own", p, a.localhost)
	}
	// Subscribed before the file is looked at again, so that no landing
	// happens between the look and the wait.
	sub := a.subscribeConfigPropagation(fmt.Sprintf("api.instance_action.configured %s %s", p, eCtx.Get("uuid")), p)
	defer func() { _ = sub.Stop() }()
	ctx, cancel := context.WithTimeout(eCtx.Request().Context(), instanceConfigTimeout)
	defer cancel()
	a.waitConfigPropagatedTo(ctx, sub, func() []string {
		if p.Exists() || !a.configExpectedHere(p) {
			return nil
		}
		return []string{a.localhost}
	})
	switch {
	case p.Exists():
		return true, nil
	case !a.configExpectedHere(p):
		return false, JSONProblemf(eCtx, http.StatusNotFound, "Object not found",
			"%s has no configuration on node %s, and its scope does not name this node anymore", p, a.localhost)
	default:
		return false, JSONProblemf(eCtx, http.StatusServiceUnavailable, "Configuration not fetched yet",
			"the configuration of %s has not landed on node %s, %s after the request: ask again", p, a.localhost, instanceConfigTimeout)
	}
}

// configExpectedHere says whether a peer holds a configuration of p whose
// scope names this node, which this node fetches.
func (a *DaemonAPI) configExpectedHere(p naming.Path) bool {
	for nodename, cfg := range instance.ConfigData.GetByPath(p) {
		if nodename == a.localhost || cfg == nil {
			continue
		}
		if slices.Contains(cfg.Scope, a.localhost) {
			return true
		}
	}
	return false
}
