package omcmd

import (
	"context"

	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/nodeaction"
	"github.com/opensvc/om3/v3/core/object"
)

type (
	CmdArrayPush struct {
		OptsGlobal
	}
)

// Run pushes the configuration of the arrays the selector selects to the
// collector, every array when none is: an array whose driver reports
// nothing is said to have nothing to push, and fails nothing.
func (t *CmdArrayPush) Run() error {
	return nodeaction.New(
		nodeaction.WithLocal(true),
		nodeaction.WithFormat(t.Output),
		nodeaction.WithSort(t.Sort),
		nodeaction.WithColor(t.Color),
		nodeaction.WithLocalFunc(func() (interface{}, error) {
			n, err := object.NewNode()
			if err != nil {
				return nil, err
			}
			items, err := commoncmd.SelectOfKind(n.ListArrays(), naming.KindArray, ArrayItemPath, t.ObjectSelector)
			if err != nil {
				return nil, err
			}
			return n.PushArrayItems(context.Background(), items)
		}),
	).Do()
}
