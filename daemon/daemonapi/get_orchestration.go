package daemonapi

import (
	"net/http"

	"github.com/labstack/echo/v4"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/daemon/session"
)

// GetDaemonOrchestrations lists the orchestrations the node knows. Root reads
// them all, a caller granted a role on some namespaces the ones of the
// objects of these namespaces: the ones of the nodes are root's.
func (a *DaemonAPI) GetDaemonOrchestrations(ctx echo.Context, nodename string, params api.GetDaemonOrchestrationsParams) error {
	if v, err := assertSessionReader(ctx); !v {
		return err
	}
	nodename = a.parseNodename(nodename)
	if a.localhost != nodename {
		return a.proxy(ctx, nodename, func(c *client.T) (*http.Response, error) {
			return c.GetDaemonOrchestrations(ctx.Request().Context(), nodename, &params)
		})
	}

	filter := session.Filter{Readable: readableSessionPath(grantsFromContext(ctx))}
	if params.States != nil {
		for _, s := range *params.States {
			filter.States = append(filter.States, session.State(s))
		}
	}
	if params.Selector != nil {
		filter.Path = *params.Selector
	}

	items := make([]api.OrchestrationItem, 0)
	for _, o := range session.ListOrchestrations(filter) {
		items = append(items, orchestrationItem(o))
	}
	return ctx.JSON(http.StatusOK, api.OrchestrationList{Kind: api.OrchestrationListKindOrchestrationList, Items: items})
}

// GetDaemonOrchestration says how an orchestration went. Root reads any, a
// caller granted a role on the namespace of the object orchestrated reads
// it, so whoever asked an action with --wait is told its end: the
// orchestrations of the nodes are root's.
func (a *DaemonAPI) GetDaemonOrchestration(ctx echo.Context, nodename string, orchestrationID string, params api.GetDaemonOrchestrationParams) error {
	if v, err := assertSessionReader(ctx); !v {
		return err
	}
	nodename = a.parseNodename(nodename)
	if a.localhost != nodename {
		return a.proxyWaiting(ctx, nodename, params.Wait, func(c *client.T) (*http.Response, error) {
			return c.GetDaemonOrchestration(ctx.Request().Context(), nodename, orchestrationID, &params)
		})
	}
	waitCtx, cancel, waiting, err := waitContext(ctx, params.Wait)
	if err != nil {
		return JSONProblemf(ctx, http.StatusBadRequest, "Invalid parameters", "%s", err)
	}
	defer cancel()

	// An orchestration the caller may not read is answered as one not known,
	// at once: it is not held for it, and the answer does not tell it exists.
	// An orchestration is recorded with its object, or takes it from the
	// first monitor naming it, and keeps it.
	if readable := readableSessionPath(grantsFromContext(ctx)); readable != nil {
		if o, ok := session.GetOrchestration(orchestrationID); ok && !readable(o.Path) {
			return JSONProblemf(ctx, http.StatusGone, "Orchestration no longer known",
				"orchestration %s has been dropped, or never ran on this node", orchestrationID)
		}
	}

	var (
		o  session.Orchestration
		ok bool
	)
	if waiting {
		o, ok = session.WaitOrchestration(waitCtx, orchestrationID)
	} else {
		o, ok = session.GetOrchestration(orchestrationID)
	}
	if waiting && ok && o.EndedAt == nil {
		return JSONProblemf(ctx, http.StatusRequestTimeout, "Orchestration is still running",
			"orchestration %s has not ended before the wait expired", orchestrationID)
	}
	if !ok {
		// Gone and not NotFound, for the reason GetSession is: the sessions
		// of an orchestration are asked for by filtering on its id, and an
		// empty list means nothing until this has said whether the
		// orchestration itself is still known.
		return JSONProblemf(ctx, http.StatusGone, "Orchestration no longer known",
			"orchestration %s has been dropped, or never ran on this node", orchestrationID)
	}
	return ctx.JSON(http.StatusOK, orchestrationItem(o))
}

func orchestrationItem(o session.Orchestration) api.OrchestrationItem {
	item := api.OrchestrationItem{
		OrchestrationID: o.OrchestrationID,
		Node:            o.Node,
		State:           string(o.State),
		StartedAt:       o.StartedAt,
	}
	if o.Path != "" {
		item.Path = &o.Path
	}
	if o.Expect != "" {
		item.Expect = &o.Expect
	}
	if o.Error != "" {
		item.Error = &o.Error
	}
	if o.EndedAt != nil {
		item.EndedAt = o.EndedAt
	}
	return item
}
