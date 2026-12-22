package omcmd

import (
	"context"

	"github.com/opensvc/om3/v3/core/actionrouter"
	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/objectselector"
	"github.com/opensvc/om3/v3/core/output"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/hostname"
)

type (
	CmdObjectKeyList struct {
		OptsGlobal
		Match string

		// Legacy renders the keys as the hidden "keys" command of the
		// 2.1 users does: a name per line, and an entry per object in the
		// machine formats.
		Legacy bool
	}

	// objectKeys are the keys of a datastore, and the node that read
	// them when it is known with no key to name it.
	objectKeys struct {
		path  naming.Path
		node  string
		items api.DataKeyListItems
	}
)

func (t *CmdObjectKeyList) Run(kind string) error {
	mergedSelector := commoncmd.MergeSelector("", t.ObjectSelector, kind, "")
	l, err := t.daemonKeys(mergedSelector)
	if client.IsDaemonDown(err) {
		// om runs where the configurations are: with the daemon down, it
		// reads them itself, and answers what the daemon would have for
		// the objects this node holds.
		l, err = t.localKeys(mergedSelector)
	}
	if err != nil {
		return err
	}
	if t.Legacy {
		return t.renderLegacy(l)
	}
	items := make(api.DataKeyListItems, 0)
	for _, e := range l {
		items = append(items, e.items...)
	}
	return output.Renderer{
		DefaultOutput: commoncmd.KeyListOutput,
		Output:        t.Output,
		Sort:          t.Sort,
		Color:         t.Color,
		Data:          api.DataKeyList{Kind: "DataKeyList", Items: items},
		Colorize:      rawconfig.Colorize,
	}.Print()
}

// renderLegacy prints the key names, a line each, or in the machine formats
// an entry per object, with the node that answered its keys. No node is
// named for an object with no key, read through the daemon: its answer is
// then empty, and names none.
func (t *CmdObjectKeyList) renderLegacy(l []objectKeys) error {
	results := make([]actionrouter.Result, 0, len(l))
	for _, e := range l {
		result := actionrouter.Result{Nodename: e.node, Path: e.path}
		names := make([]string, 0, len(e.items))
		for _, item := range e.items {
			names = append(names, item.Name)
			result.Nodename = item.Node
		}
		result.Data = names
		results = append(results, result)
	}
	return output.Renderer{
		Output: t.Output,
		Sort:   t.Sort,
		Color:  t.Color,
		Data:   results,
		HumanRenderer: func() string {
			s := ""
			for _, result := range results {
				for _, name := range result.Data.([]string) {
					s += name + "\n"
				}
			}
			return s
		},
		Colorize: rawconfig.Colorize,
	}.Print()
}

func (t *CmdObjectKeyList) expand(sel *objectselector.Selection) (naming.Paths, error) {
	if t.IgnoreNotFound {
		return sel.ExpandRelaxed()
	}
	return sel.MustExpand()
}

// daemonKeys asks the daemon for the keys: it knows the objects no
// instance of which is on this node, and asks a node holding them.
func (t *CmdObjectKeyList) daemonKeys(mergedSelector string) ([]objectKeys, error) {
	c, err := client.New()
	if err != nil {
		return nil, err
	}
	paths, err := t.expand(objectselector.New(mergedSelector, objectselector.WithClient(c)))
	if err != nil {
		return nil, err
	}
	l := make([]objectKeys, 0)
	for _, p := range paths {
		if !p.Kind.HoldsKeys() {
			continue
		}
		items, err := commoncmd.ObjectDataKeys(context.Background(), c, p, t.Match)
		if err != nil {
			return nil, err
		}
		l = append(l, objectKeys{path: p, items: items})
	}
	return l, nil
}

// localKeys answers the keys from the configuration files of this node,
// as the daemon does.
func (t *CmdObjectKeyList) localKeys(mergedSelector string) ([]objectKeys, error) {
	paths, err := t.expand(objectselector.New(mergedSelector, objectselector.WithLocal(true)))
	if err != nil {
		return nil, err
	}
	l := make([]objectKeys, 0)
	for _, p := range paths {
		if !p.Kind.HoldsKeys() {
			continue
		}
		items, err := commoncmd.LocalObjectDataKeys(p, t.Match)
		if err != nil {
			return nil, err
		}
		l = append(l, objectKeys{path: p, node: hostname.Hostname(), items: items})
	}
	return l, nil
}
