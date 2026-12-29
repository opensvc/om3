package object

import (
	"slices"
	"strings"

	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/resourceid"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/util/key"
)

// Standby says why a resource is standby.
type Standby struct {
	// For is the standby resource built on this one, making it standby. It
	// is empty for a resource its own standby keyword makes standby.
	For string
}

// StandbyOf returns the resources of the configuration that are standby on
// the node, the local one when empty, by resource id.
//
// A resource is standby when its standby keyword says so, by its value or by
// the default of its driver. One whose configuration does not set the
// keyword is standby too when a standby resource is built on it, as the
// logical volume a drbd replicates, and the volume group of that logical
// volume: a resource is not up with what it is built on down. The names read
// are the ones of the keywords marked RestsOn, references to a resource or
// resource ids. A path or a name written as such leads to no resource.
//
// It is not deduced for:
//
//   - a resource saying standby=false: its configuration is right.
//   - a shared resource, nor through it: started on the nodes not running
//     the object, a non clustered filesystem would be mounted twice. One
//     saying standby=true is meant to be up there, and takes what it is
//     built on along.
//   - a resource of another group than disk and fs. Starting a volume starts
//     another object, its filesystem included.
//
// An object may be left with standby resources only, or the syncs of an object
// with standby ones only to read: a fs.flag resource, not standby, is what
// tells the node it runs on.
//
// The disabled resources are not told apart: a resource below a replica
// disabled for a while stays as it is.
//
// Every reader of what is standby, as the actions, the daemon and the
// claims, asks it here, or they would not agree.
func StandbyOf(cfg *xconfig.T, nodename string) map[string]Standby {
	m := make(map[string]Standby)
	if cfg == nil || cfg.Referrer == nil {
		return m
	}
	isTrue := func(section, option string) bool {
		v, err := cfg.EvalAs(key.New(section, option), nodename)
		if err != nil {
			return false
		}
		b, ok := v.(bool)
		return ok && b
	}
	var queue []string
	for _, section := range cfg.SectionStrings() {
		if resourceGroup(section) == driver.GroupUnknown {
			continue
		}
		if isTrue(section, "standby") {
			m[section] = Standby{}
			queue = append(queue, section)
		}
	}
	for len(queue) > 0 {
		rid := queue[0]
		queue = queue[1:]
		for _, below := range restsOn(cfg, rid, nodename) {
			if _, ok := m[below]; ok {
				continue
			}
			switch resourceGroup(below) {
			case driver.GroupDisk, driver.GroupFS:
			default:
				continue
			}
			k := key.New(below, "standby")
			kw := cfg.Referrer.KeywordLookup(k, cfg.SectionType(k))
			if kw == nil || cfg.IsSetAs(k, kw, nodename) || isTrue(below, "shared") {
				continue
			}
			m[below] = Standby{For: rid}
			queue = append(queue, below)
		}
	}
	return m
}

// restsOn returns the resources the resource rid is built on, as its keywords
// marked RestsOn name them.
func restsOn(cfg *xconfig.T, rid, nodename string) []string {
	var l, done []string
	sectionType := cfg.SectionType(key.New(rid, "standby"))
	for _, k := range slices.Concat(cfg.Keys(rid), cfg.Keys("DEFAULT")) {
		option, _, _ := strings.Cut(k, "@")
		if slices.Contains(done, option) {
			continue
		}
		done = append(done, option)
		optionKey := key.New(rid, option)
		kw := cfg.Referrer.KeywordLookup(optionKey, sectionType)
		if kw == nil || !kw.RestsOn {
			continue
		}
		for _, below := range cfg.NamedResources(optionKey, kw, nodename) {
			if !slices.Contains(l, below) {
				l = append(l, below)
			}
		}
	}
	return l
}

// resourceGroup returns the driver group of the resource of a section, and
// GroupUnknown for a section of no resource.
func resourceGroup(section string) driver.Group {
	rid, err := resourceid.Parse(section)
	if err != nil {
		return driver.GroupUnknown
	}
	return rid.DriverGroup()
}
