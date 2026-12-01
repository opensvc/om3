// Package sessioncache provide session cache for functions
//
// The processes of a session share its cache: the commands an action runs,
// and the actions a multi-object command runs on a node, read the outputs the
// others cached. A process using the cache holds a shared fcntl lock on the
// session's users file while it runs, and the cache is purged by the last one
// exiting only: one exiting first does not remove the cache under the others.
package sessioncache

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/opensvc/fcache"
	"github.com/opensvc/fcntllock"
	"github.com/opensvc/flock"

	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/util/xsession"
)

var (
	maxLockDuration = 30 * time.Second

	// users is the lock of the users file of the session cache this
	// process holds a shared lock on, nil when it does not use the cache.
	users   *fcntllock.Lock
	usersMu sync.Mutex

	// inUse says the process holds the shared lock of the users file, read
	// with the key mutex held, without usersMu, which a purge holds while it
	// waits for the key mutexes: a goroutine past use when a purge begins
	// finds it unset once its key mutex taken, and leaves the cache files
	// and their lock files alone, the purge removing them.
	inUse atomic.Bool

	// keyMu holds a mutex per signature: the lock of a cache file is a
	// fcntl one, held by the process, which does not exclude the
	// goroutines of this process from each other, and the one unlocking
	// first would release the lock of the others.
	keyMu   sync.Mutex
	keyMuOf = make(map[string]*sync.Mutex)
)

const (
	// useAttempts is the number of attempts of use to lock the users file
	// of a cache purged meanwhile.
	useAttempts = 5

	// useRetryDelay is the delay between the attempts of use.
	useRetryDelay = 10 * time.Millisecond
)

// usersFileName is the file of the session cache directory the processes
// using it hold a shared lock on.
const usersFileName = ".users"

// Output manage output session function cache
//
// A cache file removed while it is read or written, as by a process of the
// session purging it, is a cache miss: the output is the one of the command,
// run once. A command run already, its output not cached, is not run again:
// its output, or its error, is the answer.
func Output(o fcache.Outputter, sig string) (out []byte, err error) {
	if err := use(); err != nil {
		return o.Output()
	}
	mu := lockKey(sig)
	defer mu.Unlock()
	if !inUse.Load() {
		// Purged meanwhile, by this process exiting.
		return o.Output()
	}
	r := &onceOutputter{Outputter: o}
	out, err = fcache.Output(r, sig, cacheDir(), maxLockDuration, outputLockP)
	if errors.Is(err, fs.ErrNotExist) {
		if r.ran {
			return r.out, r.err
		}
		return o.Output()
	}
	return out, err
}

// onceOutputter is an Outputter keeping the output and the error of its run,
// telling whether it ran.
type onceOutputter struct {
	fcache.Outputter
	ran bool
	out []byte
	err error
}

func (t *onceOutputter) Output() ([]byte, error) {
	t.ran = true
	t.out, t.err = t.Outputter.Output()
	return t.out, t.err
}

// Clear removes the current cached output
//
// The process uses the cache to clear it, as to read it: it holds the shared
// lock of the users file before it opens the lock file of the cache file, so
// a purge or a sweep does not remove the lock file under it. A use failing,
// the output is cleared still, for the other processes of the session not to
// read it.
func Clear(sig string) error {
	usable := use() == nil
	mu := lockKey(sig)
	defer mu.Unlock()
	if usable && !inUse.Load() {
		// Purged meanwhile, by this process exiting: nothing left to
		// clear.
		return nil
	}
	return fcache.Clear(sig, cacheDir(), maxLockDuration, outputLockP)
}

// lockKey locks the mutex of the signature sig, and returns it, to unlock.
// The goroutines of the process use a cache file one at a time, the
// processes of the session excluded by its fcntl lock.
func lockKey(sig string) *sync.Mutex {
	keyMu.Lock()
	mu, ok := keyMuOf[sig]
	if !ok {
		mu = &sync.Mutex{}
		keyMuOf[sig] = mu
	}
	keyMu.Unlock()
	mu.Lock()
	return mu
}

