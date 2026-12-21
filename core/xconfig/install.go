package xconfig

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/util/file"
	"github.com/opensvc/om3/v3/util/lock"
)

type (
	// Base is the configuration file a write was checked against, as read
	// before the checks.
	//
	// A write is checked, by whoever writes, against the configuration read
	// before it, and lands as a whole file. A file another writer changed
	// in between is replaced by one checked against its predecessor, which
	// puts back what the other write changed, without its checks. A write
	// given a Base lands only if the file is still that Base.
	Base struct {
		data   []byte
		exists bool

		// landing is run as the write lands, see Landing.
		landing func() (done func(landed bool), err error)

		// kept makes the base one the file is only to be kept against:
		// the write lands over the file whatever it holds, and is
		// refused with ErrConfigDeleted when the file is gone.
		kept bool
	}
)

var (
	// ErrConfigChanged is a write refused because the configuration file
	// is no longer the Base it was checked against.
	ErrConfigChanged = errors.New("the configuration changed while the write was checked")

	// ErrConfigDeleted is a write refused because the configuration file
	// it was loaded from is gone: the object was deleted meanwhile, and
	// the write would create it again.
	ErrConfigDeleted = errors.New("the configuration was deleted while the command ran, as by a delete of the object")

	// installLockTimeout bounds the wait for the lock of a configuration
	// file, which its holders keep for a rename and a sync.
	installLockTimeout = 10 * time.Second
)

// ReadBase reads the configuration file at p as the Base of a write, before
// the write is checked. A file missing is a Base too: the write lands only if
// nobody created the file meanwhile.
func ReadBase(p string) (Base, error) {
	data, err := os.ReadFile(p)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return Base{}, nil
	case err != nil:
		return Base{}, err
	}
	return Base{data: data, exists: true}, nil
}

// Exists says whether the configuration file existed when the base was read.
func (t Base) Exists() bool {
	return t.exists
}

// Landing returns the base with fn run as the write lands: under the lock of
// the file, once the file is found to be the base, before it is replaced.
// What fn does is then done by the write that lands alone, never by one
// refused, as one losing a race with another. An error of fn refuses the
// write. done, if any, is run once the write is over, saying whether the
// file was replaced, on an error of fn too, for what fn did before failing.
//
// A base given several runs them in the order given, one failing refusing
// the write without the next run, and every done of those run is run.
func (t Base) Landing(fn func() (done func(landed bool), err error)) Base {
	previous := t.landing
	if previous == nil {
		t.landing = fn
		return t
	}
	t.landing = func() (func(bool), error) {
		done1, err := previous()
		if err != nil {
			return done1, err
		}
		done2, err := fn()
		return func(landed bool) {
			if done2 != nil {
				done2(landed)
			}
			if done1 != nil {
				done1(landed)
			}
		}, err
	}
	return t
}

// SetBase makes the next write of the configuration land only over base,
// and fail with ErrConfigChanged otherwise.
func (t *T) SetBase(base Base) {
	t.base = &base
}

// installLockPath is the file locked while a configuration file is replaced.
//
// It is kept out of the configuration directory, where the daemon watches
// the files, in the lock directory, at the path the configuration file has
// in the configuration directory. A configuration file out of it is locked
// by a hidden file beside it.
func installLockPath(p string) string {
	if rawconfig.Paths.Lock != "" && rawconfig.Paths.Etc != "" {
		if rel, err := filepath.Rel(rawconfig.Paths.Etc, p); err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return filepath.Join(rawconfig.Paths.Lock, "config", rel)
		}
	}
	return filepath.Join(filepath.Dir(p), "."+filepath.Base(p)+".lock")
}

// install replaces the configuration file at dst with the file at src, under
// the lock every writer of dst takes, and only over base when there is one.
//
// The lock makes the comparison with the base and the rename one step: no
// other write lands between the two, whether the daemon, another om process
// or the replication of a peer's file makes it. It is a flock(2) lock, which
// the kernel releases when its holder dies.
func install(src, dst string, base *Base) error {
	return installSync(src, dst, base, true)
}

// installSync is install, syncing dst after the rename when syncDst is
// set. A caller that synced src before leaves it unset: the rename only
// moves data already on stable storage.
func installSync(src, dst string, base *Base, syncDst bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), installLockTimeout)
	defer cancel()
	unlock, err := lock.Exclusive(ctx, installLockPath(dst))
	if err != nil {
		return err
	}
	defer unlock()
	if base != nil && base.kept {
		if _, err := os.Stat(dst); errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: %s is not written", ErrConfigDeleted, dst)
		} else if err != nil {
			return err
		}
	} else if base != nil {
		current, err := ReadBase(dst)
		if err != nil {
			return err
		}
		if current.exists != base.exists || !bytes.Equal(current.data, base.data) {
			return fmt.Errorf("%w: %s", ErrConfigChanged, dst)
		}
		if base.landing != nil {
			done, err := base.landing()
			if err != nil {
				if done != nil {
					done(false)
				}
				return err
			}
			err = os.Rename(src, dst)
			if done != nil {
				done(err == nil)
			}
			if err != nil || !syncDst {
				return err
			}
			return file.Sync(dst)
		}
	}
	if err := os.Rename(src, dst); err != nil {
		return err
	}
	if !syncDst {
		return nil
	}
	return file.Sync(dst)
}

// InstallFile replaces the configuration file at dst with the file at src,
// under the lock every writer of dst takes. It is how a configuration made
// elsewhere, as one fetched from a peer, is installed.
func InstallFile(src, dst string) error {
	return install(src, dst, nil)
}

// InstallSyncedFile is InstallFile for a file src its writer synced to
// stable storage already, beside dst: it only renames it in place, under the
// lock. The sync, which waits on the disk, is made by the writer, out of
// the caller holding up others, as the discovery loop that starts the
// config managers of every object.
func InstallSyncedFile(src, dst string) error {
	return installSync(src, dst, nil, false)
}

// keptBase is the base of a write of a configuration loaded from its file:
// the write lands whatever the file holds now, but not once it is gone.
//
// A command loads the configuration, works, and writes the whole file. A
// delete of the object landing in between removed the file, and the write
// created it again, with the id of the object deleted: an object back on
// this node alone when the daemon was still deleting it, on every node
// otherwise.
func keptBase() *Base {
	return &Base{exists: true, kept: true}
}

// RemoveFile removes the configuration file at p, under the lock every
// writer of p takes: a write checking that the file is still there, to land
// over it, and the removal are then one after the other, never the removal
// between the check and the write. A file already gone is no error.
func RemoveFile(p string) error {
	ctx, cancel := context.WithTimeout(context.Background(), installLockTimeout)
	defer cancel()
	unlock, err := lock.Exclusive(ctx, installLockPath(p))
	if err != nil {
		return err
	}
	defer unlock()
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// InstallEdit copies the edited copy src of the configuration file dst over
// it, under the lock every writer of dst takes, and only while dst is still
// there: an edit starts from the file, so a file gone since is an object
// deleted during the edit, refused with ErrConfigDeleted.
func InstallEdit(src, dst string) error {
	ctx, cancel := context.WithTimeout(context.Background(), installLockTimeout)
	defer cancel()
	unlock, err := lock.Exclusive(ctx, installLockPath(dst))
	if err != nil {
		return err
	}
	defer unlock()
	if _, err := os.Stat(dst); errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: %s is not written", ErrConfigDeleted, dst)
	} else if err != nil {
		return err
	}
	return file.Copy(src, dst)
}
