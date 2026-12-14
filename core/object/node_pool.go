package object

import (
	"context"
	"path/filepath"
	"slices"
	"strings"

	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/env"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/pool"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/util/key"
)

func (t *Node) ShowPoolsByName(ctx context.Context, name string) pool.StatusList {
	l := pool.NewStatusList()
	for _, p := range t.Pools() {
		if name != "" && name != p.Name() {
			continue
		}
		l = l.Add(ctx, p, true)
	}
	return l
}

func (t *Node) ShowPools(ctx context.Context) pool.StatusList {
	l := pool.NewStatusList()
	for _, p := range t.Pools() {
		l = l.Add(ctx, p, true)
	}
	return l
}

// Pools returns the pools of the node: the pool#<name> sections of the
// cluster configuration, in their order, a pool object of the system
// namespace replacing the section of its name, then the other pool objects
// of the system namespace by name, the pool objects of the other namespaces
// by path, which is their name, and the implicit shm and default pools when
// nothing names them. A pool object of a namespace other than system whose
// driver is not namespaced is none: see driver.Namespaced.
func (t *Node) Pools() []pool.Pooler {
	l := make([]pool.Pooler, 0)
	config := t.MergedConfig()
	for _, name := range t.ListPools() {
		var p pool.Pooler
		if strings.Contains(name, naming.Separator) {
			if path, err := naming.ParsePath(name); err == nil {
				p = newPoolFromObject(path, config)
			}
		} else {
			switch path := (naming.Path{Namespace: naming.NsSys, Kind: naming.KindPool, Name: name}); {
			case path.Exists():
				p = newPoolFromObject(path, config)
			case config.HasSectionString("pool#" + name):
				p = pool.New(name, config)
			case name == "shm":
				p = implicitPool("shm", "shm", config)
			case name == "default":
				// A loop file is what the size of a volume is a
				// limit of, with nothing to set up. In a directory,
				// a volume could fill the disk of the node whatever
				// size the namespace claimed.
				p = implicitPool("default", "loop", config)
			}
		}
		if p == nil {
			continue
		}
		l = append(l, p)
	}
	return l
}

// poolObjectPaths returns the pool objects installed on the node, of every
// namespace, sorted by path. It is replaced by the tests.
//
// Only the pool directories of the namespaces are read: listing every object
// installed to keep the pools read the directory of every namespace and
// kind, twice on each listing of the pools, as nmon does at each load of
// their status.
var poolObjectPaths = func() naming.Paths {
	if kind := naming.ParseKind(env.Kind()); kind != naming.KindInvalid && kind != naming.KindPool {
		return nil
	}
	envNamespace := env.Namespace()
	l := make(naming.Paths, 0)
	for _, pattern := range []string{
		filepath.Join(rawconfig.Paths.Etc, naming.KindPool.String(), "*.conf"),
		filepath.Join(rawconfig.Paths.EtcNs, "*", naming.KindPool.String(), "*.conf"),
	} {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			return nil
		}
		for _, match := range matches {
			p, err := naming.ConfigFilePath(match)
			if err != nil || p.Kind != naming.KindPool {
				continue
			}
			if envNamespace != "" && envNamespace != p.Namespace {
				continue
			}
			l = append(l, p)
		}
	}
	slices.SortFunc(l, func(a, b naming.Path) int { return strings.Compare(a.String(), b.String()) })
	return l
}

// newPoolFromObject returns the pool the pool object describes, nil when
// its type names no driver, or a driver whose pools are not namespaced for
// a pool object of a namespace other than system, the arrays of the cluster
// configuration read in node.
func newPoolFromObject(path naming.Path, node pool.Config) pool.Pooler {
	o, err := NewPool(path, WithVolatile(true))
	if err != nil {
		return nil
	}
	cfg := o.Config()
	poolType := cfg.GetString(key.New("DEFAULT", "type"))
	if path.Namespace != naming.NsSys && !driver.IsNamespaced(driver.NewID(driver.GroupPool, poolType)) {
		return nil
	}
	fn := pool.Driver(poolType)
	if fn == nil {
		return nil
	}
	p := fn()
	p.SetDriver(poolType)
	p.SetObject(path, cfg, node)
	return p
}

// implicitPool returns a pool the node has with no configuration section,
// allocated by the driver registered for its type, and nil when the binary
// links no such driver.
func implicitPool(name, poolType string, config pool.Config) pool.Pooler {
	fn := pool.Driver(poolType)
	if fn == nil {
		return nil
	}
	p := fn()
	p.SetName(name)
	p.SetDriver(poolType)
	p.SetConfig(config)
	return p
}

// ListPools returns the names of the pools of the node, in the order Pools
// returns them, a pool object of a namespace other than system named by its
// path.
func (t *Node) ListPools() []string {
	objects := make(map[string]bool)
	paths := poolObjectPaths()
	for _, p := range paths {
		if p.Namespace == naming.NsSys {
			objects[p.Name] = true
		}
	}
	l := make([]string, 0)
	for _, s := range t.MergedConfig().SectionStrings() {
		name, ok := strings.CutPrefix(s, "pool#")
		if !ok {
			continue
		}
		l = append(l, name)
		delete(objects, name)
	}
	others := make([]string, 0)
	for _, p := range paths {
		switch {
		case p.Namespace != naming.NsSys:
			others = append(others, p.String())
		case objects[p.Name]:
			l = append(l, p.Name)
		}
	}
	l = append(l, others...)
	for _, name := range []string{"shm", "default"} {
		if !slices.Contains(l, name) {
			l = append(l, name)
		}
	}
	return l
}
