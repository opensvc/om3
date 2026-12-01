package sessioncache

import (
	"bufio"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/xsession"
)

// TestHelperSweepUser is not a test: run by TestSweep as another process, it
// holds a shared fcntl lock on the file SESSIONCACHE_HELPER_USERS, as a
// process using a session cache does, until its stdin closes.
func TestHelperSweepUser(t *testing.T) {
	if os.Getenv("SESSIONCACHE_SWEEP_HELPER") != "1" {
		t.Skip("helper process")
	}
	f, err := os.OpenFile(os.Getenv("SESSIONCACHE_HELPER_USERS"), os.O_RDWR, 0)
	if err != nil {
		os.Exit(2)
	}
	ft := &syscall.Flock_t{Type: syscall.F_RDLCK, Whence: io.SeekStart}
	if err := syscall.FcntlFlock(f.Fd(), syscall.F_SETLK, ft); err != nil {
		os.Exit(3)
	}
	os.Stdout.WriteString("locked\n")
	_, _ = io.Copy(io.Discard, os.Stdin)
	os.Exit(0)
}

// startUser starts a helper process holding a shared lock on usersPath, and
// returns the function ending it.
func startUser(t *testing.T, usersPath string) func() {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperSweepUser$")
	cmd.Env = append(os.Environ(), "SESSIONCACHE_SWEEP_HELPER=1", "SESSIONCACHE_HELPER_USERS="+usersPath)
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	line, err := bufio.NewReader(stdout).ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "locked\n", line)
	return func() {
		_ = stdin.Close()
		_ = cmd.Wait()
	}
}

func TestSweep(t *testing.T) {
	rawconfig.Load(map[string]string{"OSVC_ROOT_PATH": t.TempDir()})
	defer rawconfig.Load(map[string]string{})
	require.NoError(t, PurgeCache())
	defer func() { _ = PurgeCache() }()

	root := rawconfig.Paths.Cache
	require.NoError(t, os.MkdirAll(root, 0700))
	old := time.Now().Add(-72 * time.Hour)
	maxAge := 48 * time.Hour
	log := plog.NewDefaultLogger()

	// mkdir makes the directory name of the cache, with the files given,
	// all aged to mtime.
	mkdir := func(name string, mtime time.Time, files ...string) string {
		t.Helper()
		dir := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(dir, 0700))
		for _, f := range files {
			p := filepath.Join(dir, f)
			require.NoError(t, os.WriteFile(p, []byte("x"), 0600))
			require.NoError(t, os.Chtimes(p, mtime, mtime))
		}
		require.NoError(t, os.Chtimes(dir, mtime, mtime))
		return dir
	}
	newID := func() string { return uuid.New().String() }

	oldUnused := mkdir(newID(), old, "out-a")
	oldUnlocked := mkdir(newID(), old, usersFileName, "out-a")
	recent := mkdir(newID(), time.Now(), "out-a")
	recentFile := mkdir(newID(), old, "out-a")
	require.NoError(t, os.WriteFile(filepath.Join(recentFile, "out-b"), []byte("x"), 0600))
	require.NoError(t, os.Chtimes(recentFile, old, old))
	inUse := mkdir(newID(), old, usersFileName, "out-a")
	oldPurge := mkdir(newID()+".purge.2147483646", old, "out-a")
	recentPurge := mkdir(newID()+".purge.2147483646", time.Now(), "out-a")
	livePurge := mkdir(newID()+".purge.1", old, "out-a")
	ageing := mkdir("ageing", old, "x")
	other := mkdir("foo", old, "x")
	notCanonical := mkdir("{"+newID()+"}", old, "x")
	badPurge := mkdir(newID()+".purge.12x", old, "x")
	fileEntry := filepath.Join(root, newID())
	require.NoError(t, os.WriteFile(fileEntry, []byte("x"), 0600))
	require.NoError(t, os.Chtimes(fileEntry, old, old))
	target := mkdir("target", old, "x")
	link := filepath.Join(root, newID())
	require.NoError(t, os.Symlink(target, link))

	stopUser := startUser(t, filepath.Join(inUse, usersFileName))
	// Chtimes again: the helper opening the users file does not change
	// it, but be sure the directory is old.
	require.NoError(t, os.Chtimes(inUse, old, old))

	removed, err := Sweep(maxAge, log)
	require.NoError(t, err)
	require.Equal(t, 3, removed, "old unused, old unlocked, old purge")

	for _, p := range []string{oldUnused, oldUnlocked, oldPurge} {
		require.NoDirExists(t, p, "removed")
	}
	for _, p := range []string{recent, recentFile, inUse, recentPurge, livePurge, ageing, other, notCanonical, badPurge, target} {
		require.DirExists(t, p, "kept")
	}
	require.FileExists(t, fileEntry, "a file is kept")
	require.FileExists(t, filepath.Join(target, "x"), "a symlink is not followed")
	_, err = os.Lstat(link)
	require.NoError(t, err, "a symlink is kept")
	matches, err := filepath.Glob(filepath.Join(root, "*.purge."+strconv.Itoa(os.Getpid())))
	require.NoError(t, err)
	require.Empty(t, matches, "no leftover of the renames of the sweep")

	// Its user gone, the old cache in use is swept.
	stopUser()
	removed, err = Sweep(maxAge, log)
	require.NoError(t, err)
	require.Equal(t, 1, removed)
	require.NoDirExists(t, inUse)
}

