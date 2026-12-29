package rescontainerlxc

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/drivers/rescontainer"
	"github.com/opensvc/om3/v3/util/plog"
)

// The configuration written on the peer, where the drbd of the service has the
// minor 990, names on this node the drbd of another object.
func TestDoDrbdVolumes(t *testing.T) {
	before := `# lxc.rootfs.path = /dev/drbd990
lxc.rootfs.path = /dev/drbd990
lxc.mount.entry = /dev/drbd990 srv ext4 defaults 0 0
lxc.mount.entry=/dev/drbd990 dev/drbd990 none bind,create=file 0 0
lxc.mount.entry = /srv/dev/drbd990 mnt none bind 0 0
lxc.mount.entry = /dev/drbd980 other ext4 defaults 0 0
lxc.uts.name = /dev/drbd990
`
	after := `# lxc.rootfs.path = /dev/drbd990
lxc.rootfs.path = /dev/drbd/by-res/a/0
lxc.mount.entry = /dev/drbd/by-res/a/0 srv ext4 defaults 0 0
lxc.mount.entry=/dev/drbd/by-res/a/0 dev/drbd990 none bind,create=file 0 0
lxc.mount.entry = /srv/dev/drbd990 mnt none bind 0 0
lxc.mount.entry = /dev/drbd980 other ext4 defaults 0 0
lxc.uts.name = /dev/drbd990
`
	r := &T{Name: "ct1"}
	r.SetLoggerForTest(plog.NewDefaultLogger())
	cf := filepath.Join(t.TempDir(), "config")
	require.NoError(t, os.WriteFile(cf, []byte(before), 0o640))
	volumes := []rescontainer.DrbdVolume{{Path: "/dev/drbd/by-res/a/0", Minor: "996", Minors: []string{"990", "996"}}}
	require.NoError(t, r.doDrbdVolumes(cf, []byte(before), volumes))
	b, err := os.ReadFile(cf)
	require.NoError(t, err)
	assert.Equal(t, after, string(b))
	info, err := os.Stat(cf)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o640), info.Mode().Perm())
}

func TestDrbdSourcesOfAFormerRootfs(t *testing.T) {
	assert.Equal(t, []string{"/dev/drbd3", "/dev/drbd4"}, drbdSources([]byte("lxc.rootfs = /dev/drbd3\nlxc.rootfs.path = nbd:/dev/drbd4")))
	assert.Empty(t, drbdSources([]byte("lxc.rootfs.path = dir:/srv/ct1\n")))
}
