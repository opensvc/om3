package commoncmd

import (
	"slices"
	"strings"

	"github.com/opensvc/om3/v3/core/backup"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/objectselector"
)

// StorePath returns the path a store is selected by: the path of a store
// object, <namespace>/store/<name> for a store a sec of the namespace
// declares, from <sec> store#<name>, and system/store/<name> for a store of
// the cluster configuration, the one migrating it makes.
func StorePath(ref string) naming.Path {
	if fields := strings.Fields(ref); len(fields) == 3 && fields[0] == "from" {
		sec, err := naming.ParsePath(fields[1])
		if err == nil {
			return naming.Path{Namespace: sec.Namespace, Kind: naming.KindStore, Name: strings.TrimPrefix(fields[2], backup.SectionPrefix)}
		}
	}
	if p, err := naming.ParsePath(ref); err == nil && p.Kind == naming.KindStore {
		return p
	}
	return naming.Path{Namespace: naming.NsSys, Kind: naming.KindStore, Name: ref}
}

// SelectStores returns the stores of items the selector of a store command
// selects, with the -n/--namespace of the command, as the objects of the
// store kind, each by StorePath of its reference: all of them with no
// selector and no namespace.
func SelectStores[T any](items []T, ref func(T) string, selector string) ([]T, error) {
	expression := MergeSelector("", selector, naming.KindStore.String(), "")
	if expression == "" {
		return items, nil
	}
	paths := make(naming.Paths, 0, len(items))
	for _, item := range items {
		paths = append(paths, StorePath(ref(item)))
	}
	selected, err := objectselector.New(expression, objectselector.WithPaths(paths), objectselector.WithConfigFilterDisabled()).Expand()
	if err != nil {
		return nil, err
	}
	l := make([]T, 0, len(items))
	for _, item := range items {
		if slices.Contains(selected, StorePath(ref(item))) {
			l = append(l, item)
		}
	}
	return l, nil
}
