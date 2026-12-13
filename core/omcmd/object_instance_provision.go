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
	CmdObjectInstanceProvision struct {
		OptsGlobal
		commoncmd.OptsAsync
		commoncmd.OptsEncap
		commoncmd.OptsLock
		commoncmd.OptsResourceSelector
		commoncmd.OptTo
		Local           bool
		DisableRollback bool
		Force           bool
		Leader          bool
		NodeSelector    string
		Adopt           bool
		Preflight       bool

		// StateOnly indicates that the command will only change the instance-selected
		// resources provisioned state value to `provisioned` without any provisioning
		// actions.
		StateOnly bool
	}
)

func (t *CmdObjectInstanceProvision) Run(kind string) error {
	mergedSelector := commoncmd.MergeSelector("", t.ObjectSelector, kind, "")
	return objectaction.New(
		objectaction.WithObjectSelector(mergedSelector),
		objectaction.WithRID(t.RID),
		objectaction.WithTag(t.Tag),
		objectaction.WithSubset(t.Subset),
		objectaction.WithSlaves(t.Slaves),
		objectaction.WithAllSlaves(t.AllSlaves),
		objectaction.WithMaster(t.Master),
		objectaction.WithLocal(t.Local),
		objectaction.WithOutput(t.Output),
		objectaction.WithSort(t.Sort),
		objectaction.WithColor(t.Color),
		objectaction.WithIgnoreNotFound(t.IgnoreNotFound),
		objectaction.WithAsyncTime(t.Time),
		objectaction.WithAsyncWait(t.Wait),
		objectaction.WithAsyncWatch(t.Watch),
		objectaction.WithAsyncFollow(t.Follow),
		objectaction.WithRemoteNodes(t.NodeSelector),
		objectaction.WithRemoteFunc(func(ctx context.Context, p naming.Path, nodename string) (interface{}, error) {
			c, err := client.New()
			if err != nil {
				return nil, err
			}
			params := api.PostInstanceActionProvisionParams{}
			if t.Adopt {
				params.Adopt = &t.Adopt
			}
			if t.Preflight {
				params.Preflight = &t.Preflight
			}
			if t.Force {
				v := true
				params.Force = &v
			}
			if t.DisableRollback {
				v := true
				params.DisableRollback = &v
			}
			if t.Force {
				v := true
				params.Force = &v
			}
			if t.Leader {
				v := true
				params.Leader = &v
			}
			if t.OptsResourceSelector.RID != "" {
				params.Rid = &t.OptsResourceSelector.RID
			}
			if t.StateOnly {
				params.StateOnly = &t.StateOnly
			}
			if t.OptsResourceSelector.Subset != "" {
				params.Subset = &t.OptsResourceSelector.Subset
			}
			if t.OptsResourceSelector.Tag != "" {
				params.Tag = &t.OptsResourceSelector.Tag
			}
			if t.OptsEncap.Master {
				params.Master = &t.OptsEncap.Master
			}
			if t.OptsEncap.AllSlaves {
				params.Slaves = &t.OptsEncap.AllSlaves
			}
			if len(t.OptsEncap.Slaves) > 0 {
				params.Slave = &t.OptsEncap.Slaves
			}
			if t.OptTo.To != "" {
				params.To = &t.OptTo.To
			}
			{
				sessionID := xsession.SessionID().UUID()
				params.SessionID = &sessionID
			}
			response, err := c.PostInstanceActionProvisionWithResponse(ctx, nodename, p.Namespace, p.Kind, p.Name, &params)
			if err != nil {
				return nil, err
			}
			switch {
			case response.JSON200 != nil:
				return *response.JSON200, nil
			case response.JSON401 != nil:
				return nil, fmt.Errorf("%s: node %s: %s", p, nodename, *response.JSON401)
			case response.JSON403 != nil:
				return nil, fmt.Errorf("%s: node %s: %s", p, nodename, *response.JSON403)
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
			ctx = actioncontext.WithLockDisabled(ctx, t.Disable)
			ctx = actioncontext.WithLockTimeout(ctx, t.Timeout)
			ctx = actioncontext.WithTo(ctx, t.To)
			ctx = actioncontext.WithForce(ctx, t.Force)
			ctx = actioncontext.WithLeader(ctx, t.Leader)
			ctx = actioncontext.WithAdopt(ctx, t.Adopt)
			ctx = actioncontext.WithPreflight(ctx, t.Preflight)
			ctx = actioncontext.WithRollbackDisabled(ctx, t.DisableRollback)
			if t.StateOnly {
				return nil, o.SetProvisioned(ctx)
			} else {
				return nil, o.Provision(ctx)
			}
		}),
	).Do()
}
