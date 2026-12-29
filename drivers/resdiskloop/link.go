package resdiskloop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"

	"github.com/opensvc/om3/v3/util/loop"
)

// linkRoot is where the links naming the loop devices are made: in /dev,
// emptied at boot as the loop devices are. A variable for the tests.
var linkRoot = "/dev/opensvc"

// linkPath returns the name the loop device keeps, whatever the /dev/loopN the
// kernel gives it, the same on every node: a drbd configuration, read by every
// node, names its disks once. It is made of the id of the object, not of its
// path, so it outlives a rename. It is empty for an object with no id.
func (t *T) linkPath() string {
	if t.ObjectID == uuid.Nil {
		return ""
	}
	name := strings.NewReplacer("#", ".", "/", ".").Replace(t.RID())
	return filepath.Join(linkRoot, t.ObjectID.String(), name+".0")
}

// link makes the link to dev, the loop device of the file. A link to the loop
// device of another file is left, and refused: it is the one of an object of
// the same id, as a configuration file copied by hand makes, which would have
// its device replaced by this one. A link to a loop device gone is replaced.
func (t *T) link(ctx context.Context, lo *loop.T, dev string) error {
	p := t.linkPath()
	if p == "" {
		return nil
	}
	target, err := os.Readlink(p)
	switch {
	case err == nil && target == dev:
		return nil
	case err == nil:
		if entry, err := lo.Get(ctx, target); err != nil {
			return err
		} else if entry != nil && entry.BackFile != t.File {
			return fmt.Errorf("%s names %s, the loop device of %s: give the object an id of its own if another has the same, or remove the link if nothing uses it", p, target, entry.BackFile)
		}
		if err := os.Remove(p); err != nil {
			return err
		}
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		return err
	}
	t.Log().Infof("link %s to %s", p, dev)
	return os.Symlink(dev, p)
}

// unlink removes the link to dev, and the directory of the object when it is
// the last one. The link to another device is the one of another object.
func (t *T) unlink(dev string) error {
	p := t.linkPath()
	if p == "" || !t.isLinked(dev) {
		return nil
	}
	t.Log().Infof("unlink %s", p)
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	_ = os.Remove(filepath.Dir(p))
	return nil
}

// unlinkGone removes the link left by a loop device not deleted by the stop, as
// by a losetup -d: the kernel may give its number to another file, which the
// link would then lead to. A number given already may be the one of an object
// of the same id, which made the link: it is left, and reported.
func (t *T) unlinkGone(ctx context.Context, lo *loop.T) error {
	p := t.linkPath()
	if p == "" {
		return nil
	}
	target, err := os.Readlink(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if entry, err := lo.Get(ctx, target); err != nil {
		return fmt.Errorf("%s is left: %w", p, err)
	} else if entry != nil {
		return fmt.Errorf("%s is left: it names %s, now the loop device of %s: remove it if no other object has the same id", p, target, entry.BackFile)
	}
	return t.unlink(target)
}

// isLinked says whether the link leads to dev.
func (t *T) isLinked(dev string) bool {
	p := t.linkPath()
	if p == "" {
		return false
	}
	target, err := os.Readlink(p)
	return err == nil && target == dev
}