// use takes a shared lock on the users file of the session cache, once per
// process until it purges, so the cache is not purged by another process of
// the session while this one uses it.
//
// The lock is a fcntl one, held by the process: the users file is opened
// once, by this lock, and is not to be opened elsewhere in the process, where
// closing it would release the lock.
func use() error {
	usersMu.Lock()
	defer usersMu.Unlock()
	if users != nil {
		return nil
	}
	dir := cacheDir()
	path := filepath.Join(dir, usersFileName)
	for i := 0; i < useAttempts; i++ {
		if i > 0 {
			// A purge renaming the cache away between the open and the
			// check: the next attempt after it is done.
			time.Sleep(useRetryDelay)
		}
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		l, ok := fcntllock.New(path).(*fcntllock.Lock)
		if !ok {
			return fmt.Errorf("lock the users of the session cache %s: not a fcntl lock", dir)
		}
		ctx, cancel := context.WithTimeout(context.Background(), maxLockDuration)
		err := l.RLockContext(ctx, 10*time.Millisecond)
		cancel()
		if errors.Is(err, fs.ErrNotExist) {
			// The directory purged meanwhile.
			closeLock(l)
			continue
		} else if err != nil {
			closeLock(l)
			return err
		}
		// The file locked is the one of the path still: a process
		// purging the cache between the open and the lock removed it,
		// and a lock on a file removed would not hold the next purge.
		if f, ok := l.ReadWriteSeekCloser.(*os.File); ok {
			fi, err1 := f.Stat()
			pi, err2 := os.Stat(path)
			if err1 == nil && err2 == nil && os.SameFile(fi, pi) {
				users = l
				inUse.Store(true)
				return nil
			}
		}
		closeLock(l)
	}
	return fmt.Errorf("lock the users of the session cache %s: the cache is purged repeatedly", dir)
}

// PurgeCache purges the session cache when no other process of the session
// uses it, and releases the use of this process. The last process using it
// purges it: the cache directory, and the lock files of its cache files,
// which a lock released keeps.
func PurgeCache() error {
	usersMu.Lock()
	defer usersMu.Unlock()
	if users == nil {
		return nil
	}
	l := users
	users = nil
	inUse.Store(false)
	defer closeLock(l)
	cacheDir := cacheDir()
	if !strings.Contains(cacheDir, "/cache/") {
		return fmt.Errorf("unexpected cachedir %s", cacheDir)
	}
	// The shared lock converted to an exclusive one: refused while another
	// process of the session holds a shared lock, which purges the cache,
	// the last one exiting.
	if err := l.TryLock(); err != nil {
		if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EACCES) {
			return nil
		}
		return err
	}
	// The lock files of the cache files go under the exclusive lock of the
	// users, which a process of the session holds shared before it opens
	// one: none waits on a lock file removed. The goroutines of this
	// process done with them first, as closing a lock file releases the
	// lock of the process on it.
	unlockKeys := lockAllKeys()
	_, errLocks := removeSessionLocks(xsession.SessionID().String())
	unlockKeys()
	// The directory is renamed first, under the lock: a process starting
	// to use the cache meanwhile makes a new one, rather than one being
	// removed, and one waiting on the users file of this one finds it no
	// longer at its path, and makes a new one too.
	purged := cacheDir + purgeInfix + strconv.Itoa(os.Getpid())
	if err := os.Rename(cacheDir, purged); errors.Is(err, fs.ErrNotExist) {
		return errLocks
	} else if err != nil {
		return errors.Join(errLocks, err)
	}
	return errors.Join(errLocks, fcache.Purge(purged))
}

// lockAllKeys locks the mutexes of all the signatures, waiting for the
// goroutines using a cache file, and returns the function unlocking them.
// keyMu is held until then: a goroutine asking a key meanwhile, its mutex new,
// waits too, and finds inUse unset once it gets it.
func lockAllKeys() func() {
	keyMu.Lock()
	l := make([]*sync.Mutex, 0, len(keyMuOf))
	for _, mu := range keyMuOf {
		mu.Lock()
		l = append(l, mu)
	}
	return func() {
		for _, mu := range l {
			mu.Unlock()
		}
		keyMu.Unlock()
	}
}

// closeLock closes the file of the lock l, if it has one open: a lock failing
// closes the file it opened itself.
func closeLock(l *fcntllock.Lock) {
	if l.ReadWriteSeekCloser != nil {
		_ = l.Close()
	}
}

func outputLockP(name string) fcache.Locker {
	sessionID := xsession.SessionID().String()
	path := filepath.Join(rawconfig.Paths.Lock, sessionID+"-out-"+name)
	return flock.New(path, sessionID, fcntllock.New)
}

func cacheDir() string {
	sessionID := xsession.SessionID().String()
	return filepath.Join(rawconfig.Paths.Cache, sessionID)
}
