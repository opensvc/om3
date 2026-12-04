package icfg

import (
	"slices"
	"strings"

	"github.com/opensvc/om3/v3/core/datarecv"
	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/resourceid"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/util/key"
)

// getUses returns the cfg, sec, registry and vol objects the resources of
// the object use on this node, as it evaluates the configuration, sorted:
// the datastores they read keys of, by name or by a pattern of their name,
// the registries and the registry_creds secs their pulls log in with, the
// store objects their syncs write into, the network objects they join, the
// array objects their disks are made on, and the vol objects the volume
// resources are. A disabled resource uses
// nothing, never being started.
func (t *Manager) getUses(cf *xconfig.T) []string {
	l := make([]string, 0)
	if t.path.Kind == naming.KindVol {
		// The pool object the vol takes its storage from, of the system
		// namespace or of its own, a pool of the cluster configuration
		// being none.
		if s := cf.GetString(key.New("DEFAULT", "pool")); s != "" {
			if p, err := naming.ParseRef(s, naming.KindPool, t.path.Namespace); err == nil && objectExists(p) {
				l = append(l, p.String())
			}
		}
	}
	for _, section := range cf.SectionStrings() {
		for _, s := range t.getSectionUses(cf, section) {
			if !slices.Contains(l, s) {
				l = append(l, s)
			}
		}
	}
	slices.Sort(l)
	return l
}

// objectExists says the network, pool or array object exists on the node. It is
// replaced by the tests.
var objectExists = func(p naming.Path) bool {
	return p.Exists()
}

// arrayUsable says the array object exists and the objects of the namespace
// may use it: one of their namespace or of the system namespace, or one of
// another namespace whose share admits theirs, as arrayceph.Connect judges
// it at each start. An array a namespace may not use is no use of its
// objects, which would hold it from its owner's purge, and the uses they
// publish say nothing of it, not even whether it exists.
var arrayUsable = func(p naming.Path, namespace string) bool {
	if !objectExists(p) {
		return false
	}
	if p.Namespace == namespace || p.Namespace == naming.NsSys {
		return true
	}
	o, err := object.NewArray(p, object.WithVolatile(true))
	return err == nil && o.Allow(namespace)
}

// getSectionUses returns what the resource of the section uses, as getUses
// says it for the object: nothing for a section that is no resource, or a
// disabled one.
func (t *Manager) getSectionUses(cf *xconfig.T, section string) []string {
	rid, err := resourceid.Parse(section)
	if err != nil {
		return nil
	}
	group := rid.DriverGroup()
	if group == driver.GroupUnknown {
		return nil
	}
	if cf.GetBool(key.New(section, "disable")) {
		return nil
	}
	var l []string
	add := func(s string) {
		if s != t.path.String() && !slices.Contains(l, s) {
			l = append(l, s)
		}
	}
	get := func(option string) []string {
		return cf.GetStrings(key.New(section, option))
	}
	for _, s := range datarecv.SectionDatastores(get, t.path.Namespace) {
		add(s)
	}
	if group == driver.GroupVolume {
		name := cf.GetString(key.New(section, "name"))
		if p, err := naming.NewPath(t.path.Namespace, naming.KindVol, name); err == nil {
			add(p.String())
		}
	}
	if group == driver.GroupSync {
		// The store object a sync.store writes its runs into, a bare
		// name the one the cluster offers.
		if s := strings.TrimSpace(cf.GetString(key.New(section, "store"))); s != "" && !strings.HasPrefix(s, "from ") {
			if p, err := naming.ParseRef(s, naming.KindStore, t.path.Namespace); err == nil {
				add(p.String())
			}
		}
	}
	if group == driver.GroupIP || group == driver.GroupDisk || group == driver.GroupContainer {
		// The network objects an ip, a drbd disk or a vm join, a
		// network of the cluster configuration being none.
		for _, name := range get("network") {
			if p, err := naming.NewPath(naming.NsSys, naming.KindNetwork, name); err == nil && objectExists(p) {
				add(p.String())
			}
		}
	}
	if group == driver.GroupDisk {
		// The array object a disk is made on, a vol of a rados pool
		// mapping its image with the keyring of the array at each
		// start, an array of the cluster configuration being none.
		if s := cf.GetString(key.New(section, "array")); s != "" {
			if p, err := naming.ParseRef(s, naming.KindArray, t.path.Namespace); err == nil && arrayUsable(p, t.path.Namespace) {
				add(p.String())
			}
		}
	}
	if group == driver.GroupContainer || group == driver.GroupTask {
		// The registry object a pull logs in with, or the sec of
		// registry_creds, read at each pull.
		if s := cf.GetString(key.New(section, "registry")); s != "" {
			if p, err := naming.ParseRef(s, naming.KindRegistry, t.path.Namespace); err == nil && strings.Contains(s, naming.Separator) {
				add(p.String())
			}
		}
		if name := cf.GetString(key.New(section, "registry_creds")); name != "" {
			if p, err := naming.NewPath(t.path.Namespace, naming.KindSec, name); err == nil {
				add(p.String())
			}
		}
	}
	slices.Sort(l)
	return l
}