func TestSweepNoCacheDir(t *testing.T) {
	rawconfig.Load(map[string]string{"OSVC_ROOT_PATH": t.TempDir()})
	defer rawconfig.Load(map[string]string{})
	removed, err := Sweep(48*time.Hour, plog.NewDefaultLogger())
	require.NoError(t, err)
	require.Equal(t, 0, removed)
}

// The lock files of the cache files of the sessions, left by processes killed
// holding them, are swept when old and unlocked, the others kept.
func TestSweepLocks(t *testing.T) {
	rawconfig.Load(map[string]string{"OSVC_ROOT_PATH": t.TempDir()})
	defer rawconfig.Load(map[string]string{})
	require.NoError(t, PurgeCache())
	defer func() { _ = PurgeCache() }()

	root := rawconfig.Paths.Lock
	require.NoError(t, os.MkdirAll(root, 0700))
	old := time.Now().Add(-72 * time.Hour)

	mkfile := func(name string, mtime time.Time) string {
		t.Helper()
		p := filepath.Join(root, name)
		require.NoError(t, os.WriteFile(p, []byte(`{"pid":1}`), 0600))
		require.NoError(t, os.Chtimes(p, mtime, mtime))
		return p
	}
	newID := func() string { return uuid.New().String() }

	oldUnused := mkfile(newID()+"-out-vgs", old)
	oldSlash := mkfile(newID()+"-out-a(slash)b", old)
	recent := mkfile(newID()+"-out-vgs", time.Now())
	inUse := mkfile(newID()+"-out-losetup", old)
	own := mkfile(xsession.SessionID().String()+"-out-vgs", old)
	others := []string{
		mkfile("config", old),
		mkfile("ageing-out-iam-token", old),
		mkfile(newID()+"-outvgs", old),
		mkfile(newID()+"-out-", old),
		mkfile("{"+newID()[2:]+"}-out-vgs", old),
	}
	target := mkfile("target", old)
	link := filepath.Join(root, newID()+"-out-link")
	require.NoError(t, os.Symlink(target, link))
	dir := filepath.Join(root, newID()+"-out-dir")
	require.NoError(t, os.Mkdir(dir, 0700))
	require.NoError(t, os.Chtimes(dir, old, old))

	stopUser := startUser(t, inUse)
	require.NoError(t, os.Chtimes(inUse, old, old))

	removed, err := Sweep(48*time.Hour, plog.NewDefaultLogger())
	require.NoError(t, err)
	require.Equal(t, 2, removed, "the old unused lock files")
	require.NoFileExists(t, oldUnused)
	require.NoFileExists(t, oldSlash)
	for _, p := range append([]string{recent, inUse, own, target}, others...) {
		require.FileExists(t, p, "kept")
	}
	_, err = os.Lstat(link)
	require.NoError(t, err, "a symlink is kept")
	require.DirExists(t, dir, "a directory is kept")

	// Its holder gone, the old lock file in use is swept.
	stopUser()
	removed, err = Sweep(48*time.Hour, plog.NewDefaultLogger())
	require.NoError(t, err)
	require.Equal(t, 1, removed)
	require.NoFileExists(t, inUse)
}

