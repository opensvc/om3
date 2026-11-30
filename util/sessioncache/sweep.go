package sessioncache

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/opensvc/fcntllock"

	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/xsession"
)

const (
	// purgeInfix separates the session id from the pid of the process
	// purging it in the name of a session cache directory renamed away
	// before its removal.
	purgeInfix = ".purge."

	// outLockInfix separates the session id from the cache key in the name
	// of the lock file of a cache file of the session, in Paths.Lock.
	outLockInfix = "-out-"
)

// Sweep removes the session cache directories of Paths.Cache left behind by
// processes that did not purge them, killed, crashed or exiting early: the
// ones no process changed for maxAge, and no process uses.
//
// Only the direct children of Paths.Cache named as a session cache are
// considered, a session id or a session id renamed for its purge: the other
// entries, as the ageing cache, belong to someone else. Symlinks and files
// are left alone.
//
// The age of a session cache directory is the one of the newest of the
// directory and its direct entries: a cache file written in place or the
// users file changes their own modification time, not the one of the
// directory.
//
// A directory with a users file is removed only when its exclusive lock is
// granted, no process of the session holding its shared lock, and is renamed
// away under the lock, as PurgeCache does, before its removal.
//
// The lock files of the cache files of the sessions, in Paths.Lock, are swept
// too, by sweepLocks: removed counts both.
//
// The errors of an entry are logged and do not stop the sweep: the error
// returned is the one of the read of Paths.Cache or Paths.Lock.
func Sweep(maxAge time.Duration, log *plog.Logger) (removed int, err error) {
	dirs, errDirs := sweepDirs(maxAge, log)
	locks, errLocks := sweepLocks(maxAge, log)
	return dirs + locks, errors.Join(errDirs, errLocks)
}

// sweepDirs removes the session cache directories of Paths.Cache, as Sweep
// says, and returns their count.
func sweepDirs(maxAge time.Duration, log *plog.Logger) (removed int, err error) {
	root := filepath.Clean(rawconfig.Paths.Cache)
	entries, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	own := xsession.SessionID().String()
	now := time.Now()
	for _, e := range entries {
		name := e.Name()
		kind := sessionEntryKind(name)
		if kind == kindNone || !e.IsDir() || e.Type()&fs.ModeSymlink != 0 {
			continue
		}
		if kind == kindSession && name == own {
			// The cache of the session of this process, which a
			// fcntl lock of this same process would not protect.
			continue
		}
		path, err := sweepPath(root, name)
		if err != nil {
			log.Warnf("sweep session cache %s: %s", name, err)
			continue
		}
		mtime, err := newestModTime(path)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				log.Warnf("sweep session cache %s: %s", path, err)
			}
			continue
		}
		if now.Sub(mtime) < maxAge {
			continue
		}
		var done bool
		switch kind {
		case kindSession:
			done, err = sweepSession(path)
		case kindPurge:
			done, err = sweepPurge(path, name)
		}
		if err != nil {
			log.Warnf("sweep session cache %s: %s", path, err)
			continue
		}
		if done {
			removed++
			log.Debugf("swept session cache %s, last changed %s", path, mtime.Format(time.RFC3339))
		}
	}
	return removed, nil
}

type entryKind int

const (
	kindNone entryKind = iota
	kindSession
	kindPurge
)

// sessionEntryKind says whether name is the one of a session cache, a session
// id in its canonical form, or of a session cache renamed for its purge, a
// session id followed by ".purge." and a pid.
func sessionEntryKind(name string) entryKind {
	if isSessionID(name) {
		return kindSession
	}
	id, pid, ok := strings.Cut(name, purgeInfix)
	if !ok || !isSessionID(id) || !isDigits(pid) {
		return kindNone
	}
	return kindPurge
}

func isSessionID(s string) bool {
	u, err := uuid.Parse(s)
	return err == nil && u.String() == s
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// sweepPath returns the path of the entry name of root, after checking it is
// a direct child of root named as a session cache.
func sweepPath(root, name string) (string, error) {
	if sessionEntryKind(name) == kindNone || filepath.Base(name) != name {
		return "", fmt.Errorf("not a session cache name")
	}
	path := filepath.Join(root, name)
	if filepath.Dir(path) != root || !strings.Contains(path, "/cache/") {
		return "", fmt.Errorf("unexpected session cache path %s", path)
	}
	return path, nil
}

// newestModTime returns the modification time of the newest of the directory
// path and its direct entries, symlinks not followed.
func newestModTime(path string) (time.Time, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return time.Time{}, err
	}
	if !fi.IsDir() {
		return time.Time{}, fmt.Errorf("not a directory")
	}
	newest := fi.ModTime()
	entries, err := os.ReadDir(path)
	if err != nil {
		return time.Time{}, err
	}
	for _, e := range entries {
		info, err := e.Info()
		if errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return time.Time{}, err
		}
		if t := info.ModTime(); t.After(newest) {
			newest = t
		}
	}
	return newest, nil
}

