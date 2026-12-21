package xconfig

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/util/lock"
)

// A write given a base lands only over it: a file written, created or
// removed meanwhile refuses it, and is left as the other writer left it.
func TestInstallOverBase(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "foo.conf")
	setFile := func(s string) {
		require.NoError(t, os.WriteFile(dst, []byte(s), 0600))
	}
	newSrc := func() string {
		src := filepath.Join(dir, ".foo.conf.tmp")
		require.NoError(t, os.WriteFile(src, []byte("[DEFAULT]\nwritten = true\n"), 0600))
		return src
	}
	content := func() string {
		b, err := os.ReadFile(dst)
		if os.IsNotExist(err) {
			return "<none>"
		}
		require.NoError(t, err)
		return string(b)
	}

	setFile("[DEFAULT]\n")
	base, err := ReadBase(dst)
	require.NoError(t, err)
	require.NoError(t, install(newSrc(), dst, &base))
	assert.Equal(t, "[DEFAULT]\nwritten = true\n", content(), "the file checked against is written over")

	for _, tc := range []struct {
		name   string
		before func()
		after  func()
		left   string
	}{
		{"written meanwhile", func() { setFile("[DEFAULT]\n") }, func() { setFile("[DEFAULT]\nother = 1\n") }, "[DEFAULT]\nother = 1\n"},
		{"created meanwhile", func() { _ = os.Remove(dst) }, func() { setFile("[DEFAULT]\n") }, "[DEFAULT]\n"},
		{"removed meanwhile", func() { setFile("[DEFAULT]\n") }, func() { require.NoError(t, os.Remove(dst)) }, "<none>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.before()
			base, err := ReadBase(dst)
			require.NoError(t, err)
			tc.after()
			assert.ErrorIs(t, install(newSrc(), dst, &base), ErrConfigChanged)
			assert.Equal(t, tc.left, content())
		})
	}

	t.Run("no base", func(t *testing.T) {
		setFile("[DEFAULT]\nother = 1\n")
		require.NoError(t, InstallFile(newSrc(), dst))
		assert.Equal(t, "[DEFAULT]\nwritten = true\n", content())
	})
}

// The lock of a configuration file is kept out of the directory the daemon
// watches.
// What a write does as it lands is done by the write that lands alone: two
// writes racing over the same base, the one refused does nothing, and the
// one whose file is not replaced after all undoes it.
func TestInstallLanding(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "foo.conf")
	newSrc := func() string {
		src := filepath.Join(dir, ".foo.conf.tmp")
		require.NoError(t, os.WriteFile(src, []byte("[DEFAULT]\n"), 0600))
		return src
	}
	var landed, undone, kept int
	done := func(ok bool) {
		if ok {
			kept++
		} else {
			undone++
		}
	}
	landing := func() (func(bool), error) {
		landed++
		return done, nil
	}

	first, err := ReadBase(dst)
	require.NoError(t, err)
	second, err := ReadBase(dst)
	require.NoError(t, err)
	firstLanding, secondLanding := first.Landing(landing), second.Landing(landing)
	require.NoError(t, install(newSrc(), dst, &firstLanding))
	assert.Equal(t, 1, landed, "the write landing runs it")
	assert.Equal(t, 1, kept, "and says it landed")
	assert.ErrorIs(t, install(newSrc(), dst, &secondLanding), ErrConfigChanged)
	assert.Equal(t, 1, landed, "the write refused does not run it")
	assert.Equal(t, 0, undone)

	base, err := ReadBase(dst)
	require.NoError(t, err)
	base = base.Landing(landing)
	assert.Error(t, install(filepath.Join(dir, "missing"), dst, &base))
	assert.Equal(t, 2, landed)
	assert.Equal(t, 1, undone, "the write whose file is not replaced undoes it")

	base, err = ReadBase(dst)
	require.NoError(t, err)
	base = base.Landing(func() (func(bool), error) { landed++; return done, os.ErrPermission })
	assert.ErrorIs(t, install(newSrc(), dst, &base), os.ErrPermission, "an error of the landing refuses the write")
	assert.Equal(t, 2, undone, "and undoes what the landing did before failing")
}

// Landings given to one base run in order, a failing one refusing the write
// without the next run, and every one run is told the write did not land.
func TestInstallLandingsChain(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "foo.conf")
	src := filepath.Join(dir, ".foo.conf.tmp")
	require.NoError(t, os.WriteFile(src, []byte("[DEFAULT]\n"), 0600))
	var order []string
	step := func(name string, err error) func() (func(bool), error) {
		return func() (func(bool), error) {
			order = append(order, name)
			return func(landed bool) { order = append(order, fmt.Sprintf("%s landed=%v", name, landed)) }, err
		}
	}

	base, err := ReadBase(dst)
	require.NoError(t, err)
	base = base.Landing(step("a", nil)).Landing(step("b", os.ErrPermission)).Landing(step("c", nil))
	assert.ErrorIs(t, install(src, dst, &base), os.ErrPermission)
	assert.Equal(t, []string{"a", "b", "b landed=false", "a landed=false"}, order)
	assert.NoFileExists(t, dst)

	order = nil
	base, err = ReadBase(dst)
	require.NoError(t, err)
	base = base.Landing(step("a", nil)).Landing(step("b", nil))
	require.NoError(t, install(src, dst, &base))
	assert.Equal(t, []string{"a", "b", "b landed=true", "a landed=true"}, order)
}

