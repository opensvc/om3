package sessioncache

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/opensvc/fcntllock"
	"github.com/opensvc/testhelper"
	"github.com/stretchr/testify/assert"

	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/util/xsession"
)

func TestOutput(t *testing.T) {
	td := t.TempDir()
	tf, cleanup := testhelper.TempFile(t, td)
	defer cleanup()
	rawconfig.Load(map[string]string{"OSVC_ROOT_PATH": td})
	defer rawconfig.Load(map[string]string{})
	defer func() { _ = PurgeCache() }()

	getRealCommandOutput := func() ([]byte, error) {
		value := []byte(time.Now().Format("15:04:05.000000000"))
		return value, os.WriteFile(tf, value, 0644)
	}

	t.Run("return value from command output", func(t *testing.T) {
		for _, sig := range []string{"a", "b", "c"} {
			expectedOutput, err := getRealCommandOutput()
			assert.Nil(t, err)
			out, err := Output(exec.Command("cat", tf), sig)
			assert.Nil(t, err)
			assert.Equalf(t, expectedOutput, out, "%q vs %q\n", expectedOutput, out)
		}
	})

	t.Run("return value from cache", func(t *testing.T) {
		expectedOutput, err := getRealCommandOutput()
		assert.Nil(t, err)

		// feed cache
		_, err = Output(exec.Command("cat", tf), "cat-on-tf")
		assert.Nil(t, err)

		// reset real command output
		_, err = getRealCommandOutput()
		assert.Nil(t, err)

		for range []int{1, 2, 3} {
			out, err := Output(exec.Command("cat", tf), "cat-on-tf")
			assert.Nil(t, err)
			assert.Equalf(t, expectedOutput, out, "%q vs %q\n", expectedOutput, out)
		}
	})

	t.Run("ensure Clear() cleanup cache", func(t *testing.T) {
		for range []int{1, 2, 3} {
			expected, err := getRealCommandOutput()
			assert.Nil(t, PurgeCache())
			out, err := Output(exec.Command("cat", tf), "cat-on-tf")
			assert.Nil(t, err)
			assert.Equalf(t, expected, out, "%q vs %q\n", expected, out)
		}
	})
}

// outputterFunc is an Outputter of a function.
type outputterFunc func() ([]byte, error)

func (f outputterFunc) Output() ([]byte, error) { return f() }

// The last process of the session using its cache purges it: one exiting
// first, as an instance action of a multi-object command, leaves it to the
// others.
func TestPurgeLeavesTheCacheToAnotherUser(t *testing.T) {
	assert.Nil(t, PurgeCache())
	rawconfig.Load(map[string]string{"OSVC_ROOT_PATH": t.TempDir()})
	defer rawconfig.Load(map[string]string{})

	_, err := Output(outputterFunc(func() ([]byte, error) { return []byte("a"), nil }), "sig")
	assert.Nil(t, err)
	dir := cacheDir()

	// Another process of the session using the cache, as its shared
	// lock on the users file tells: a fcntl lock is the process's, so it
	// takes another process.
	other := exec.Command(os.Args[0], "-test.run=TestHelperUser", "--", filepath.Join(dir, usersFileName))
	other.Env = append(os.Environ(), "SESSIONCACHE_HELPER=1")
	stdout, err := other.StdoutPipe()
	assert.Nil(t, err)
	assert.Nil(t, other.Start())
	buf := make([]byte, 6)
	_, err = io.ReadFull(stdout, buf)
	assert.Nil(t, err)
	assert.Equal(t, "locked", string(buf), "the other process holds its lock")

	assert.Nil(t, PurgeCache())
	_, err = os.Stat(filepath.Join(dir, "sig.out"))
	assert.Nil(t, err, "the cache another process uses is kept")

	// The other process ended, the last one purges.
	assert.Nil(t, other.Wait())
	_, err = Output(outputterFunc(func() ([]byte, error) { return []byte("a"), nil }), "sig")
	assert.Nil(t, err)
	assert.Nil(t, PurgeCache())
	_, err = os.Stat(dir)
	assert.True(t, os.IsNotExist(err), "the last user purges the cache")
}

// TestHelperUser is the other process of TestPurgeLeavesTheCacheToAnotherUser:
// it holds a shared lock on the users file named after --, says so, and holds
// it 500ms.
func TestHelperUser(t *testing.T) {
	if os.Getenv("SESSIONCACHE_HELPER") != "1" {
		return
	}
	path := os.Args[len(os.Args)-1]
	l := fcntllock.New(path).(*fcntllock.Lock)
	if err := l.TryRLock(); err != nil {
		os.Exit(1)
	}
	_, _ = os.Stdout.WriteString("locked")
	time.Sleep(500 * time.Millisecond)
	os.Exit(0)
}

