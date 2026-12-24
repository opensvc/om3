package xconfig

import (
	"errors"
	"slices"
	"strings"

	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/core/resourceid"
	"github.com/opensvc/om3/v3/util/key"
)

// NamedResources returns the ids of the resources of the configuration the
// value of the key k names, as the node impersonate reads it: by a reference
// to one of their keywords or properties, as "{disk#1.exposed_devs[0]}", met
// in the value or in the keywords it references, and by their id, as
// "disk#1 disk#2", for a keyword taking them.
//
// The references to the resources are not resolved: the resources are named
// whether they are up or not, provisioned or not, and nothing runs.
func (t *T) NamedResources(k key.T, kw *keywords.Keyword, impersonate string) []string {
	var l []string
	add := func(section string) bool {
		rid, err := resourceid.Parse(section)
		if err != nil || rid.DriverGroup() == driver.GroupUnknown || !t.HasSectionString(section) {
			return false
		}
		if section != k.Section && !slices.Contains(l, section) {
			l = append(l, section)
		}
		return true
	}
	trace := newDereferenceTrace()
	trace.deferred = func(ref string) bool {
		refKey, err := key.ParseWithDefaultSection(ref, k.Section)
		if err != nil || refKey.Section == k.Section {
			return false
		}
		return add(refKey.Section)
	}
	v, _, err := t.evalDescopeStringAs(k, kw, impersonate, false, trace)
	if errors.Is(err, ErrExist) && kw.Inherit == keywords.InheritLeaf2Head {
		v, _, _ = t.evalDescopeStringAs(kw.DefaultKey(), kw, impersonate, false, trace)
	}
	if kw.References != nil {
		for _, rid := range referencedRIDs(*kw.References, v, kw.Candidates) {
			add(rid)
		}
	}
	return l
}

// IsSetAs says whether the configuration holds a value for the key k on the
// node impersonate, in its section or inherited from DEFAULT, rather than
// leave the default of the keyword.
func (t *T) IsSetAs(k key.T, kw *keywords.Keyword, impersonate string) bool {
	if v, err := t.mayDescope(k, kw, impersonate); err == nil {
		return strings.TrimSpace(v) != ""
	}
	if kw.Inherit != keywords.InheritLeaf2Head {
		return false
	}
	v, err := t.mayDescope(kw.DefaultKey(), kw, impersonate)
	return err == nil && strings.TrimSpace(v) != ""
}
