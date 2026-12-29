package rescontainer

import (
	"context"
	"path/filepath"
	"slices"

	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/util/device"
	"github.com/opensvc/om3/v3/util/drbd"
	"github.com/opensvc/om3/v3/util/hostname"
)

// GetDrbdConfig reads the drbd configuration of the node. A variable for the
// tests.
var GetDrbdConfig = drbd.GetConfig

// DrbdVolume is a drbd volume of the object, up on this node.
//
// The nodes share the configuration of a container, and each gives a drbd the
// minor it has free: a configuration naming a /dev/drbdN, as om wrote them, is
// the one of a node, and opens on another node whatever drbd has this minor
// there.
type DrbdVolume struct {
	// Path names the volume on every node, when udev makes its link here.
	Path string

	// Minor is the one of this node, and Minors the ones of all the nodes.
	Minor  string
	Minors []string

	// Held says another resource of the object, as a filesystem, is on the
	// volume: it is not given to a container.
	Held bool
}

// DrbdVolumes returns the drbd volumes the resources expose, by themselves or
// through a volume object.
func DrbdVolumes(ctx context.Context, resources resource.Drivers, config *drbd.Config) []DrbdVolume {
	held := make(map[string]any)
	exposed := make([]string, 0)
	for _, r := range resources {
		if r.IsDisabled() || r.DriverID().Group == driver.GroupContainer {
			continue
		}
		if o, ok := r.(resource.SubDeviceser); ok {
			for _, dev := range o.SubDevices(ctx) {
				held[RealDevpath(dev.Path())] = nil
			}
		}
		switch r.DriverID().Group {
		case driver.GroupDisk, driver.GroupVolume:
		default:
			continue
		}
		if o, ok := r.(interface {
			ExposedDevices(context.Context) device.L
		}); ok {
			for _, dev := range o.ExposedDevices(ctx) {
				exposed = append(exposed, RealDevpath(dev.Path()))
			}
		}
	}
	l := make([]DrbdVolume, 0)
	for _, p := range exposed {
		minor, ok := drbd.MinorOfPath(p)
		if !ok || slices.ContainsFunc(l, func(v DrbdVolume) bool { return v.Minor == minor }) {
			continue
		}
		res, name, ok := config.GetResourceOfMinor(hostname.Hostname(), minor)
		if !ok {
			continue
		}
		_, isHeld := held[p]
		v := DrbdVolume{Path: drbd.StablePath(res.Name, name, p), Minor: minor, Held: isHeld}
		for _, host := range res.Hosts {
			if volume, ok := host.GetVolume(name); ok {
				v.Minors = append(v.Minors, volume.Device.Minor)
			}
		}
		l = append(l, v)
	}
	return l
}

// StableDrbdPaths returns, for the paths of a container configuration naming
// a volume by the /dev/drbdN it has on a node, the path naming it on every
// node, and the paths that can name several of the volumes, on one node or
// another, which are left as they are.
//
// A path naming a volume on another node only may also be the one of a drbd om
// does not manage. It is not replaced by a volume the configuration already
// names, nor by one another resource is on.
func StableDrbdPaths(paths []string, volumes []DrbdVolume) (map[string]string, []string) {
	named := make(map[string]any)
	for _, p := range paths {
		if minor, ok := drbd.MinorOfPath(RealDevpath(p)); ok {
			named[minor] = nil
		}
	}
	stable := make(map[string]string)
	ambiguous := make([]string, 0)
	for _, p := range paths {
		minor, ok := drbd.MinorOfPath(p)
		if !ok || stable[p] != "" || slices.Contains(ambiguous, p) {
			continue
		}
		candidates := make([]DrbdVolume, 0)
		for _, v := range volumes {
			if v.Minor == minor || (!v.Held && slices.Contains(v.Minors, minor)) {
				candidates = append(candidates, v)
			}
		}
		switch {
		case len(candidates) == 0:
			continue
		case len(candidates) > 1:
			ambiguous = append(ambiguous, p)
			continue
		}
		v := candidates[0]
		if v.Minor != minor {
			if _, ok := named[v.Minor]; ok {
				continue
			}
			named[v.Minor] = nil
		}
		if v.Path != p {
			stable[p] = v.Path
		}
	}
	return stable, ambiguous
}

// RealDevpath returns the device a path leads to, and the path itself when it
// leads nowhere.
func RealDevpath(p string) string {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	return p
}
