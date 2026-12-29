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

// A configuration left on the drbd of another object, or not telling which one
// it names, is refused and left as it is.
func TestDoDrbdVolumesRefused(t *testing.T) {
	va := rescontainer.DrbdVolume{Path: "/dev/drbd/by-res/a/0", Minor: "996", Minors: []string{"990", "996"}}
	vb := rescontainer.DrbdVolume{Path: "/dev/drbd/by-res/b/0", Minor: "990", Minors: []string{"991", "990"}}
	held := va
	held.Held = true
	for name, tc := range map[string]struct {
		source  string
		volumes []rescontainer.DrbdVolume
		refused string
	}{
		"of another object":           {"/dev/drbd980", []rescontainer.DrbdVolume{va}, "/dev/drbd980 is not a drbd of the service"},
		"one or the other":            {"/dev/drbd990", []rescontainer.DrbdVolume{va, vb}, "among /dev/drbd/by-res/a/0, /dev/drbd/by-res/b/0"},
		"its own is under a fs":       {"/dev/drbd980", []rescontainer.DrbdVolume{held}, ""},
		"of a service with no drbd":   {"/dev/drbd980", nil, ""},
		"by the name of its resource": {"/dev/drbd/by-res/other/0", []rescontainer.DrbdVolume{va}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			r := &T{Name: "ct1"}
			r.SetLoggerForTest(plog.NewDefaultLogger())
			b := []byte("lxc.rootfs.path = " + tc.source + "\n")
			cf := filepath.Join(t.TempDir(), "config")
			require.NoError(t, os.WriteFile(cf, b, 0o640))
			err := r.doDrbdVolumes(cf, b, tc.volumes)
			if tc.refused == "" {
				assert.NoError(t, err)
			} else {
				assert.ErrorContains(t, err, tc.refused)
			}
			after, err := os.ReadFile(cf)
			require.NoError(t, err)
			assert.Equal(t, string(b), string(after))
		})
	}
}

func TestDrbdSourcesOfAFormerRootfs(t *testing.T) {
	assert.Equal(t, []string{"/dev/drbd3", "/dev/drbd4"}, drbdSources([]byte("lxc.rootfs = /dev/drbd3\nlxc.rootfs.path = nbd:/dev/drbd4")))
	assert.Empty(t, drbdSources([]byte("lxc.rootfs.path = dir:/srv/ct1\n")))
}
