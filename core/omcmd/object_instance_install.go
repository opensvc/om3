package omcmd

import (
	"context"
	"fmt"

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
	CmdObjectInstanceInstall struct {
		OptsGlobal
		commoncmd.OptsAsync
		commoncmd.OptsLock
		commoncmd.OptsResourceSelector
		NodeSelector string
		Local        bool
	}
)

func (t *CmdObjectInstanceInstall) Run(kind string) error {
	mergedSelector := commoncmd.MergeSelector("", t.ObjectSelector, kind, "")
	return objectaction.New(
		objectaction.WithObjectSelector(mergedSelector),
		objectaction.WithRID(t.RID),
		objectaction.WithTag(t.Tag),
		objectaction.WithSubset(t.Subset),
		objectaction.WithLocal(true),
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
			return postInstanceActionInstall(ctx, p, nodename, t.OptsResourceSelector)
		}),
		objectaction.WithLocalFunc(func(ctx context.Context, p naming.Path) (any, error) {
			o, err := object.NewActor(p)
			if err != nil {
				return nil, err
			}
			ctx = actioncontext.WithLockDisabled(ctx, t.Disable)
			ctx = actioncontext.WithLockTimeout(ctx, t.Timeout)
			return nil, o.Install(ctx)
		}),
	).Do()
}

// postInstanceActionInstall asks the daemon of a node to install again what
// the volumes and the filesystems of an instance declare.
func postInstanceActionInstall(ctx context.Context, p naming.Path, nodename string, sel commoncmd.OptsResourceSelector) (any, error) {
	c, err := client.New()
	if err != nil {
		return nil, err
	}
	params := api.PostInstanceActionInstallParams{}
	if sel.RID != "" {
		params.Rid = &sel.RID
	}
	if sel.Subset != "" {
		params.Subset = &sel.Subset
	}
	if sel.Tag != "" {
		params.Tag = &sel.Tag
	}
	sessionID := xsession.SessionID().UUID()
	params.SessionID = &sessionID
	response, err := c.PostInstanceActionInstallWithResponse(ctx, nodename, p.Namespace, p.Kind, p.Name, &params)
	if err != nil {
		return nil, err
	}
	switch {
	case response.JSON200 != nil:
		return *response.JSON200, nil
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
}
