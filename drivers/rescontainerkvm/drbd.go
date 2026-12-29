package rescontainerkvm

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"

	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/drivers/rescontainer"
	"github.com/opensvc/om3/v3/util/drbd"
	"github.com/opensvc/om3/v3/util/hostname"
)

var drbdSourceRe = regexp.MustCompile(`(<source\b[^>]*\bdev=['"])(/dev/drbd[0-9]+)(['"])`)

// definitionWithDrbdPaths returns the definition of a domain with the sources
// of its disks replaced as told, the rest of it left as libvirt wrote it.
func definitionWithDrbdPaths(b []byte, paths map[string]string) []byte {
	return drbdSourceRe.ReplaceAllFunc(b, func(match []byte) []byte {
		m := drbdSourceRe.FindSubmatch(match)
		p, ok := paths[string(m[2])]
		if !ok {
			return match
		}
		return slices.Concat(m[1], []byte(p), m[3])
	})
}

func diskSources(disks []moveDisk) []string {
	l := make([]string, len(disks))
	for i, d := range disks {
		l[i] = d.Source
	}
	return l
}

func hasDrbdMinor(disks []moveDisk) bool {
	return slices.ContainsFunc(disks, func(d moveDisk) bool {
		_, ok := drbd.MinorOfPath(d.Source)
		return ok
	})
}

// doDrbd names the drbd volumes of the object by their resource in the
// definition file of the domain, which has the /dev/drbdN of a node when a
// former agent wrote it, and refuses a definition left on the drbd of another
// object, or not telling which of the object it names.
func (t *T) doDrbd(ctx context.Context) error {
	disks, err := t.moveDisks()
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("read the disks of %s: %w", t.Name, err)
	}
	if !hasDrbdMinor(disks) {
		return nil
	}
	config, err := rescontainer.GetDrbdConfig()
	if err != nil {
		return fmt.Errorf("read the drbd devices of %s: %w", t.Name, err)
	}
	obj, err := t.obj()
	if err != nil {
		return err
	}
	return t.doDrbdVolumes(disks, rescontainer.DrbdVolumes(ctx, obj.(object.Actor).Resources(), config))
}

func (t *T) doDrbdVolumes(disks []moveDisk, volumes []rescontainer.DrbdVolume) error {
	sources := diskSources(disks)
	paths, ambiguous := rescontainer.StableDrbdPaths(sources, volumes)
	if err := rescontainer.AmbiguousDrbdError(ambiguous, volumes); err != nil {
		return t.drbdSourceError(err)
	}
	if len(paths) > 0 {
		for from, to := range paths {
			t.Log().Infof("replace %s by %s in %s", from, to, t.configFile())
		}
		if err := rewriteDefinition(t.configFile(), func(b []byte) ([]byte, error) {
			return definitionWithDrbdPaths(b, paths), nil
		}); err != nil {
			return err
		}
		for i, p := range sources {
			if to, ok := paths[p]; ok {
				sources[i] = to
			}
		}
	}
	if err := rescontainer.ForeignDrbdError(sources, volumes); err != nil {
		return t.drbdSourceError(err)
	}
	return nil
}

func (t *T) drbdSourceError(err error) error {
	return fmt.Errorf("the source of a disk in the definition of %s: %w, with virsh edit %s", t.Name, err, t.Name)
}

// checkMoveDrbd refuses to move a guest whose definition names a drbd by a
// /dev/drbdN the destination gives to another resource. The definition it runs
// with is the one sent, and the persistent one follows. A start corrects the
// persistent one, for the guest to run with from then.
func (t *T) checkMoveDrbd(ctx context.Context, to string) error {
	var config *drbd.Config
	for _, dump := range []func(context.Context) ([]byte, error){t.liveDefinition, t.inactiveDefinition} {
		b, err := dump(ctx)
		if err != nil {
			return err
		}
		disks, err := parseMoveDisks(bytes.NewReader(b))
		if err != nil {
			return fmt.Errorf("read the disks of %s: %w", t.Name, err)
		}
		if !hasDrbdMinor(disks) {
			continue
		}
		if config == nil {
			if config, err = rescontainer.GetDrbdConfig(); err != nil {
				return fmt.Errorf("read the drbd devices of %s: %w", to, err)
			}
		}
		if err := moveDrbdError(t.Name, disks, config, hostname.Hostname(), to); err != nil {
			return err
		}
	}
	return nil
}

func moveDrbdError(name string, disks []moveDisk, config *drbd.Config, from, to string) error {
	for _, d := range disks {
		minor, ok := drbd.MinorOfPath(d.Source)
		if !ok {
			continue
		}
		r, volumeName, ok := config.GetResourceOfMinor(from, minor)
		if !ok {
			continue
		}
		host, ok := r.GetHost(to)
		if !ok {
			continue
		}
		volume, ok := host.GetVolume(volumeName)
		if !ok || volume.Device.Minor == minor {
			continue
		}
		return fmt.Errorf("%s has its disk %s on %s, the drbd %s here, which is %s on %s: stop and start the guest, which names it the same on every node, then move it",
			name, d.Target, d.Source, r.Name, volume.Device.Path, to)
	}
	return nil
}
