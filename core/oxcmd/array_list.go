package oxcmd

import (
	"context"
	"fmt"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/output"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/daemon/api"
)

type (
	CmdArrayList struct {
		OptsGlobal
	}
)

func (t *CmdArrayList) Run() error {

	var arr api.ArrayList

	c, err := client.New()
	if err != nil {
		return err
	}

	params := api.GetArrayParams{}

	resp, err := c.GetArrayWithResponse(context.Background(), &params)
	if err != nil {
		return err
	}
	switch resp.StatusCode() {
	case 200:
		arr = *resp.JSON200
	case 401:
		return fmt.Errorf("%s", resp.JSON401)
	case 403:
		return fmt.Errorf("%s", resp.JSON403)
	case 500:
		return fmt.Errorf("%s", resp.JSON500)
	default:
		return fmt.Errorf("unexpected status code: %d", resp.StatusCode())
	}

	// The arrays the selector names, as the path form "ox
	// system/array/freenas ls" does: an array object by its path, an
	// array of the cluster configuration by the one migrating it makes.
	items, err := commoncmd.SelectOfKind(arr.Items, naming.KindArray, func(item api.ArrayItem) naming.Path {
		if item.Path != nil && *item.Path != "" {
			return commoncmd.KindPath(naming.KindArray, *item.Path)
		}
		return commoncmd.KindPath(naming.KindArray, item.Name)
	}, t.ObjectSelector)
	if err != nil {
		return err
	}
	arr.Items = items

	render := func(items api.ArrayItems) error {
		return output.Renderer{
			DefaultOutput: commoncmd.ArrayListOutput,
			Output:        t.Output,
			Sort:          t.Sort,
			Color:         t.Color,
			Data: commoncmd.ListingData(t.Output, arr, func() any {
				lines := make([]commoncmd.ArrayLine, len(items))
				for i, item := range items {
					var path string
					if item.Path != nil {
						path = *item.Path
					}
					lines[i] = commoncmd.NewArrayLine(item.Name, item.Type, path)
				}
				return lines
			}),
			Colorize: rawconfig.Colorize,
		}.Print()
	}

	return render(arr.Items)
}
