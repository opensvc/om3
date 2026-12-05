package omcmd

import (
	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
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
	n, err := object.NewNode()
	if err != nil {
		return err
	}
	// The arrays the selector names, as the path form "om
	// system/array/freenas ls" does: an array object by its path, an
	// array of the cluster configuration by the one migrating it makes,
	// the arrays of the other namespaces too.
	arrays, err := commoncmd.SelectOfKind(n.ListAllArrays(), naming.KindArray, ArrayItemPath, t.ObjectSelector)
	if err != nil {
		return err
	}

	render := func(items []object.ArrayItem) error {
		return output.Renderer{
			DefaultOutput: commoncmd.ArrayListOutput,
			Output:        t.Output,
			Sort:          t.Sort,
			Color:         t.Color,
			Data: commoncmd.ListingData(t.Output, APIArrayList(items), func() any {
				lines := make([]commoncmd.ArrayLine, len(items))
				for i, item := range items {
					lines[i] = commoncmd.NewArrayLine(item.Name, item.Type, item.Path)
				}
				return lines
			}),
			Colorize: rawconfig.Colorize,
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

// APIArrayList is the list of the arrays items as the api answers it, an
// ArrayList, which the machine formats print, as ox array ls does.
func APIArrayList(items []object.ArrayItem) api.ArrayList {
	l := make(api.ArrayItems, 0, len(items))
	for _, item := range items {
		apiItem := api.ArrayItem{Name: item.Name, Type: item.Type}
		if item.Path != "" {
			path := item.Path
			apiItem.Path = &path
		}
		l = append(l, apiItem)
	}
	return api.ArrayList{Kind: "ArrayList", Items: l}
}