// A cache removed while its output is written, as by a process of the session
// purging it, is a cache miss, not an error.
func TestOutputOfACacheRemovedMeanwhile(t *testing.T) {
	assert.Nil(t, PurgeCache())
	rawconfig.Load(map[string]string{"OSVC_ROOT_PATH": t.TempDir()})
	defer rawconfig.Load(map[string]string{})
	defer func() { _ = PurgeCache() }()

	calls := 0
	o := outputterFunc(func() ([]byte, error) {
		calls++
		if calls == 1 {
			// Purged by another process before the output is
			// written to the cache.
			if err := os.RemoveAll(cacheDir()); err != nil {
				return nil, err
			}
		}
		return []byte("out"), nil
	})
	out, err := Output(o, "vgs")
	assert.Nil(t, err)
	assert.Equal(t, []byte("out"), out)
}

// The purge renames the cache before removing it, and leaves nothing behind.
func TestPurgeLeavesNothing(t *testing.T) {
	assert.Nil(t, PurgeCache())
	rawconfig.Load(map[string]string{"OSVC_ROOT_PATH": t.TempDir()})
	defer rawconfig.Load(map[string]string{})
	_, err := Output(outputterFunc(func() ([]byte, error) { return []byte("a"), nil }), "sig")
	assert.Nil(t, err)
	assert.Nil(t, PurgeCache())
	l, err := filepath.Glob(cacheDir() + "*")
	assert.Nil(t, err)
	assert.Empty(t, l)
}

// A users file that can not be locked is a cache not used, with no file left
// open by the attempts: the outputs are the commands'.
func TestUseFailingLeaksNoFile(t *testing.T) {
	if _, err := os.Stat("/proc/self/fd"); err != nil {
		t.Skip("no /proc/self/fd")
	}
	assert.Nil(t, PurgeCache())
	rawconfig.Load(map[string]string{"OSVC_ROOT_PATH": t.TempDir()})
	defer rawconfig.Load(map[string]string{})
	defer func() { _ = PurgeCache() }()
	// A directory in place of the users file: opening it to lock fails.
	assert.Nil(t, os.MkdirAll(filepath.Join(cacheDir(), usersFileName), 0700))

	countFDs := func() int {
		l, err := os.ReadDir("/proc/self/fd")
		assert.Nil(t, err)
		return len(l)
	}
	before := countFDs()
	for range 50 {
		out, err := Output(outputterFunc(func() ([]byte, error) { return []byte("out"), nil }), "sig")
		assert.Nil(t, err)
		assert.Equal(t, []byte("out"), out)
	}
	assert.LessOrEqual(t, countFDs(), before+2, "no file left open by the failed locks")
}

// The goroutines of a process asking a same output run the command once, and
// all read it whole, cleared meanwhile or not: a fcntl lock alone does not
// exclude them from each other.
func TestOutputConcurrentGoroutines(t *testing.T) {
	assert.Nil(t, PurgeCache())
	rawconfig.Load(map[string]string{"OSVC_ROOT_PATH": t.TempDir()})
	defer rawconfig.Load(map[string]string{})
	defer func() { _ = PurgeCache() }()

	want := bytes.Repeat([]byte("vg0 1 2 0 wz--n- 10g 5g\n"), 4096)
	var calls atomic.Int32
	o := outputterFunc(func() ([]byte, error) {
		calls.Add(1)
		time.Sleep(20 * time.Millisecond)
		return want, nil
	})

	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			out, err := Output(o, "vgs")
			assert.Nil(t, err)
			assert.True(t, bytes.Equal(want, out), "an output read whole, got %d bytes", len(out))
		})
	}
	wg.Wait()
	assert.Equal(t, int32(1), calls.Load(), "the command run once")

	for i := range 40 {
		wg.Go(func() {
			if i%4 == 0 {
				assert.Nil(t, Clear("vgs"))
				return
			}
			out, err := Output(o, "vgs")
			assert.Nil(t, err)
			assert.True(t, bytes.Equal(want, out), "an output read whole, got %d bytes", len(out))
		})
	}
	wg.Wait()
}

// A command run, its cache directory removed before its output is written, is
// not run again: its output is the answer. A command failing with a file not
// found is not run again either: its error is the answer.
func TestOutputRunsTheCommandOnce(t *testing.T) {
	assert.Nil(t, PurgeCache())
	rawconfig.Load(map[string]string{"OSVC_ROOT_PATH": t.TempDir()})
	defer rawconfig.Load(map[string]string{})
	defer func() { _ = PurgeCache() }()

	var calls int
	purging := outputterFunc(func() ([]byte, error) {
		calls++
		// The session purged meanwhile, by another process.
		assert.Nil(t, os.RemoveAll(cacheDir()))
		return []byte("out"), nil
	})
	out, err := Output(purging, "sig1")
	assert.Nil(t, err)
	assert.Equal(t, []byte("out"), out)
	assert.Equal(t, 1, calls, "the command run once, its output not cached")

	calls = 0
	failing := outputterFunc(func() ([]byte, error) {
		calls++
		return nil, os.ErrNotExist
	})
	_, err = Output(failing, "sig2")
	assert.ErrorIs(t, err, os.ErrNotExist)
	assert.Equal(t, 1, calls, "a command failing is not run again")
}

