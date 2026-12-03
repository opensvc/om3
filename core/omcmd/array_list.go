package omcmd

import (
	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/core/naming"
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
	// The arrays the selector names, as the path form "om
	// system/array/freenas ls" does: an array object by its path, an
	// array of the cluster configuration by the one migrating it makes.
	arrays, err := commoncmd.SelectOfKind(n.ListArrays(), naming.KindArray, ArrayItemPath, t.ObjectSelector)
	if err != nil {
		return err
	}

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

// ArrayItemPath returns the path an array is selected by: the path of an
// array object, system/array/<name> for an array of the cluster
// configuration, the one migrating it makes.
func ArrayItemPath(item object.ArrayItem) naming.Path {
	if item.Path != "" {
		return commoncmd.KindPath(naming.KindArray, item.Path)
	}
	return commoncmd.KindPath(naming.KindArray, item.Name)
}
