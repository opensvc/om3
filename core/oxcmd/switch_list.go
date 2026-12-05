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
	CmdSwitchList struct {
		OptsGlobal
	}
)

// Run lists the SAN switches of the node the api answers from, the ones
// the selector names, as the path form "ox system/switch/sansw1 ls" does.
func (t *CmdSwitchList) Run() error {
	c, err := client.New()
	if err != nil {
		return err
	}
	resp, err := c.GetSwitchWithResponse(context.Background())
	if err != nil {
		return err
	}
	var l api.SwitchList
	switch resp.StatusCode() {
	case 200:
		l = *resp.JSON200
	case 401:
		return fmt.Errorf("%s", resp.JSON401)
	case 403:
		return fmt.Errorf("%s", resp.JSON403)
	case 500:
		return fmt.Errorf("%s", resp.JSON500)
	default:
		return fmt.Errorf("unexpected status code: %d", resp.StatusCode())
	}
	items, err := commoncmd.SelectOfKind(l.Items, naming.KindSwitch, func(item api.SwitchItem) naming.Path {
		if item.Path != "" {
			return commoncmd.KindPath(naming.KindSwitch, item.Path)
		}
		return commoncmd.KindPath(naming.KindSwitch, item.Name)
	}, t.ObjectSelector)
	if err != nil {
		return err
	}
	l.Items = items
	return output.Renderer{
		DefaultOutput: commoncmd.SwitchListOutput,
		Output:        t.Output,
		Sort:          t.Sort,
		Color:         t.Color,
		Data: commoncmd.ListingData(t.Output, l, func() any {
			lines := make([]commoncmd.SwitchLine, len(items))
			for i, item := range items {
				lines[i] = commoncmd.NewSwitchLine(item.Name, item.Type, item.Path)
			}
			return lines
		}),
		Colorize: rawconfig.Colorize,
	}.Print()
}
