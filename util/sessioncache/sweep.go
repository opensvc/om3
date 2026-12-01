package sessioncache

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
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

// Sweep removes what the processes of the sessions left behind, killed,
// crashed or exiting early, not purging it: the session cache directories of
// Paths.Cache, and the lock files of their cache files, "<session id>-out-
// <key>" in Paths.Lock, of the sessions no process changed for maxAge and no
// process uses. removed counts the directories and the lock files.
//
// Only the direct children of Paths.Cache named as a session cache are
// considered, a session id or a session id renamed for its purge, and the
// direct regular files of Paths.Lock named as a lock file of a session: the
// other entries, as the ageing cache, belong to someone else. Symlinks are
// left alone.
//
// The age of a session is the one of the newest of its cache directory, the
// direct entries of the directory, and its lock files: a cache file written in
// place or the users file changes their own modification time, not the one of
// the directory, and a process locking a lock file writes to it.
//
// The directory and the lock files of a session are removed under the
// exclusive lock of the users file of the session, granted when no process of
// the session holds its shared lock, which a process holds as long as it uses
// the cache, before it opens a lock file: no process waits on a lock file
// removed, nor locks the file removed while another locks a new one at its
// path. The directory is renamed away under the lock, as PurgeCache does,
// before its removal. The session of this process is left alone, as a fcntl
// lock of this same process would not protect it.
//
// The errors of a session are logged and do not stop the sweep: the error
// returned is the one of the read of Paths.Cache or Paths.Lock.
func Sweep(maxAge time.Duration, log *plog.Logger) (removed int, err error) {
	cacheRoot := filepath.Clean(rawconfig.Paths.Cache)
	sessions, purges, errCache := cacheEntries(cacheRoot, log)
	errLock := lockEntries(filepath.Clean(rawconfig.Paths.Lock), sessions, log)
	delete(sessions, xsession.SessionID().String())
	now := time.Now()
	for _, p := range purges {
		if now.Sub(p.newest) < maxAge {
			continue
		}
		done, err := sweepPurge(p.path, filepath.Base(p.path))
		if err != nil {
			log.Warnf("sweep session cache %s: %s", p.path, err)
			continue
		}
		if done {
			removed++
			log.Debugf("swept session cache %s, last changed %s", p.path, p.newest.Format(time.RFC3339))
		}
	}
	ids := make([]string, 0, len(sessions))
	for id := range sessions {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		s := sessions[id]
		if now.Sub(s.newest) < maxAge {
			continue
		}
		n, err := sweepSession(cacheRoot, id, s, log)
		removed += n
		if err != nil {
			log.Warnf("sweep session cache %s: %s", id, err)
		}
	}
	return removed, errors.Join(errCache, errLock)
}

type (
	// leftovers are the entries of a session the sweep considers.
	leftovers struct {
		// dir is the path of the cache directory, "" when there is none.
		dir string

		// locks are the paths of the lock files of the cache files.
		locks []string

		// newest is the modification time of the newest entry.
		newest time.Time
	}

	// purgeLeftover is a session cache directory renamed for its purge.
	purgeLeftover struct {
		path   string
		newest time.Time
	}
)

func (t *leftovers) seen(mtime time.Time) {
	if mtime.After(t.newest) {
		t.newest = mtime
	}
}

// cacheEntries returns the session cache directories of root, by session id,
// and the ones renamed for their purge.
func cacheEntries(root string, log *plog.Logger) (map[string]*leftovers, []purgeLeftover, error) {
	sessions := make(map[string]*leftovers)
	var purges []purgeLeftover
	entries, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return sessions, nil, nil
		}
		return sessions, nil, err
	}
	for _, e := range entries {
		name := e.Name()
		kind := sessionEntryKind(name)
		if kind == kindNone || !e.IsDir() || e.Type()&fs.ModeSymlink != 0 {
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
		switch kind {
		case kindSession:
			s := &leftovers{dir: path}
			s.seen(mtime)
			sessions[name] = s
		case kindPurge:
			purges = append(purges, purgeLeftover{path: path, newest: mtime})
		}
	}
	return sessions, purges, nil
}

