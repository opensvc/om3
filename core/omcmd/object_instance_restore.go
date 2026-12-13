package omcmd

import (
	"context"
	"fmt"
	"net/http"

	"github.com/opensvc/om3/v3/core/actioncontext"
	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/objectaction"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/xsession"
)

type (
	CmdObjectInstanceRestore struct {
		OptsGlobal
		commoncmd.OptsAsync
		commoncmd.OptsLock
		commoncmd.OptsResourceSelector
		commoncmd.OptsRestore
		Force        bool
		Local        bool
		NodeSelector string
	}
)

func (t *CmdObjectInstanceRestore) Run(kind string) error {
	mergedSelector := commoncmd.MergeSelector("", t.ObjectSelector, kind, "")
	return objectaction.New(
		objectaction.WithObjectSelector(mergedSelector),
		objectaction.WithRID(t.RID),
		objectaction.WithTag(t.Tag),
		objectaction.WithSubset(t.Subset),
		objectaction.WithOutput(t.Output),
		objectaction.WithSort(t.Sort),
		objectaction.WithColor(t.Color),
		objectaction.WithIgnoreNotFound(t.IgnoreNotFound),
		objectaction.WithAsyncTime(t.Time),
		objectaction.WithAsyncWait(t.Wait),
		objectaction.WithAsyncWatch(t.Watch),
		objectaction.WithAsyncFollow(t.Follow),
		objectaction.WithLocal(t.Local),
		objectaction.WithRemoteNodes(t.NodeSelector),
		objectaction.WithRemoteFunc(func(ctx context.Context, p naming.Path, nodename string) (interface{}, error) {
			c, err := client.New()
			if err != nil {
				return nil, err
			}
			params := api.PostInstanceActionRestoreParams{}
			if t.OptsResourceSelector.RID != "" {
				params.Rid = &t.OptsResourceSelector.RID
			}
			if t.OptsResourceSelector.Subset != "" {
				params.Subset = &t.OptsResourceSelector.Subset
			}
			if t.OptsResourceSelector.Tag != "" {
				params.Tag = &t.OptsResourceSelector.Tag
			}
			if t.Force {
				params.Force = &t.Force
			}
			if t.Snapshot != "" {
				params.Snapshot = &t.Snapshot
			}
			if t.Into != "" {
				params.Into = &t.Into
			}
			if t.Config {
				params.Config = &t.Config
			}
			if t.ByRID {
				params.ByRid = &t.ByRID
			}
			if t.Stop {
				params.Stop = &t.Stop
			}
			if len(t.Heads) > 0 {
				params.Head = &t.Heads
			}
			if t.Refs != "" {
				refs := api.PostInstanceActionRestoreParamsRefs(t.Refs)
				params.Refs = &refs
			}
			{
				sessionID := xsession.SessionID().UUID()
				params.SessionID = &sessionID
			}
			response, err := c.PostInstanceActionRestoreWithResponse(ctx, nodename, p.Namespace, p.Kind, p.Name, &params)
			if err != nil {
				return nil, err
			}
			switch {
			case response.JSON200 != nil:
				return *response.JSON200, nil
			case response.StatusCode() == http.StatusNoContent:
				// The configuration restored by the daemon itself.
				return nil, nil
			case response.JSON400 != nil:
				return nil, fmt.Errorf("%s: node %s: %s", p, nodename, *response.JSON400)
			case response.JSON401 != nil:
				return nil, fmt.Errorf("%s: node %s: %s", p, nodename, *response.JSON401)
			case response.JSON403 != nil:
				return nil, fmt.Errorf("%s: node %s: %s", p, nodename, *response.JSON403)
			case response.JSON409 != nil:
				return nil, fmt.Errorf("%s: node %s: %s", p, nodename, *response.JSON409)
			case response.JSON500 != nil:
				return nil, fmt.Errorf("%s: node %s: %s", p, nodename, *response.JSON500)
			case response.JSON404 != nil:
				return nil, fmt.Errorf("%s: node %s: %s", p, nodename, *response.JSON404)
			case response.JSON503 != nil:
				return nil, fmt.Errorf("%s: node %s: %s", p, nodename, *response.JSON503)
			default:
				return nil, fmt.Errorf("%s: node %s: unexpected response: %s", p, nodename, response.Status())
			}
		}),
		objectaction.WithLocalFunc(func(ctx context.Context, p naming.Path) (interface{}, error) {
			o, err := object.NewActor(p)
			if err != nil {
				return nil, err
			}
			// A restore of the configuration in place has the daemon
			// replace it, which takes the lock of the object: it reads
			// the store, and writes no head, without holding it.
			ctx = actioncontext.WithLockDisabled(ctx, t.Disable || (t.Config && t.Into == ""))
			ctx = actioncontext.WithLockTimeout(ctx, t.Timeout)
			ctx = actioncontext.WithForce(ctx, t.Force)
			ctx = actioncontext.WithRestoreOptions(ctx, actioncontext.RestoreOptions{
				Snapshot: t.Snapshot,
				Into:     t.Into,
				Config:   t.Config,
				ByRID:    t.ByRID,
				Stop:     t.Stop,
				Heads:    t.Heads,
				Refs:     t.Refs,
			})
			return nil, o.SyncRestore(ctx)
		}),
	).Do()
}
