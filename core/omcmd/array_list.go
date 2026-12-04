package omcmd

import (
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/output"
	"github.com/opensvc/om3/v3/core/rawconfig"
)

type (
	CmdArrayList struct {
		OptsGlobal
	}
)

func (t *CmdArrayList) Run() error {

	n, err := object.NewNode()
	if err != nil {
		return err
	}
	arrays := n.ListArrays()

	cols := "NAME:name,TYPE:type,PATH:path"

	render := func(items []object.ArrayItem) error {
		return output.Renderer{
			DefaultOutput: "tab=" + cols,
			Output:        t.Output,
			Sort:          t.Sort,
			Color:         t.Color,
			Data:          items,
			Colorize:      rawconfig.Colorize,
		}.Print()
	}

	return render(arrays)
}
