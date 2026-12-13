package object

import (
	"sort"

	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/core/manifest"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/resourceid"
	"github.com/opensvc/om3/v3/util/key"
)

// keywordLookupScan is the keyword lookup as it was before its caches: the
// drivers of the section allocated and their keywords scanned at each call.
// The tests compare keywordLookup with it.
func keywordLookupScan(store keywords.Store, k key.T, kind naming.Kind, sectionType string) *keywords.Keyword {
	switch k.Section {
	case "data", "env", "labels":
		return &keywords.Keyword{
			Option:   "*",
			Scopable: kind != naming.KindInvalid,
			Inherit:  keywords.InheritLeaf,
		}
	}
	driverGroup := driver.GroupUnknown
	rid, err := resourceid.Parse(k.Section)
	if err == nil {
		driverGroup = rid.DriverGroup()
	}
	if driverGroup == driver.GroupVolume {
		sectionType = ""
	}
	var drivers driver.Registry
	if k.Section == "*" && driverGroup == driver.GroupUnknown {
		drivers = driver.All
	} else if sectionType != "" || driver.DefaultDriver[driverGroup] != "" {
		drivers = driver.All.WithID(driverGroup, sectionType)
	} else {
		drivers = driver.All.WithGroup(driverGroup)
	}
	ids := make(driver.IDs, 0, len(drivers))
	for id := range drivers {
		ids = append(ids, id)
	}
	sort.Sort(ids)
	for _, id := range ids {
		allocator, ok := drivers[id].Allocator.(func() resource.Driver)
		if !ok {
			continue
		}
		if kw := keywords.Store(manifest.Get(allocator()).Keywords()).Lookup(k, kind, sectionType); kw != nil {
			return kw
		}
	}
	return store.Lookup(k, kind, sectionType)
}
