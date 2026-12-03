package object

import (
	"context"
	"slices"
	"strings"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/pool"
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
// by name, and the implicit shm and default pools when nothing names them.
func (t *Node) Pools() []pool.Pooler {
	l := make([]pool.Pooler, 0)
	config := t.MergedConfig()
	for _, name := range t.ListPools() {
		var p pool.Pooler
		switch {
		case poolObjectExists(name):
			p = newPoolFromObject(name, config)
		case config.HasSectionString("pool#" + name):
			p = pool.New(name, config)
		case name == "shm":
			p = implicitPool("shm", "shm", config)
		case name == "default":
			// A loop file is what the size of a volume is a limit of,
			// with nothing to set up. In a directory, a volume could
			// fill the disk of the node whatever size the namespace
			// claimed.
			p = implicitPool("default", "loop", config)
		}
		if p == nil {
			continue
		}
		l = append(l, p)
	}
	return l
}

// poolObjectPaths returns the pool objects of the system namespace
// installed on the node. It is replaced by the tests.
var poolObjectPaths = func() naming.Paths {
	return installedSystemObjects(naming.KindPool)
}

// poolObjectExists says the pool object system/pool/<name> exists.
func poolObjectExists(name string) bool {
	return naming.Path{Namespace: naming.NsSys, Kind: naming.KindPool, Name: name}.Exists()
}

// newPoolFromObject returns the pool the pool object system/pool/<name>
// describes, nil when its type names no driver, the arrays of the cluster
// configuration read in node.
func newPoolFromObject(name string, node pool.Config) pool.Pooler {
	path := naming.Path{Namespace: naming.NsSys, Kind: naming.KindPool, Name: name}
	o, err := NewPool(path, WithVolatile(true))
	if err != nil {
		return nil
	}
	cfg := o.Config()
	poolType := cfg.GetString(key.New("DEFAULT", "type"))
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
// returns them.
func (t *Node) ListPools() []string {
	objects := make(map[string]bool)
	for _, p := range poolObjectPaths() {
		objects[p.Name] = true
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
	for _, p := range poolObjectPaths() {
		if objects[p.Name] {
			l = append(l, p.Name)
		}
	}
	for _, name := range []string{"shm", "default"} {
		if !slices.Contains(l, name) {
			l = append(l, name)
		}
	}
	return l
}
