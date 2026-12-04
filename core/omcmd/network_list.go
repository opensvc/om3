package omcmd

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
	CmdNetworkList struct {
		OptsGlobal
		Name string
	}
)

func (t *CmdNetworkList) Run() error {
	c, err := client.New()
	if err != nil {
		return err
	}
	params := api.GetNetworksParams{}
	if t.Name != "" {
		params.Name = &t.Name
	}
	resp, err := c.GetNetworksWithResponse(context.Background(), &params)
	if err != nil {
		return err
	}
	var pb api.Problem
	switch resp.StatusCode() {
	case 200:
		// The networks the selector names, as the path form "om
		// system/network/default ls" does.
		items, err := commoncmd.SelectOfKind(resp.JSON200.Items, naming.KindNetwork, func(item api.Network) naming.Path { return commoncmd.KindPath(naming.KindNetwork, item.Name) }, t.ObjectSelector)
		if err != nil {
			return err
		}
		resp.JSON200.Items = items
		lines := commoncmd.ListingData(t.Output, *resp.JSON200, func() any { return commoncmd.NetworkViews(resp.JSON200.Items) })
		return output.Renderer{
			DefaultOutput: commoncmd.NetworkListOutput,
			Output:        t.Output,
			Sort:          t.Sort,
			Color:         t.Color,
			Data:          lines,
			Colorize:      rawconfig.Colorize,
		}.Print()
	case 401:
		pb = *resp.JSON401
	case 403:
		pb = *resp.JSON403
	case 500:
		pb = *resp.JSON500
	}
	return fmt.Errorf("%s", pb)
}
