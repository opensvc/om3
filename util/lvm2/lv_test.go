//go:build linux

package lvm2

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// The reports of lvs 2.03.16 on lv1 of 100m, extended by 150m with lv2 behind
// it on the first of the two physical volumes: a row per segment.
const (
	showSegmented = `{"report":[{"lv":[
{"lv_name":"lv1", "vg_name":"vg1", "lv_attr":"-wi-a-----", "lv_size":"264241152", "pool_lv":"", "origin":"", "data_percent":"", "metadata_percent":"", "move_pv":"", "mirror_log":"", "copy_percent":"", "convert_lv":"", "segtype":"linear", "pool_lv":""},
{"lv_name":"lv1", "vg_name":"vg1", "lv_attr":"-wi-a-----", "lv_size":"264241152", "pool_lv":"", "origin":"", "data_percent":"", "metadata_percent":"", "move_pv":"", "mirror_log":"", "copy_percent":"", "convert_lv":"", "segtype":"linear", "pool_lv":""},
{"lv_name":"lv1", "vg_name":"vg1", "lv_attr":"-wi-a-----", "lv_size":"264241152", "pool_lv":"", "origin":"", "data_percent":"", "metadata_percent":"", "move_pv":"", "mirror_log":"", "copy_percent":"", "convert_lv":"", "segtype":"linear", "pool_lv":""}
]}]}`

	devicesSegmented = `{"report":[{"lv":[
{"devices":"/dev/loop1(0)", "metadata_devices":""},
{"devices":"/dev/loop1(50)", "metadata_devices":""},
{"devices":"/dev/loop2(0)", "metadata_devices":""}
]}]}`

	reportEmpty = `{"report":[{"lv":[]}]}`
)

// fakeLVS puts first in the path a lvs that prints report and exits code.
func fakeLVS(t *testing.T, report string, code string) {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\ncat <<'EOT'\n" + report + "\nEOT\nexit " + code + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "lvs"), []byte(script), 0755))
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
}

// A volume extended has several segments, and lvs prints it once for each: it
// was said not to exist, so reported down though active, never stopped and
// never removed.
func TestLVOfSeveralSegments(t *testing.T) {
	fakeLVS(t, showSegmented, "0")
	ctx := context.Background()
	lv := NewLV("vg1", "lv1")

	exists, err := lv.Exists(ctx)
	require.NoError(t, err)
	require.True(t, exists)

	active, err := lv.IsActive(ctx)
	require.NoError(t, err)
	require.True(t, active)

	size, err := lv.Size(ctx)
	require.NoError(t, err)
	require.Equal(t, int64(264241152), size)
}

func TestLVAbsent(t *testing.T) {
	ctx := context.Background()
	lv := NewLV("vg1", "lv1")
	for _, code := range []string{"5", "0"} {
		fakeLVS(t, reportEmpty, code)
		_, err := lv.Show(ctx)
		require.ErrorIs(t, err, ErrExist, "exit code %s", code)
		exists, err := lv.Exists(ctx)
		require.NoError(t, err)
		require.False(t, exists)
	}
}

func TestLVDevicesOfSeveralSegments(t *testing.T) {
	fakeLVS(t, devicesSegmented, "0")
	l, err := NewLV("vg1", "lv1").Devices(context.Background())
	require.NoError(t, err)
	paths := make([]string, 0)
	for _, dev := range l {
		paths = append(paths, dev.Path())
	}
	require.Equal(t, []string{"/dev/loop1", "/dev/loop2"}, paths)
}

// The devices of a raid volume are volumes of its group, which lvs names with
// no path, and its metadata ones are in a field of their own.
func TestLVDevicePathsOfARaid(t *testing.T) {
	rows := []LVInfo{{
		Devices:         "lv-1_rimage_0(0),lv-1_rimage_1(0)",
		MetadataDevices: "lv-1_rmeta_0(0),lv-1_rmeta_1(0)",
	}}
	require.Equal(t, []string{
		"/dev/mapper/vg1-lv--1_rimage_0",
		"/dev/mapper/vg1-lv--1_rimage_1",
		"/dev/mapper/vg1-lv--1_rmeta_0",
		"/dev/mapper/vg1-lv--1_rmeta_1",
	}, NewLV("vg1", "lv-1").devicePaths(rows))
}
