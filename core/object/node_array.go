package object

import (
	"sort"
	"strings"

	"github.com/opensvc/om3/v3/core/array"
	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/util/key"
)

type ArrayItem struct {
	Name string `json:"name"`
	Type string `json:"type"`

	// Path is the array object, empty for an array of the cluster
	// configuration.
	Path string `json:"path,omitempty"`
}

func init() {
	array.ObjectConfig = arrayObjectConfig
}

// arrayObjectConfig returns the array object ref names and its
// configuration: a name alone is system/array/<name>, false when that object
// does not exist, the array#<name> section of the cluster configuration
// then naming the array. An array object of another namespace is one of a
// namespaced driver, or none.
func arrayObjectConfig(ref string) (naming.Path, *xconfig.T, bool) {
	ref = strings.TrimPrefix(ref, "array#")
	p, err := naming.ParseRef(ref, naming.KindArray, naming.NsSys)
	if err != nil || !p.Exists() {
		return p, nil, false
	}
	o, err := NewArray(p, WithVolatile(true))
	if err != nil {
		return p, nil, false
	}
	cfg := o.Config()
	if p.Namespace != naming.NsSys && !driver.IsNamespaced(driver.NewID(driver.GroupArray, cfg.GetString(key.New("DEFAULT", "type")))) {
		// Root's alone, in the system namespace: see driver.Namespaced.
		return p, nil, false
	}
	return p, cfg, true
}

// ArrayObjectsNamed returns the array objects of the system namespace whose
// name keyword is name: the name the array answers to on its api, or the
// serial number of a symmetrix, which the collector names an array with, the
// v2 sections having been named otherwise. Such sections migrated to objects
// keep their name keyword.
func ArrayObjectsNamed(name string) naming.Paths {
	l := make(naming.Paths, 0)
	if name == "" {
		return l
	}
	for _, p := range arrayObjectPaths() {
		_, cfg, ok := arrayObjectConfig(p.String())
		if !ok {
			continue
		}
		if cfg.GetString(key.New("DEFAULT", "name")) == name {
			l = append(l, p)
		}
	}
	return l
}

// arrayObjectPaths returns the array objects of the system namespace
// installed on the node. It is replaced by the tests.
var arrayObjectPaths = func() naming.Paths {
	return installedSystemObjects(naming.KindArray)
}

// namespacedArrayObjectPaths returns the array objects installed on the node
// in the namespaces other than system, sorted by path.
func namespacedArrayObjectPaths() naming.Paths {
	paths, err := naming.InstalledPaths()
	if err != nil {
		return nil
	}
	l := make(naming.Paths, 0)
	for _, p := range paths {
		if p.Kind == naming.KindArray && p.Namespace != naming.NsSys {
			l = append(l, p)
		}
	}
	sort.Slice(l, func(i, j int) bool { return l[i].String() < l[j].String() })
	return l
}

// installedSystemObjects returns the objects of the kind installed on the
// node in the system namespace, sorted by name.
func installedSystemObjects(kind naming.Kind) naming.Paths {
	paths, err := naming.InstalledPaths()
	if err != nil {
		return nil
	}
	l := make(naming.Paths, 0)
	for _, p := range paths {
		if p.Kind == kind && p.Namespace == naming.NsSys {
			l = append(l, p)
		}
	}
	sort.Slice(l, func(i, j int) bool { return l[i].Name < l[j].Name })
	return l
}

// Array returns the driver of the array a name or a path names, nil when
// none does or no driver serves its type: the array object of the system
// namespace a name alone names, or else the array#<name> section of the node
// or cluster configuration.
//
// The driver is chosen by the type the array declares, not by its name:
// looking a driver up by the name of the array only ever worked for an array
// named after its own type.
func (t *Node) Array(name string) array.Driver {
	if p, cfg, ok := arrayObjectConfig(name); ok {
		d := array.GetDriver(cfg.GetString(key.New("DEFAULT", "type")))
		if d == nil {
			return nil
		}
		d.SetObject(p, cfg)
		return d
	}
	if !strings.HasPrefix(name, "array#") {
		name = "array#" + name
	}
	arrayType := t.MergedConfig().Get(key.New(name, "type"))
	if arrayType == "" {
		return nil
	}
	p := array.GetDriver(arrayType)
	if p == nil {
		return nil
	}
	p.SetName(name)
	p.SetConfig(t.MergedConfig())
	return p
}

func (t *Node) Arrays() []array.Driver {
	l := make([]array.Driver, 0)
	for _, item := range t.ListArrays() {
		p := t.Array(item.Name)
		if p == nil {
			continue
		}
		l = append(l, p)
	}
	return l
}

// ListAllArrays returns the arrays ListArrays does, then the array objects of
// the other namespaces, of a driver serving a namespace (see
// driver.Namespaced), by path: the arrays a command lists, or selects one
// of, as "om array -s ns1/array/ceph". Their names may be the ones of
// arrays of the system namespace: a name alone still names the system one,
// and ListArrays, which the push and the pools read by name, leaves them out.
func (t *Node) ListAllArrays() []ArrayItem {
	l := t.ListArrays()
	for _, p := range namespacedArrayObjectPaths() {
		_, cfg, ok := arrayObjectConfig(p.String())
		if !ok {
			continue
		}
		l = append(l, ArrayItem{Name: p.Name, Path: p.String(), Type: cfg.GetString(key.New("DEFAULT", "type"))})
	}
	return l
}

// ListArrays returns the arrays of the node: the array#<name> sections of
// the cluster configuration, in their order, an array object of the system
// namespace replacing the section of its name, then the other array objects
// by name.
func (t *Node) ListArrays() []ArrayItem {
	objects := make(map[string]ArrayItem)
	for _, p := range arrayObjectPaths() {
		item := ArrayItem{Name: p.Name, Path: p.String()}
		if o, err := NewArray(p, WithVolatile(true)); err == nil {
			item.Type = o.Config().GetString(key.New("DEFAULT", "type"))
		}
		objects[p.Name] = item
	}
	l := make([]ArrayItem, 0)
	for _, s := range t.MergedConfig().SectionStrings() {
		name, ok := strings.CutPrefix(s, "array#")
		if !ok {
			continue
		}
		if item, ok := objects[name]; ok {
			l = append(l, item)
			delete(objects, name)
			continue
		}
		l = append(l, ArrayItem{
			Name: name,
			Type: t.MergedConfig().Get(key.New(s, "type")),
		})
	}
	for _, p := range arrayObjectPaths() {
		if item, ok := objects[p.Name]; ok {
			l = append(l, item)
		}
	}
	return l
}
