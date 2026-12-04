package omcmd

import (
	"context"
	"fmt"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/core/output"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/core/xerrors"
	"github.com/opensvc/om3/v3/daemon/api"
)

type (
	CmdObjectList struct {
		OptsGlobal
	}
)

func (t *CmdObjectList) Run(kind string) error {
	mergedSelector, selected := commoncmd.ObjectListSelector(kind, t.ObjectSelector)

	c, err := client.New()
	if err != nil {
		return err
	}
	params := api.GetObjectsParams{Path: &mergedSelector}
	resp, err := c.GetObjectsWithResponse(context.Background(), &params)
	if err != nil {
		return fmt.Errorf("api: %w", err)
	}
	switch resp.StatusCode() {
	case 200:
		// No object is no error for the listing of all the objects,
		// as on a cluster with none of the kind: a selector the user
		// wrote matching none is.
		if len(resp.JSON200.Items) == 0 && selected {
			if t.IgnoreNotFound {
				return nil
			}
			return fmt.Errorf("%s: %w", mergedSelector, xerrors.ObjectNotFound)
		}
		return output.Renderer{
			DefaultOutput: commoncmd.ObjectListOutput(kind),
			Output:        t.Output,
			Sort:          t.Sort,
			Color:         t.Color,
			Data:          resp.JSON200,
			Colorize:      rawconfig.Colorize,
		}.Print()
	case 400:
		return fmt.Errorf("%s", resp.JSON400)
	case 401:
		return fmt.Errorf("%s", resp.JSON401)
	case 403:
		return fmt.Errorf("%s", resp.JSON403)
	case 500:
		return fmt.Errorf("%s", resp.JSON500)
	case 503:
		// The daemon is starting, its objects not discovered yet.
		return fmt.Errorf("%s", resp.JSON503)
	default:
		return fmt.Errorf("unexpected status code: %d", resp.StatusCode())
	}
}
