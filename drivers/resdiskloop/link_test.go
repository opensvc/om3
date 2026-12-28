//go:build linux

package resdiskloop

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/util/sessioncache"
)

// losetupListing makes losetup, on the PATH, list the loop devices of out, and
// delete them.
func losetupListing(t *testing.T, out string) {
	t.Helper()
	dir := t.TempDir()
	list := filepath.Join(dir, "list")
	require.NoError(t, os.WriteFile(list, []byte("NAME BACK-FILE\n"+out), 0o644))
	script := "#!/bin/sh\nif [ \"$1\" = -d ]; then sed -i \"\\#^$2 #d\" " + list + "; else cat " + list + "; fi\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "losetup"), []byte(script), 0o755))
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	sessioncache.Clear("losetup")
	t.Cleanup(func() { sessioncache.Clear("losetup") })
}

func newLinked(t *testing.T, rid string) *T {
	t.Helper()
	saved := linkRoot
	linkRoot = t.TempDir()
	t.Cleanup(func() { linkRoot = saved })
	r := &T{File: "/srv/a.img", ObjectID: uuid.MustParse("8a3994e4-d1bb-4de8-a4d1-6ac2c328f77b")}
	require.NoError(t, r.SetRID(rid))
	return r
}

// The device is exposed by its link, which holds neither the number of the
// loop device nor the path of the object, and by its number without the link.
func TestExposedByLink(t *testing.T) {
	ctx := context.Background()
	losetupListing(t, "/dev/loop3 /srv/a.img\n")
	r := newLinked(t, "disk#0")
	p := filepath.Join(linkRoot, "8a3994e4-d1bb-4de8-a4d1-6ac2c328f77b", "disk.0.0")

	devs := r.ExposedDevices(ctx)
	require.Len(t, devs, 1)
	assert.Equal(t, "/dev/loop3", devs[0].Path(), "up with no link, as set up by a former agent")

	require.NoError(t, r.linkDevice(ctx, r.loop()))
	target, err := os.Readlink(p)
	require.NoError(t, err)
	assert.Equal(t, "/dev/loop3", target)
	devs = r.ExposedDevices(ctx)
	require.Len(t, devs, 1)
	assert.Equal(t, p, devs[0].Path())
	assert.Equal(t, "/dev/loop3", r.loopDevice(ctx, r.loop()).Path())

	require.NoError(t, r.linkDevice(ctx, r.loop()), "made already")

	require.NoError(t, r.unlink("/dev/loop4"))
	assert.True(t, r.isLinked("/dev/loop3"), "the link to another device is not its own")
	require.NoError(t, r.unlink("/dev/loop3"))
	assert.NoDirExists(t, filepath.Dir(p))
	require.NoError(t, r.unlink("/dev/loop3"), "removed already")
}

// A link to a loop device gone, or to one now of the file, is made again, and
// the one to the loop device of another file is left and refused.
func TestLinkOfAnother(t *testing.T) {
	ctx := context.Background()
	losetupListing(t, "/dev/loop3 /srv/a.img\n/dev/loop4 /srv/b.img\n")
	r := newLinked(t, "disk#0")
	p := r.linkPath()
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))

	require.NoError(t, os.Symlink("/dev/loop9", p))
	require.NoError(t, r.linkDevice(ctx, r.loop()))
	assert.True(t, r.isLinked("/dev/loop3"))

	require.NoError(t, os.Remove(p))
	require.NoError(t, os.Symlink("/dev/loop4", p))
	require.ErrorContains(t, r.linkDevice(ctx, r.loop()), "/srv/b.img")
	assert.True(t, r.isLinked("/dev/loop4"))
	devs := r.ExposedDevices(ctx)
	require.Len(t, devs, 1)
	assert.Equal(t, "/dev/loop3", devs[0].Path(), "never the device of the other")

	require.NoError(t, os.Remove(p))
	require.NoError(t, os.WriteFile(p, nil, 0o600))
	require.Error(t, r.linkDevice(ctx, r.loop()), "not a link")
	assert.FileExists(t, p)
}

// The stop of a loop device deleted already removes its link, unless another
// file has the device now.
func TestStopRemovesTheLinkOfADeviceGone(t *testing.T) {
	ctx := context.Background()
	losetupListing(t, "/dev/loop4 /srv/b.img\n")
	r := newLinked(t, "disk#0")
	p := r.linkPath()
	require.NoError(t, r.Stop(ctx), "no link")

	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.Symlink("/dev/loop3", p))
	require.NoError(t, r.Stop(ctx))
	assert.NoDirExists(t, filepath.Dir(p))

	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.Symlink("/dev/loop4", p))
	require.ErrorContains(t, r.unlinkGone(ctx, r.loop()), "/srv/b.img")
	require.NoError(t, r.Stop(ctx), "the link does not fail the stop")
	assert.True(t, r.isLinked("/dev/loop4"))
}

// The stop of a file attached again by hand removes the link to the device it
// had, unless another file has that device now.
func TestStopRemovesTheLinkToAFormerDevice(t *testing.T) {
	ctx := context.Background()
	for target, isLeft := range map[string]bool{"/dev/loop9": false, "/dev/loop4": true} {
		losetupListing(t, "/dev/loop3 /srv/a.img\n/dev/loop4 /srv/b.img\n")
		r := newLinked(t, "disk#0")
		p := r.linkPath()
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.Symlink(target, p))
		require.NoError(t, r.Stop(ctx))
		assert.Equal(t, isLeft, r.isLinked(target), target)
		entry, err := r.loop().FileGet(ctx, r.File)
		require.NoError(t, err)
		assert.Nil(t, entry)
	}
}

// An object with no id has no link.
func TestNoLinkWithoutAnID(t *testing.T) {
	ctx := context.Background()
	losetupListing(t, "/dev/loop3 /srv/a.img\n")
	r := newLinked(t, "disk#0")
	r.ObjectID = uuid.Nil
	require.NoError(t, r.linkDevice(ctx, r.loop()))
	entries, err := os.ReadDir(linkRoot)
	require.NoError(t, err)
	assert.Empty(t, entries)
	assert.Equal(t, "/dev/loop3", r.ExposedDevices(ctx)[0].Path())
}
