package lvm2

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

var (
	tc = map[string]int64{
		"0 ":   0,
		"10k":  10 * 1024,
		"1m":   1 * 1024 * 1024,
		"1g":   1 * 1024 * 1024 * 1024,
		"4.4g": (4400 * 1024 * 1024 * 1024) / 1000,
	}
)

func TestVGInfo_Free(t *testing.T) {
	for vgFree, expected := range tc {
		vgInfo := VGInfo{VGFree: vgFree}
		size, err := vgInfo.Free()
		require.Nil(t, err)
		require.Equal(t, expected, size)
	}
}

func TestVGInfo_Size(t *testing.T) {
	for vgSize, expected := range tc {
		vgInfo := VGInfo{VGSize: vgSize}
		size, err := vgInfo.Size()
		require.Nil(t, err)
		require.Equal(t, expected, size)
	}
}

// The device-mapper name of a logical volume says its group, a "-" of the
// names doubled: the volumes of the group "app-db" are not the ones of the
// group "app".
func TestDMVGName(t *testing.T) {
	for name, want := range map[string]string{
		"app-lv1":        "app",
		"app--db-lv1":    "app-db",
		"app--db-my--lv": "app-db",
		"app-my--lv":     "app",
		"vgdata-lvdata":  "vgdata",
		"a--b--c-d":      "a-b-c",
	} {
		vg, ok := dmVGName(name)
		require.True(t, ok, name)
		require.Equal(t, want, vg, name)
	}
	_, ok := dmVGName("mpatha")
	require.False(t, ok, "no logical volume name")
	_, ok = dmVGName("app--db")
	require.False(t, ok, "a doubled dash only")
	require.Equal(t, "app--db-lv1", DMName("app-db", "lv1"), "the names DMName makes")
}

// vgcreate is given the kernel name of a loop device named by a link, which
// udev did not make, and any other name as it is.
func TestPVName(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	link := func(target, name string) string {
		require.NoError(t, os.WriteFile(filepath.Join(dir, target), nil, 0o600))
		require.NoError(t, os.Symlink(target, filepath.Join(dir, name)))
		return filepath.Join(dir, name)
	}
	loop, mapper := link("loop3", "disk.0.0"), link("dm-3", "mpatha")
	require.Equal(t, filepath.Join(dir, "loop3"), pvName(loop))
	require.Equal(t, filepath.Join(dir, "loop3"), pvName(filepath.Join(dir, "loop3")))
	require.Equal(t, mapper, pvName(mapper))
	require.Equal(t, "/dev/absent", pvName("/dev/absent"))
}
