package rescontainerlxc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"

	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/drivers/rescontainer"
)

// drbdSourceRe matches the root filesystem, or the source of a mount, a line
// of a lxc configuration names by a /dev/drbdN.
var drbdSourceRe = regexp.MustCompile(`(?m)^([ \t]*lxc\.(?:rootfs|rootfs\.path|mount\.entry)[ \t]*=[ \t]*(?:[a-z]+:)?)(/dev/drbd[0-9]+)([ \t\r]|$)`)

// drbdSources returns the /dev/drbdN a configuration names.
func drbdSources(b []byte) []string {
	l := make([]string, 0)
	for _, m := range drbdSourceRe.FindAllSubmatch(b, -1) {
		l = append(l, string(m[2]))
	}
	return l
}

// configWithDrbdPaths returns the configuration with the /dev/drbdN replaced
// as told, the rest of it left as it is.
func configWithDrbdPaths(b []byte, paths map[string]string) []byte {
	return drbdSourceRe.ReplaceAllFunc(b, func(match []byte) []byte {
		m := drbdSourceRe.FindSubmatch(match)
		if p, ok := paths[string(m[2])]; ok {
			return []byte(string(m[1]) + p + string(m[3]))
		}
		return match
	})
}

// doDrbd names the drbd volumes of the object by their resource in the
// configuration file of the container, which the nodes may share, when it has
// the /dev/drbdN they have on a node, and refuses a configuration left on the
// drbd of another object, or not telling which of the object it names.
func (t *T) doDrbd(ctx context.Context) error {
	cf, err := t.configFile(ctx)
	if errors.Is(err, errConfigFileNotFound) {
		return nil
	} else if err != nil {
		return err
	}
	b, err := os.ReadFile(cf)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if len(drbdSources(b)) == 0 {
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
	return t.doDrbdVolumes(cf, b, rescontainer.DrbdVolumes(ctx, obj.(object.Actor).Resources(), config))
}

func (t *T) doDrbdVolumes(cf string, b []byte, volumes []rescontainer.DrbdVolume) error {
	sources := drbdSources(b)
	paths, ambiguous := rescontainer.StableDrbdPaths(sources, volumes)
	if err := rescontainer.AmbiguousDrbdError(ambiguous, volumes); err != nil {
		return fmt.Errorf("%s: %w", cf, err)
	}
	if len(paths) > 0 {
		for from, to := range paths {
			t.Log().Infof("replace %s by %s in %s", from, to, cf)
		}
		info, err := os.Stat(cf)
		if err != nil {
			return err
		}
		if err := os.WriteFile(cf, configWithDrbdPaths(b, paths), info.Mode()); err != nil {
			return err
		}
		for i, p := range sources {
			if to, ok := paths[p]; ok {
				sources[i] = to
			}
		}
	}
	if err := rescontainer.ForeignDrbdError(sources, volumes); err != nil {
		return fmt.Errorf("%s: %w", cf, err)
	}
	return nil
}