// lockEntries adds the lock files of the cache files of root to the sessions,
// by session id.
func lockEntries(root string, sessions map[string]*leftovers, log *plog.Logger) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	for _, e := range entries {
		name := e.Name()
		id, ok := outLockSession(name)
		if !ok || !e.Type().IsRegular() {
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
		if !fi.Mode().IsRegular() {
			continue
		}
		s, ok := sessions[id]
		if !ok {
			s = &leftovers{}
			sessions[id] = s
		}
		s.locks = append(s.locks, path)
		s.seen(fi.ModTime())
	}
	return nil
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

// sweepSession removes the cache directory and the lock files of the session
// id, under the exclusive lock of its users file, and returns their count.
// The lock is refused while a process of the session holds its shared lock:
// nothing is removed.
//
// A session with no cache directory left, only lock files, gets one for the
// time of the removal, holding the users file locked, as a process of the
// session starting to use the cache makes it: such a process waits for the
// lock, and opens no lock file before.
func sweepSession(cacheRoot, id string, s *leftovers, log *plog.Logger) (removed int, err error) {
	dir := s.dir
	made := false
	if dir == "" {
		if dir, err = sweepPath(cacheRoot, id); err != nil {
			return 0, err
		}
		if err := os.MkdirAll(cacheRoot, 0700); err != nil {
			return 0, err
		}
		if err := os.Mkdir(dir, 0700); err == nil {
			made = true
		} else if !errors.Is(err, fs.ErrExist) {
			return 0, err
		}
	}
	usersPath := filepath.Join(dir, usersFileName)
	if fi, err := os.Lstat(usersPath); err == nil && !fi.Mode().IsRegular() {
		return 0, fmt.Errorf("unexpected users file mode %s", fi.Mode())
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return 0, err
	}
	// The users file is made by the lock when missing, as in the cache of a
	// version not locking its users.
	l, ok := fcntllock.New(usersPath).(*fcntllock.Lock)
	if !ok {
		return 0, fmt.Errorf("lock %s: not a fcntl lock", usersPath)
	}
	if err := l.TryLock(); err != nil {
		if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EACCES) || errors.Is(err, fs.ErrNotExist) {
			// In use, or purged meanwhile.
			return 0, nil
		}
		return 0, err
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
		return 0, fmt.Errorf("lock %s: not a file", usersPath)
	}
	locked, err := f.Stat()
	if err != nil {
		return 0, err
	}
	current, err := os.Lstat(usersPath)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	} else if err != nil {
		return 0, err
	}
	if !os.SameFile(locked, current) {
		return 0, nil
	}
	var errs []error
	for _, p := range s.locks {
		done, err := sweepLock(p)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if done {
			removed++
			log.Debugf("swept session cache lock %s", p)
		}
	}
	done, err := renameAndRemove(dir)
	if err != nil {
		errs = append(errs, err)
	} else if done && !made {
		removed++
		log.Debugf("swept session cache %s, last changed %s", dir, s.newest.Format(time.RFC3339))
	}
	return removed, errors.Join(errs...)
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

// removeSessionLocks removes the lock files of the cache files of the
// session id from Paths.Lock, as sweepLock does, and returns their count. The
// caller holds the exclusive lock of the users file of the session.
func removeSessionLocks(id string) (removed int, err error) {
	root := filepath.Clean(rawconfig.Paths.Lock)
	entries, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	var errs []error
	for _, e := range entries {
		name := e.Name()
		if sid, ok := outLockSession(name); !ok || sid != id || !e.Type().IsRegular() {
			continue
		}
		path := filepath.Join(root, name)
		if filepath.Dir(path) != root {
			continue
		}
		done, err := sweepLock(path)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if done {
			removed++
		}
	}
	return removed, errors.Join(errs...)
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
// it is still the file at path once locked: under the exclusive lock of the
// users of its session, no process of a version locking the users holds it,
// and one of a version not locking them is not cut off a lock it holds.
//
// The file is opened as it is, never made: a file gone meanwhile is not made
// again to be removed, nor left behind, a removal failing, with a new
// modification time.
func sweepLock(path string) (bool, error) {
	f, err := os.OpenFile(path, os.O_RDWR|syscall.O_NOFOLLOW, 0)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ELOOP) {
			return false, nil
		}
		return false, err
	}
	// Closing the file releases the lock.
	defer func() { _ = f.Close() }()
	ft := &syscall.Flock_t{Type: syscall.F_WRLCK, Whence: io.SeekStart}
	if err := syscall.FcntlFlock(f.Fd(), syscall.F_SETLK, ft); err != nil {
		if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EACCES) {
			// In use.
			return false, nil
		}
		return false, err
	}
	locked, err := f.Stat()
	if err != nil {
		return false, err
	}
	if !locked.Mode().IsRegular() {
		return false, nil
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
