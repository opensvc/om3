package instance

import (
	"iter"
	"slices"

	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/resourceid"
	"github.com/opensvc/om3/v3/core/status"
)

// availResources iterates over the resources the avail status aggregates,
// the ones of the encap instances included: neither optional, nor of a group
// saying no availability, as the syncs and the tasks.
func (t Status) availResources() iter.Seq[resource.Status] {
	return func(yield func(resource.Status) bool) {
		all := func(resources ResourceStatuses) bool {
			for rid, rstat := range resources {
				if rstat.IsOptional {
					continue
				}
				if id, err := resourceid.Parse(rid); err != nil || !CountsInAvail(id.DriverGroup()) {
					continue
				}
				if !yield(rstat) {
					return false
				}
			}
			return true
		}
		if !all(t.Resources) {
			return
		}
		for _, encap := range t.Encap {
			if !all(encap.Resources) {
				return
			}
		}
	}
}

// CountsInAvail says the resources of a driver group count in the avail
// status of the instance.
func CountsInAvail(group driver.Group) bool {
	return group != driver.GroupSync && group != driver.GroupTask
}

// HasStandbyDown says a standby resource of the instance is down: the avail
// status of an instance with nothing up is down, whether or not something was
// to be up.
func (t Status) HasStandbyDown() bool {
	for rstat := range t.availResources() {
		if rstat.IsStandby && rstat.Status == status.Down {
			return true
		}
	}
	return false
}

// IsRunning says the instance runs, if partly: a resource of it which is not
// standby is up, or warn.
//
// A drbd primary flagged standby does not tell it, though it counts as up in
// the avail status (resource.Status.StandsBy): the stop of an instance with two
// drbd demotes one before the other, and the first would be promoted again.
func (t Status) IsRunning() bool {
	for rstat := range t.availResources() {
		if !rstat.IsStandby && rstat.Status.Is(status.Up, status.Warn) {
			return true
		}
	}
	return false
}

// IsAccessible says the instance of a vol holds its paths and its devices
// here: up, n/a, or standby with nothing down, as a vol of standby resources
// only. A standby vol with a resource down does not have its filesystem
// mounted, and the paths in it are not there.
func (t Status) IsAccessible() bool {
	switch t.Avail {
	case status.Up, status.NotApplicable:
		return true
	case status.Standby:
		for rstat := range t.availResources() {
			if rstat.Status == status.Down {
				return false
			}
		}
		return true
	default:
		return false
	}
}

// FromOldAgent returns the encap status of an instance, the statuses an agent
// before 3.0.4 says of its standby resources read as this one says them.
//
// Such an agent says "stdby up" of any standby resource up, which reads as
// standby: it is up, unless it is a drbd which does not say it is primary. The
// guests keep their agent when the one of the node is upgraded.
func (t EncapStatus) FromOldAgent() EncapStatus {
	var resources ResourceStatuses
	for rid, rstat := range t.Resources {
		if rstat.Status != status.Standby || !rstat.IsStandby {
			continue
		}
		if rstat.Type == "disk.drbd" && !slices.ContainsFunc(rstat.Log, func(e resource.StatusLogEntry) bool { return e.Message == "Primary" }) {
			continue
		}
		if resources == nil {
			resources = make(ResourceStatuses, len(t.Resources))
			for k, v := range t.Resources {
				resources[k] = v
			}
		}
		rstat.Status = status.Up
		resources[rid] = rstat
	}
	if resources != nil {
		t.Resources = resources
	}
	return t
}
