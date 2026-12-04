package omcmd

import (
	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/output"
	"github.com/opensvc/om3/v3/core/rawconfig"
)

type (
	CmdSwitchList struct {
		OptsGlobal
	}
)

// Run lists the SAN switches of the node, the ones the selector names, as
// the path form "om system/switch/sansw1 ls" does.
func (t *CmdSwitchList) Run() error {
	n, err := object.NewNode()
	if err != nil {
		return err
	}
	items, err := commoncmd.SelectOfKind(n.ListSwitches(), naming.KindSwitch, SwitchItemPath, t.ObjectSelector)
	if err != nil {
		return err
	}
	return output.Renderer{
		DefaultOutput: commoncmd.SwitchListOutput,
		Output:        t.Output,
		Sort:          t.Sort,
		Color:         t.Color,
		Data: commoncmd.ListingData(t.Output, items, func() any {
			lines := make([]commoncmd.SwitchLine, len(items))
			for i, item := range items {
				lines[i] = commoncmd.NewSwitchLine(item.Name, item.Type, item.Path)
			}
			return lines
		}),
		Colorize: rawconfig.Colorize,
	}.Print()
}

// SwitchItemPath returns the path a switch is selected by: the path of a
// switch object, system/switch/<name> for a switch of the node or cluster
// configuration, the one migrating it makes.
func SwitchItemPath(item object.SwitchItem) naming.Path {
	if item.Path != "" {
		return commoncmd.KindPath(naming.KindSwitch, item.Path)
	}
	return commoncmd.KindPath(naming.KindSwitch, item.Name)
}
