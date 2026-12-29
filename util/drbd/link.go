package drbd

import (
	"path/filepath"
	"regexp"
)

// linkRoot is where the udev rule of drbd names the devices by their resource.
// A variable for the tests.
var linkRoot = "/dev/drbd/by-res"

var regexMinorPath = regexp.MustCompile(`^/dev/drbd([0-9]+)$`)

// MinorOfPath returns the minor a /dev/drbdN path names, and false for any
// other path: a link of /dev/drbd/by-res names a resource, on every node.
func MinorOfPath(p string) (string, bool) {
	m := regexMinorPath.FindStringSubmatch(p)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// StablePath returns the link udev names the volume of the resource by, the
// same on every node and at every boot, when it leads to dev, the /dev/drbdN
// the volume has on this node, and dev otherwise: the resource is down, or the
// node has not the udev rule of drbd.
//
// drbd 8 gives the link of a resource of a single volume no volume number.
func StablePath(res, volume, dev string) string {
	real, err := filepath.EvalSymlinks(dev)
	if err != nil {
		return dev
	}
	for _, p := range []string{
		filepath.Join(linkRoot, res, volume),
		filepath.Join(linkRoot, res),
	} {
		if target, err := filepath.EvalSymlinks(p); err == nil && target == real {
			return p
		}
	}
	return dev
}