// ownLockFiles returns the lock files of the cache files of the session of
// this process.
func ownLockFiles(t *testing.T) []string {
	t.Helper()
	l, err := filepath.Glob(filepath.Join(rawconfig.Paths.Lock, xsession.SessionID().String()+"-out-*"))
	assert.Nil(t, err)
	return l
}

// The last process of a session purges the lock files of its cache files,
// which a lock released keeps, with its cache directory: a session ending
// leaves nothing behind. The lock files of another session are left alone.
func TestPurgeRemovesTheLockFiles(t *testing.T) {
	assert.Nil(t, PurgeCache())
	rawconfig.Load(map[string]string{"OSVC_ROOT_PATH": t.TempDir()})
	defer rawconfig.Load(map[string]string{})
	defer func() { _ = PurgeCache() }()

	for _, sig := range []string{"vgs", "a/b"} {
		_, err := Output(outputterFunc(func() ([]byte, error) { return []byte("out"), nil }), sig)
		assert.Nil(t, err)
	}
	assert.Len(t, ownLockFiles(t), 2, "the lock files kept once released")
	other := filepath.Join(rawconfig.Paths.Lock, uuid.New().String()+"-out-vgs")
	assert.Nil(t, os.WriteFile(other, nil, 0600))

	assert.Nil(t, PurgeCache())
	assert.Empty(t, ownLockFiles(t), "the lock files of the session purged")
	assert.NoDirExists(t, cacheDir())
	assert.FileExists(t, other, "the lock files of another session kept")
}

// A process exiting while another process of the session uses the cache
// leaves the lock files of its cache files: the other may be waiting on one.
func TestPurgeLeavesTheLockFilesToAnotherUser(t *testing.T) {
	assert.Nil(t, PurgeCache())
	rawconfig.Load(map[string]string{"OSVC_ROOT_PATH": t.TempDir()})
	defer rawconfig.Load(map[string]string{})
	defer func() { _ = PurgeCache() }()

	_, err := Output(outputterFunc(func() ([]byte, error) { return []byte("out"), nil }), "vgs")
	assert.Nil(t, err)
	stopUser := startUser(t, filepath.Join(cacheDir(), usersFileName))
	defer stopUser()

	assert.Nil(t, PurgeCache())
	assert.Len(t, ownLockFiles(t), 1, "the lock file of a session in use kept")
	assert.DirExists(t, cacheDir())
}

// A process clearing an output uses the cache, as one reading it: it holds the
// shared lock of the users file before it opens the lock file of the cache
// file, which a purge or a sweep does not remove under it then.
func TestClearUsesTheCache(t *testing.T) {
	assert.Nil(t, PurgeCache())
	rawconfig.Load(map[string]string{"OSVC_ROOT_PATH": t.TempDir()})
	defer rawconfig.Load(map[string]string{})
	defer func() { _ = PurgeCache() }()

	assert.Nil(t, Clear("vgs"))
	assert.True(t, inUse.Load(), "the clearing process uses the cache")
	assert.FileExists(t, filepath.Join(cacheDir(), usersFileName))
}

// A purge holds the mutexes of the keys, and the one of a key asked
// meanwhile, until it is done with the lock files.
func TestPurgeHoldsTheKeysAskedMeanwhile(t *testing.T) {
	assert.Nil(t, PurgeCache())
	rawconfig.Load(map[string]string{"OSVC_ROOT_PATH": t.TempDir()})
	defer rawconfig.Load(map[string]string{})
	defer func() { _ = PurgeCache() }()

	unlock := lockAllKeys()
	got := make(chan struct{})
	go func() {
		mu := lockKey("a-key-new-during-the-purge")
		mu.Unlock()
		close(got)
	}()
	select {
	case <-got:
		t.Fatal("a key asked during the purge was granted")
	case <-time.After(50 * time.Millisecond):
	}
	unlock()
	select {
	case <-got:
	case <-time.After(time.Second):
		t.Fatal("the key was not granted after the purge")
	}
}

// A goroutine past use when the purge of its process begins runs its command
// without the cache once its key granted: it opens no lock file the purge
// removes, nor makes a cache file of a cache purged.
func TestOutputDuringAPurgeLeavesTheCache(t *testing.T) {
	assert.Nil(t, PurgeCache())
	rawconfig.Load(map[string]string{"OSVC_ROOT_PATH": t.TempDir()})
	defer rawconfig.Load(map[string]string{})
	defer func() { _ = PurgeCache() }()

	assert.Nil(t, use())
	// The purge begun, as PurgeCache does before it waits for the keys.
	inUse.Store(false)
	defer inUse.Store(true)

	var calls int
	out, err := Output(outputterFunc(func() ([]byte, error) {
		calls++
		return []byte("out"), nil
	}), "vgs")
	assert.Nil(t, err)
	assert.Equal(t, []byte("out"), out)
	assert.Equal(t, 1, calls)
	assert.Empty(t, ownLockFiles(t), "no lock file opened")
	assert.NoFileExists(t, filepath.Join(cacheDir(), "vgs.out"), "no cache file made")
}