// The lock files of a session a process uses, holding the shared lock of its
// users file as it does before it opens a lock file, are not removed, old and
// unlocked as they are: a process of the session may be about to wait on
// one, and lock the file removed while another locks a new one at its path.
// Its users gone, the session is swept, directory and lock files.
func TestSweepLocksOfASessionInUse(t *testing.T) {
	rawconfig.Load(map[string]string{"OSVC_ROOT_PATH": t.TempDir()})
	defer rawconfig.Load(map[string]string{})
	require.NoError(t, PurgeCache())
	defer func() { _ = PurgeCache() }()

	old := time.Now().Add(-72 * time.Hour)
	id := uuid.New().String()
	dir := filepath.Join(rawconfig.Paths.Cache, id)
	require.NoError(t, os.MkdirAll(dir, 0700))
	users := filepath.Join(dir, usersFileName)
	require.NoError(t, os.WriteFile(users, nil, 0600))
	require.NoError(t, os.MkdirAll(rawconfig.Paths.Lock, 0700))
	lock := filepath.Join(rawconfig.Paths.Lock, id+"-out-vgs")
	require.NoError(t, os.WriteFile(lock, nil, 0600))
	for _, p := range []string{users, lock, dir} {
		require.NoError(t, os.Chtimes(p, old, old))
	}

	stopUser := startUser(t, users)
	removed, err := Sweep(48*time.Hour, plog.NewDefaultLogger())
	require.NoError(t, err)
	require.Equal(t, 0, removed)
	require.FileExists(t, lock, "the lock file of a session in use is kept")
	require.DirExists(t, dir)

	stopUser()
	removed, err = Sweep(48*time.Hour, plog.NewDefaultLogger())
	require.NoError(t, err)
	require.Equal(t, 2, removed, "the directory and the lock file")
	require.NoFileExists(t, lock)
	require.NoDirExists(t, dir)
}

// The lock files of a session with no cache directory left are removed under
// the lock of the users of a directory made for the time of the removal, and
// gone with it: nothing is left in the cache.
func TestSweepOrphanLocksLeaveNoDirectory(t *testing.T) {
	rawconfig.Load(map[string]string{"OSVC_ROOT_PATH": t.TempDir()})
	defer rawconfig.Load(map[string]string{})
	require.NoError(t, PurgeCache())
	defer func() { _ = PurgeCache() }()

	old := time.Now().Add(-72 * time.Hour)
	require.NoError(t, os.MkdirAll(rawconfig.Paths.Lock, 0700))
	id := uuid.New().String()
	var locks []string
	for _, key := range []string{"vgs", "losetup"} {
		p := filepath.Join(rawconfig.Paths.Lock, id+"-out-"+key)
		require.NoError(t, os.WriteFile(p, nil, 0600))
		require.NoError(t, os.Chtimes(p, old, old))
		locks = append(locks, p)
	}

	removed, err := Sweep(48*time.Hour, plog.NewDefaultLogger())
	require.NoError(t, err)
	require.Equal(t, 2, removed, "the lock files, not the directory made for their removal")
	for _, p := range locks {
		require.NoFileExists(t, p)
	}
	entries, err := os.ReadDir(rawconfig.Paths.Cache)
	if !os.IsNotExist(err) {
		require.NoError(t, err)
	}
	require.Empty(t, entries, "no directory left in the cache")
}

// A session whose cache directory is recent keeps its old lock files: the age
// of a session is the one of its newest entry.
func TestSweepLocksOfARecentSession(t *testing.T) {
	rawconfig.Load(map[string]string{"OSVC_ROOT_PATH": t.TempDir()})
	defer rawconfig.Load(map[string]string{})
	require.NoError(t, PurgeCache())
	defer func() { _ = PurgeCache() }()

	old := time.Now().Add(-72 * time.Hour)
	id := uuid.New().String()
	dir := filepath.Join(rawconfig.Paths.Cache, id)
	require.NoError(t, os.MkdirAll(dir, 0700))
	require.NoError(t, os.MkdirAll(rawconfig.Paths.Lock, 0700))
	lock := filepath.Join(rawconfig.Paths.Lock, id+"-out-vgs")
	require.NoError(t, os.WriteFile(lock, nil, 0600))
	require.NoError(t, os.Chtimes(lock, old, old))

	removed, err := Sweep(48*time.Hour, plog.NewDefaultLogger())
	require.NoError(t, err)
	require.Equal(t, 0, removed)
	require.FileExists(t, lock)
	require.DirExists(t, dir)
}

// A lock file gone before its sweep is not made again: it is opened as it is,
// never created.
func TestSweepLockMakesNoFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), uuid.New().String()+"-out-vgs")
	done, err := sweepLock(path)
	require.NoError(t, err)
	require.False(t, done)
	require.NoFileExists(t, path, "a lock file gone is not made again")

	require.NoError(t, os.WriteFile(path, nil, 0600))
	done, err = sweepLock(path)
	require.NoError(t, err)
	require.True(t, done)
	require.NoFileExists(t, path)

	// A symlink is not followed.
	target := filepath.Join(t.TempDir(), "target")
	require.NoError(t, os.WriteFile(target, nil, 0600))
	require.NoError(t, os.Symlink(target, path))
	done, err = sweepLock(path)
	require.NoError(t, err)
	require.False(t, done)
	require.FileExists(t, target)
}