func TestInstallLockPath(t *testing.T) {
	saved := rawconfig.Paths
	t.Cleanup(func() { rawconfig.Paths = saved })
	rawconfig.Paths.Etc = "/etc/opensvc"
	rawconfig.Paths.Lock = "/var/lib/opensvc/lock"
	assert.Equal(t, "/var/lib/opensvc/lock/config/ns1/svc/foo.conf", installLockPath("/etc/opensvc/ns1/svc/foo.conf"))
	assert.Equal(t, "/var/lib/opensvc/lock/config/cluster.conf", installLockPath("/etc/opensvc/cluster.conf"))
	assert.Equal(t, "/tmp/x/.foo.conf.lock", installLockPath("/tmp/x/foo.conf"))
	assert.Equal(t, "/etc/.opensvc.lock", installLockPath("/etc/opensvc"))
}

// A file synced by its writer is installed by a rename alone, under the
// lock: its content in place, the source gone.
func TestInstallSyncedFile(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "a.conf.1.tmp")
	dst := filepath.Join(dir, "a.conf")
	require.NoError(t, os.WriteFile(dst, []byte("[DEFAULT]\nold = 1\n"), 0o600))
	require.NoError(t, os.WriteFile(src, []byte("[DEFAULT]\nnew = 1\n"), 0o600))
	require.NoError(t, InstallSyncedFile(src, dst))
	b, err := os.ReadFile(dst)
	require.NoError(t, err)
	require.Equal(t, "[DEFAULT]\nnew = 1\n", string(b))
	_, err = os.Stat(src)
	require.True(t, os.IsNotExist(err))
}

// A write of a configuration loaded from its file lands over the file
// whatever it holds now, and never once the file is gone: the object was
// deleted meanwhile, and the write would create it again.
func TestInstallOverAFileKept(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "foo.conf")
	newSrc := func() string {
		src := filepath.Join(dir, ".foo.conf.tmp")
		require.NoError(t, os.WriteFile(src, []byte("[DEFAULT]\nwritten = true\n"), 0600))
		return src
	}

	require.NoError(t, os.WriteFile(dst, []byte("[DEFAULT]\nother = 1\n"), 0600))
	require.NoError(t, install(newSrc(), dst, keptBase()), "a file changed meanwhile is written over, as before")
	b, err := os.ReadFile(dst)
	require.NoError(t, err)
	assert.Equal(t, "[DEFAULT]\nwritten = true\n", string(b))

	require.NoError(t, RemoveFile(dst))
	err = install(newSrc(), dst, keptBase())
	assert.ErrorIs(t, err, ErrConfigDeleted)
	assert.NoFileExists(t, dst, "the file removed is not created again")

	require.NoError(t, install(newSrc(), dst, nil), "a write with no base creates the file, as the one of a new object")
	assert.FileExists(t, dst)
}

// The removal of a configuration file waits for the lock its writers take,
// and a file already gone is no error.
func TestRemoveFile(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "foo.conf")
	require.NoError(t, os.WriteFile(dst, []byte("[DEFAULT]\n"), 0600))

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	unlock, err := lock.Exclusive(ctx, installLockPath(dst))
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() { done <- RemoveFile(dst) }()
	select {
	case err := <-done:
		unlock()
		t.Fatalf("the removal did not wait for the lock of the file: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	assert.FileExists(t, dst)
	unlock()
	require.NoError(t, <-done)
	assert.NoFileExists(t, dst)

	require.NoError(t, RemoveFile(dst), "a file already gone")
}

// The copy of an edit is installed over the file edited only while that
// file is there.
func TestInstallEdit(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "foo.conf")
	src := dst + ".tmp"
	require.NoError(t, os.WriteFile(dst, []byte("[DEFAULT]\n"), 0600))
	require.NoError(t, os.WriteFile(src, []byte("[DEFAULT]\nedited = true\n"), 0600))
	require.NoError(t, InstallEdit(src, dst))
	b, err := os.ReadFile(dst)
	require.NoError(t, err)
	assert.Equal(t, "[DEFAULT]\nedited = true\n", string(b))

	require.NoError(t, RemoveFile(dst))
	assert.ErrorIs(t, InstallEdit(src, dst), ErrConfigDeleted)
	assert.NoFileExists(t, dst)
	assert.FileExists(t, src, "the copy edited is left to its caller")
}
