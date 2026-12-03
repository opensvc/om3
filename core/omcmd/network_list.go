package omcmd

import (
	"context"
	"fmt"
	"math/big"
	"strings"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/output"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/sizeconv"
	"github.com/opensvc/om3/v3/util/unstructured"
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
		cols := "NAME:name,TYPE:type,NETWORK:network,SIZE:size,USED:used,FREE:free,ERRORS:errors"
		convertToFloat64 := func(bi big.Int) float64 {
			f, _ := bi.Float64()
			return f
		}
		views := make(unstructured.List, len(resp.JSON200.Items))
		for i, network := range resp.JSON200.Items {
			u := map[string]any{
				"name":    network.Name,
				"type":    network.Type,
				"network": network.Network,
				"size":    sizeconv.BSizeCompact(convertToFloat64(network.Size)),
				"used":    sizeconv.BSizeCompact(convertToFloat64(network.Used)),
				"free":    sizeconv.BSizeCompact(convertToFloat64(network.Free)),
				// Why a network is not set up, as its ranges
				// overlapping another's.
				"errors": joinErrors(network.Errors),
			}
			views[i] = u
		}
		lines := commoncmd.ListingData(t.Output, *resp.JSON200, func() any { return views })
		return output.Renderer{
			DefaultOutput: "tab=" + cols,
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

// joinErrors is the errors of a network, as a column says them.
func joinErrors(l *[]string) string {
	if l == nil {
		return ""
	}
	return strings.Join(*l, "; ")
}
