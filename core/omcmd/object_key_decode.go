package omcmd

import (
	"context"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/objectaction"
)

type (
	CmdObjectKeyDecode struct {
		OptsGlobal
		Name string
	}
)

func (t *CmdObjectKeyDecode) Run(kind string) error {
	mergedSelector := commoncmd.MergeSelector("", t.ObjectSelector, kind, "")
	return objectaction.New(
		objectaction.WithColor(t.Color),
		objectaction.WithIgnoreNotFound(t.IgnoreNotFound),
		objectaction.WithOutput(t.Output),
		objectaction.WithSort(t.Sort),
		objectaction.WithObjectSelector(mergedSelector),
		// An object with no instance on this node is decoded by a node
		// holding it, asked through the daemon.
		objectaction.WithPeerFunc(func(ctx context.Context, c *client.T, p naming.Path) (any, error) {
			return commoncmd.ObjectDataKey(ctx, c, p, t.Name)
		}),
		objectaction.WithLocalFunc(func(ctx context.Context, p naming.Path) (interface{}, error) {
			store, err := object.NewDataStore(p)
			if err != nil {
				return nil, err
			}
			return store.DecodeKey(t.Name)
		}),
	).Do()
}
