package commoncmd

import (
	"fmt"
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
	return SelectOfKind(items, naming.KindStore, func(item T) naming.Path { return StorePath(ref(item)) }, selector)
}

// KindPath returns the path an item a listing of the kind names by ref is
// selected by: the path of an object of the kind, as a pool of a namespace
// is named, or system/<kind>/<name> for a bare name, the object of the
// system namespace or the section of the cluster configuration migrating it
// makes.
func KindPath(kind naming.Kind, ref string) naming.Path {
	if p, err := naming.ParsePath(ref); err == nil && p.Kind == kind && strings.Contains(ref, naming.Separator) {
		return p
	}
	return naming.Path{Namespace: naming.NsSys, Kind: kind, Name: ref}
}

// SelectOfKind returns the items the selector of a command of the kind
// selects, with the -n/--namespace of the command, as the objects of the
// kind, each by the path path says: all of them with no selector and no
// namespace. The path form, "om system/pool/default ls", is the selector
// system/pool/default.
func SelectOfKind[T any](items []T, kind naming.Kind, path func(T) naming.Path, selector string) ([]T, error) {
	expression := MergeSelector("", selector, kind.String(), "")
	if expression == "" {
		return items, nil
	}
	paths := make(naming.Paths, 0, len(items))
	for _, item := range items {
		paths = append(paths, path(item))
	}
	selected, err := objectselector.New(expression, objectselector.WithPaths(paths), objectselector.WithConfigFilterDisabled()).Expand()
	if err != nil {
		return nil, err
	}
	l := make([]T, 0, len(items))
	for _, item := range items {
		if slices.Contains(selected, path(item)) {
			l = append(l, item)
		}
	}
	return l, nil
}

// OneStore returns the one store of refs the selector of a store command
// selects, with the -n/--namespace of the command, as a command acting on
// one store, as the removal of a snapshot, names it: none selected, or more
// than one, is an error naming them.
func OneStore(refs []string, selector string) (string, error) {
	if selector == "" && SelectorNamespace == "" {
		return "", fmt.Errorf("name the store with -s, as -s system/store/tar1 or -s tar1")
	}
	l, err := SelectStores(refs, func(s string) string { return s }, selector)
	if err != nil {
		return "", err
	}
	switch len(l) {
	case 1:
		return l[0], nil
	case 0:
		return "", fmt.Errorf("no store selected by %q", selector)
	default:
		return "", fmt.Errorf("%d stores selected by %q, name one: %s", len(l), selector, strings.Join(l, ", "))
	}
}

// KindRef returns the name a keyword names the object at path by, as the
// listings of the kinds the system namespace offers show it: its name alone
// for an object of the system namespace, system/store/tar1 as tar1, and its
// path otherwise.
func KindRef(path string) string {
	if l := strings.Split(path, "/"); len(l) == 3 && l[0] == naming.NsSys {
		return l[2]
	}
	return path
}

// ArrayLine is an array as a listing shows it: the name a keyword names it
// by, the array object, empty for an array#<name> section of the cluster
// configuration, and its type.
type ArrayLine struct {
	Array  string `json:"array"`
	Object string `json:"object"`
	Type   string `json:"type"`
}

// ArrayListOutput is the columns of an array listing.
const ArrayListOutput = "tab=ARRAY:array,OBJECT:object,TYPE:type"

// NewArrayLine returns the array of that name, type and path, as a listing
// shows it.
func NewArrayLine(name, typ, path string) ArrayLine {
	line := ArrayLine{Array: name, Object: path, Type: typ}
	if path != "" {
		line.Array = KindRef(path)
	}
	return line
}

// SwitchLine is a SAN switch as a listing shows it: the name a keyword
// names it by, the switch object, empty for a switch#<name> section of the
// node or cluster configuration, and its type.
type SwitchLine struct {
	Switch string `json:"switch"`
	Object string `json:"object"`
	Type   string `json:"type"`
}

// SwitchListOutput is the columns of a switch listing.
const SwitchListOutput = "tab=SWITCH:switch,OBJECT:object,TYPE:type"

// NewSwitchLine returns the switch of that name, type and path, as a
// listing shows it.
func NewSwitchLine(name, typ, path string) SwitchLine {
	line := SwitchLine{Switch: name, Object: path, Type: typ}
	if path != "" {
		line.Switch = KindRef(path)
	}
	return line
}
