package rescontainer

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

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

// canBe says a /dev/drbdN of this minor, in a container configuration written
// on any node, can name the volume.
func (t DrbdVolume) canBe(minor string) bool {
	return t.Minor == minor || (!t.Held && slices.Contains(t.Minors, minor))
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
// another: see AmbiguousDrbdError.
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
			if v.canBe(minor) {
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

// ForeignDrbdError says one of the paths of a container configuration, as they
// are once the stable ones are written, is a /dev/drbdN that is no volume of
// the object, while the container is not given one of these.
//
// A container given all of them may have been given by hand, too, a drbd om
// does not manage. Its /dev/drbd/by-res link names the same resource on every
// node, and is not questioned.
func ForeignDrbdError(paths []string, volumes []DrbdVolume) error {
	used := make(map[string]any)
	for _, p := range paths {
		if minor, ok := drbd.MinorOfPath(RealDevpath(p)); ok {
			used[minor] = nil
		}
	}
	own := make(map[string]any)
	unused := make([]string, 0)
	for _, v := range volumes {
		own[v.Minor] = nil
		if _, ok := used[v.Minor]; !ok && !v.Held && !slices.Contains(paths, v.Path) {
			unused = append(unused, v.Path)
		}
	}
	if len(unused) == 0 {
		return nil
	}
	for _, p := range paths {
		minor, ok := drbd.MinorOfPath(p)
		if !ok {
			continue
		}
		if _, ok := own[minor]; !ok {
			return fmt.Errorf("%s is not a drbd of the service, which does not use its own %s: name the drbd to use by its /dev/drbd/by-res path", p, strings.Join(unused, ", "))
		}
	}
	return nil
}

// AmbiguousDrbdError says a path of a container configuration is one volume of
// the object on a node and another one on another node, nil for none: nothing
// tells the node the configuration was written on.
func AmbiguousDrbdError(ambiguous []string, volumes []DrbdVolume) error {
	if len(ambiguous) == 0 {
		return nil
	}
	p := ambiguous[0]
	minor, _ := drbd.MinorOfPath(p)
	candidates := make([]string, 0)
	for _, v := range volumes {
		if v.canBe(minor) {
			candidates = append(candidates, v.Path)
		}
	}
	return fmt.Errorf("%s is one drbd of the service on a node, and another one on another node: name the drbd to use by its /dev/drbd/by-res path, among %s", p, strings.Join(candidates, ", "))
}

// RealDevpath returns the device a path leads to, and the path itself when it
// leads nowhere.
func RealDevpath(p string) string {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	return p
}
