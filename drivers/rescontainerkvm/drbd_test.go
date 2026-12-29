package rescontainerkvm

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/drivers/rescontainer"
	"github.com/opensvc/om3/v3/util/drbd"
	"github.com/opensvc/om3/v3/util/hostname"
)

// drbdConfigOf returns the configuration of the drbd vm1, on minor 0 of the
// node from and on minor 6 of n2, which has the drbd of another object on its
// minor 0.
func drbdConfigOf(t *testing.T, from string) *drbd.Config {
	t.Helper()
	host := func(name, minor string) string {
		return `<host name="` + name + `"><volume vnr="0"><device minor="` + minor + `">/dev/drbd` + minor + `</device></volume></host>`
	}
	config, err := drbd.ParseConfig([]byte(`<config file="/etc/drbd.conf">
<resource name="vm1">` + host(from, "0") + host("n2", "6") + host("n3", "0") + `</resource>
<resource name="other">` + host("n2", "0") + host("n3", "1") + `</resource>
</config>`))
	require.NoError(t, err)
	return config
}

// The guest of a definition written on another node opened here the drbd of
// another object.
func TestDoDrbdVolumes(t *testing.T) {
	saved := configDir
	defer func() { configDir = saved }()
	const a = "/dev/drbd/by-res/a/0"
	va := rescontainer.DrbdVolume{Path: a, Minor: "996", Minors: []string{"990", "996"}}
	definition := func(p string) string {
		return "<domain>\n  <devices>\n    <disk type='block' device='disk'>\n      <source dev='" + p + "' index='1'/>\n      <target dev='vda'/>\n    </disk>\n    <interface type='direct'><source dev='br0' mode='bridge'/></interface>\n  </devices>\n</domain>\n"
	}
	for name, tc := range map[string]struct {
		source  string
		volumes []rescontainer.DrbdVolume
		want    string
		refused string
	}{
		"written on this node": {"/dev/drbd996", []rescontainer.DrbdVolume{va}, a, ""},
		"written on the peer":  {"/dev/drbd990", []rescontainer.DrbdVolume{va}, a, ""},
		"no node has it so":    {"/dev/drbd980", []rescontainer.DrbdVolume{va}, "/dev/drbd980", "not a drbd of the service, and none on " + a},
		"no drbd of its own":   {"/dev/drbd980", nil, "/dev/drbd980", ""},
	} {
		t.Run(name, func(t *testing.T) {
			configDir = t.TempDir()
			r := newStopTestT(t)
			require.NoError(t, os.WriteFile(r.configFile(), []byte(definition(tc.source)), 0o600))
			disks, err := r.moveDisks()
			require.NoError(t, err)
			err = r.doDrbdVolumes(disks, tc.volumes)
			if tc.refused == "" {
				assert.NoError(t, err)
			} else {
				assert.ErrorContains(t, err, tc.refused)
			}
			b, err := os.ReadFile(r.configFile())
			require.NoError(t, err)
			assert.Equal(t, definition(tc.want), string(b))
		})
	}
}

func TestForeignDrbdErrorOfADrbdTheServiceUses(t *testing.T) {
	disks := []moveDisk{{Target: "vda", Source: "/dev/drbd980"}}
	v := rescontainer.DrbdVolume{Path: "/dev/drbd996", Minor: "996"}
	assert.Error(t, foreignDrbdError("vm1", disks, []rescontainer.DrbdVolume{v}))
	v.Held = true
	assert.NoError(t, foreignDrbdError("vm1", disks, []rescontainer.DrbdVolume{v}), "a filesystem of the service is on it")
}

func TestMoveDrbdError(t *testing.T) {
	config := drbdConfigOf(t, "n1")
	disk := func(p string) []moveDisk { return []moveDisk{{Target: "vda", Source: p}} }

	err := moveDrbdError("vm1", disk("/dev/drbd0"), config, "n1", "n2")
	assert.ErrorContains(t, err, "on /dev/drbd0, the drbd vm1 here, which is /dev/drbd6 on n2")

	assert.NoError(t, moveDrbdError("vm1", disk("/dev/drbd0"), config, "n1", "n3"), "the same minor on both")
	assert.NoError(t, moveDrbdError("vm1", disk("/dev/drbd/by-res/vm1/0"), config, "n1", "n2"))
	assert.NoError(t, moveDrbdError("vm1", disk("/dev/drbd7"), config, "n1", "n2"), "not in the configuration")
	assert.NoError(t, moveDrbdError("vm1", disk("/dev/drbd0"), config, "n1", "n4"), "no replica there")
}

// The guest runs with the definition it was started with, which an edit does
// not change, and which is the one sent to the destination.
func TestCheckMoveDrbdReadsTheLiveDefinition(t *testing.T) {
	saved := rescontainer.GetDrbdConfig
	defer func() { rescontainer.GetDrbdConfig = saved }()
	config := drbdConfigOf(t, hostname.Hostname())
	rescontainer.GetDrbdConfig = func() (*drbd.Config, error) { return config, nil }

	definition := func(p string) string {
		return `<domain><devices><disk type="block" device="disk"><source dev="` + p + `"/><target dev="vda"/></disk></devices></domain>`
	}
	const stable = "/dev/drbd/by-res/vm1/0"
	for name, tc := range map[string]struct {
		live, inactive string
		refused        bool
	}{
		"both by resource":    {stable, stable, false},
		"edited, not started": {"/dev/drbd0", stable, true},
		"live only":           {stable, "/dev/drbd0", true},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			script := "#!/bin/sh\ncase \"$*\" in\n*--inactive*) echo '" + definition(tc.inactive) + "';;\n*) echo '" + definition(tc.live) + "';;\nesac\n"
			require.NoError(t, os.WriteFile(filepath.Join(dir, "virsh"), []byte(script), 0o755))
			t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
			err := newStopTestT(t).checkMoveDrbd(t.Context(), "n2")
			if tc.refused {
				assert.ErrorContains(t, err, "which is /dev/drbd6 on n2")
			} else {
				assert.NoError(t, err)
			}
		})
	}
}
