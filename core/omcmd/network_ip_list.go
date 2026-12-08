package omcmd

import (
	"context"
	"fmt"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/core/output"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/daemon/api"
)

type (
	CmdNetworkIPList struct {
		OptsGlobal
		Name string
	}
)

func (t *CmdNetworkIPList) Run() error {
	c, err := client.New()
	if err != nil {
		return err
	}
	params := api.GetNetworkIPParams{}
	if t.Name != "" {
		params.Name = &t.Name
	}
	resp, err := c.GetNetworkIPWithResponse(context.Background(), &params)
	if err != nil {
		return fmt.Errorf("api: %w", err)
	}
	var pb api.Problem
	switch resp.StatusCode() {
	case 200:
		// The addresses of the networks the selector names, as the path
		// form "om system/network/backend1 ip list" does: a network, an
		// object of the system namespace only, is named by its name or its
		// path system/network/<name>. The selector names networks, not the
		// objects holding the addresses, and a network holding none is an
		// empty listing.
		items, err := commoncmd.SelectNetworkRows(c, resp.JSON200.Items, func(item api.NetworkIP) string { return item.Network.Name }, t.ObjectSelector)
		if err != nil {
			return err
		}
		resp.JSON200.Items = items
		return output.Renderer{
			DefaultOutput: "tab=OBJECT:path,NODE:node,RID:rid,IP:ip,NET_NAME:network.name,NET_TYPE:network.type",
			Output:        t.Output,
			Sort:          t.Sort,
			Color:         t.Color,
			Data:          resp.JSON200,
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
