package drbd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStablePath(t *testing.T) {
	saved := linkRoot
	defer func() { linkRoot = saved }()
	dir := t.TempDir()
	linkRoot = filepath.Join(dir, "by-res")
	device := func(name string) string {
		p := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(p, nil, 0o600))
		return p
	}
	drbd0, drbd6 := device("drbd0"), device("drbd6")

	assert.Equal(t, drbd0, StablePath("a", "0", drbd0), "no link")

	require.NoError(t, os.MkdirAll(filepath.Join(linkRoot, "a"), 0o755))
	link := filepath.Join(linkRoot, "a", "0")
	require.NoError(t, os.Symlink(drbd0, link))
	assert.Equal(t, link, StablePath("a", "0", drbd0))
	assert.Equal(t, drbd6, StablePath("a", "0", drbd6), "the link leads to another device")
	gone := filepath.Join(dir, "drbd9")
	assert.Equal(t, gone, StablePath("a", "0", gone), "the resource is down")

	link8 := filepath.Join(linkRoot, "b")
	require.NoError(t, os.Symlink(drbd6, link8))
	assert.Equal(t, link8, StablePath("b", "0", drbd6), "the link of drbd 8")
}

func TestGetResourceOfMinor(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "drbdadm.dump-xml"))
	require.NoError(t, err)
	config, err := ParseConfig(b)
	require.NoError(t, err)
	r, volume, ok := config.GetResourceOfMinor("pulsar", "1")
	require.True(t, ok)
	assert.Equal(t, "cloud-data.nc.vol.nextcloud", r.Name)
	assert.Equal(t, "0", volume)
	_, _, ok = config.GetResourceOfMinor("pulsar", "999")
	assert.False(t, ok)
	_, _, ok = config.GetResourceOfMinor("elsewhere", "1")
	assert.False(t, ok)
}

func TestMinorOfPath(t *testing.T) {
	minor, ok := MinorOfPath("/dev/drbd12")
	assert.True(t, ok)
	assert.Equal(t, "12", minor)
	for _, p := range []string{"/dev/drbd/by-res/vm1/0", "/dev/dm-1", "/dev/drbd", "/srv/dev/drbd1", ""} {
		_, ok := MinorOfPath(p)
		assert.False(t, ok, p)
	}
}
