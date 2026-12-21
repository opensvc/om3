package oxcmd

import (
	"context"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/objectselector"
	"github.com/opensvc/om3/v3/core/output"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/daemon/api"
)

type (
	CmdObjectKeyList struct {
		OptsGlobal
		Match string
	}
)

func (t *CmdObjectKeyList) Run(kind string) error {
	mergedSelector := commoncmd.MergeSelector("", t.ObjectSelector, kind, "")
	ctx := context.Background()
	c, err := client.New()
	if err != nil {
		return err
	}
	// A selector selecting no object is an error, as om answers it,
	// unless --ignore-not-found.
	sel := objectselector.New(mergedSelector, objectselector.WithClient(c))
	var paths naming.Paths
	if t.IgnoreNotFound {
		paths, err = sel.ExpandRelaxed()
	} else {
		paths, err = sel.MustExpand()
	}
	if err != nil {
		return err
	}
	result := api.DataKeyList{
		Kind:  "DataKeyList",
		Items: make(api.DataKeyListItems, 0),
	}
	for _, path := range paths {
		if !path.Kind.HoldsKeys() {
			continue
		}
		if moreKeys, err := t.RunForPath(ctx, c, path); err != nil {
			return err
		} else {
			result.Items = append(result.Items, moreKeys...)
		}
	}
	return output.Renderer{
		DefaultOutput: commoncmd.KeyListOutput,
		Output:        t.Output,
		Sort:          t.Sort,
		Color:         t.Color,
		Data:          result,
		Colorize:      rawconfig.Colorize,
	}.Print()
}

func (t *CmdObjectKeyList) RunForPath(ctx context.Context, c *client.T, path naming.Path) (api.DataKeyListItems, error) {
	return commoncmd.ObjectDataKeys(ctx, c, path, t.Match)
}
