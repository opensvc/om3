package icfg

import (
	"slices"
	"strings"

	"github.com/opensvc/om3/v3/core/datarecv"
	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/resourceid"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/util/key"
)

// getUses returns the cfg, sec, registry and vol objects the resources of
// the object use on this node, as it evaluates the configuration, sorted:
// the datastores they read keys of, by name or by a pattern of their name,
// the registries and the registry_creds secs their pulls log in with, the
// store objects their syncs write into, and the vol objects the volume
// resources are. A disabled resource uses
// nothing, never being started.
func (t *Manager) getUses(cf *xconfig.T) []string {
	l := make([]string, 0)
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
		// The store object a sync.store writes its runs into.
		if s := cf.GetString(key.New(section, "store")); strings.Contains(s, naming.Separator) && !strings.HasPrefix(strings.TrimSpace(s), "from ") {
			if p, err := naming.ParsePathRel(s, t.path.Namespace); err == nil && p.Kind == naming.KindStore {
				add(p.String())
			}
		}
	}
	if group == driver.GroupContainer || group == driver.GroupTask {
		// The registry object a pull logs in with, or the sec of
		// registry_creds, read at each pull.
		if s := cf.GetString(key.New(section, "registry")); s != "" {
			if p, err := naming.ParsePathRel(s, t.path.Namespace); err == nil && p.Kind == naming.KindRegistry {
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