// sweepSession removes the session cache directory path when no process
// uses it: one with a users file needs its exclusive lock, refused while a
// process of the session holds its shared lock.
func sweepSession(path string) (bool, error) {
	usersPath := filepath.Join(path, usersFileName)
	fi, err := os.Lstat(usersPath)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		// A cache of a version not locking its users.
		return renameAndRemove(path)
	case err != nil:
		return false, err
	case !fi.Mode().IsRegular():
		return false, fmt.Errorf("unexpected users file mode %s", fi.Mode())
	}
	l, ok := fcntllock.New(usersPath).(*fcntllock.Lock)
	if !ok {
		return false, fmt.Errorf("lock %s: not a fcntl lock", usersPath)
	}
	if err := l.TryLock(); err != nil {
		if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EACCES) {
			// In use.
			return false, nil
		}
		return false, err
	}
	defer func() {
		_ = l.UnLock()
		_ = l.Close()
	}()
	// The file locked is the one of the path still: a process of the
	// session purging the cache between the open and the lock would have
	// removed it, and a new one may be using a new cache at the path.
	f, ok := l.ReadWriteSeekCloser.(*os.File)
	if !ok {
		return false, fmt.Errorf("lock %s: not a file", usersPath)
	}
	locked, err := f.Stat()
	if err != nil {
		return false, err
	}
	current, err := os.Lstat(usersPath)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	if !os.SameFile(locked, current) {
		return false, nil
	}
	return renameAndRemove(path)
}

// renameAndRemove renames the session cache directory path away, as
// PurgeCache does, so a process starting to use the cache meanwhile makes a
// new one, then removes it.
func renameAndRemove(path string) (bool, error) {
	purged := path + purgeInfix + strconv.Itoa(os.Getpid())
	if err := os.Rename(path, purged); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	if err := os.RemoveAll(purged); err != nil {
		return false, err
	}
	return true, nil
}

// sweepPurge removes the session cache directory path renamed for its purge
// and left behind by the process named in its name, unless that process is
// still running, as removing it now.
func sweepPurge(path, name string) (bool, error) {
	_, s, _ := strings.Cut(name, purgeInfix)
	if pid, err := strconv.Atoi(s); err == nil && pid != os.Getpid() && processExists(pid) {
		return false, nil
	}
	if err := os.RemoveAll(path); err != nil {
		return false, err
	}
	return true, nil
}

// processExists says whether a process of pid exists. A pid reused by
// another process only delays the removal.
func processExists(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// sweepLocks removes the lock files of the cache files of the sessions,
// "<session id>-out-<key>" in Paths.Lock, left behind by processes killed or
// crashed while holding them: a lock released removes its file. It returns
// their count.
//
// A lock file is removed when no process changed it for maxAge, and its
// exclusive lock is granted, no process holding it: a process locking it
// writes to it, which changes its modification time. The lock file of the
// session of this process is left alone, as a fcntl lock of this same
// process would not protect it. Only the direct regular files of Paths.Lock
// named as a lock file of a session are considered.
//
// The file is removed under its lock, as releasing a lock does.
func sweepLocks(maxAge time.Duration, log *plog.Logger) (removed int, err error) {
	root := filepath.Clean(rawconfig.Paths.Lock)
	entries, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	own := xsession.SessionID().String()
	now := time.Now()
	for _, e := range entries {
		name := e.Name()
		id, ok := outLockSession(name)
		if !ok || id == own || !e.Type().IsRegular() {
			continue
		}
		path := filepath.Join(root, name)
		if filepath.Dir(path) != root {
			continue
		}
		fi, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			log.Warnf("sweep session cache lock %s: %s", path, err)
			continue
		}
		if !fi.Mode().IsRegular() || now.Sub(fi.ModTime()) < maxAge {
			continue
		}
		done, err := sweepLock(path)
		if err != nil {
			log.Warnf("sweep session cache lock %s: %s", path, err)
			continue
		}
		if done {
			removed++
			log.Debugf("swept session cache lock %s, last changed %s", path, fi.ModTime().Format(time.RFC3339))
		}
	}
	return removed, nil
}

// outLockSession returns the session id of the lock file name of a cache
// file of a session, "<session id>-out-<key>", and false for another name.
func outLockSession(name string) (string, bool) {
	if len(name) <= 36+len(outLockInfix) || name[36:36+len(outLockInfix)] != outLockInfix {
		return "", false
	}
	id := name[:36]
	if !isSessionID(id) || filepath.Base(name) != name {
		return "", false
	}
	return id, true
}

// sweepLock removes the lock file path when its exclusive lock is granted, and
// it is still the file at path once locked.
func sweepLock(path string) (bool, error) {
	l, ok := fcntllock.New(path).(*fcntllock.Lock)
	if !ok {
		return false, fmt.Errorf("lock %s: not a fcntl lock", path)
	}
	if err := l.TryLock(); err != nil {
		if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EACCES) {
			// In use.
			return false, nil
		}
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	defer func() {
		_ = l.UnLock()
		_ = l.Close()
	}()
	f, ok := l.ReadWriteSeekCloser.(*os.File)
	if !ok {
		return false, fmt.Errorf("lock %s: not a file", path)
	}
	locked, err := f.Stat()
	if err != nil {
		return false, err
	}
	current, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	if !os.SameFile(locked, current) {
		return false, nil
	}
	if err := os.Remove(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}
