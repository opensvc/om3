package oxcmd

import (
	"bytes"
	"context"
	"io"
	"os"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/objectselector"
)

type (
	CmdObjectKeyDecode struct {
		OptsGlobal
		Name string
	}
)

func (t *CmdObjectKeyDecode) Run(kind string) error {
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
	for _, path := range paths {
		if !path.Kind.HoldsKeys() {
			continue
		}
		if err := t.RunForPath(ctx, c, path); err != nil {
			return err
		}
	}
	return nil
}

func (t *CmdObjectKeyDecode) RunForPath(ctx context.Context, c *client.T, path naming.Path) error {
	b, err := commoncmd.ObjectDataKey(ctx, c, path, t.Name)
	if err != nil {
		return err
	}
	_, err = io.Copy(os.Stdout, bytes.NewReader(b))
	return err
}
