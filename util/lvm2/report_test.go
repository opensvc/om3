//go:build linux

package lvm2

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/util/capabilities"
	"github.com/opensvc/om3/v3/util/plog"
)

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "lvm2-test-")
	if err != nil {
		panic(err)
	}
	capabilities.SetCacheFile(filepath.Join(dir, "capabilities.json"))
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// scanLVMVersion scans the capabilities of a node with the lvm version given,
// and restores the ones of a node not scanned at the end of the test.
func scanLVMVersion(t *testing.T, version string) {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "lvs"), []byte("#!/bin/sh\n"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "lvm"), []byte("#!/bin/sh\necho '  LVM version:     "+version+"'\nexit 5\n"), 0755))
	scan := func(path string) {
		saved := os.Getenv("PATH")
		defer func() { _ = os.Setenv("PATH", saved) }()
		require.NoError(t, os.Setenv("PATH", path))
		require.NoError(t, capabilities.Scan(context.Background()))
	}
	scan(dir)
	t.Cleanup(func() { scan(t.TempDir()) })
}

// The text report of a lvm making no json one is read as the json report.
func TestParseReport(t *testing.T) {
	text := `  LVM2_VG_NAME='data' LVM2_PV_COUNT='2' LVM2_VG_ATTR='wz--n-' LVM2_VG_SIZE='<9.99g' LVM2_VG_TAGS='local,@n1' LVM2_PV_NAME='/dev/vdb' LVM2_VG_SYSTEMID='n1'
  LVM2_VG_NAME='data' LVM2_PV_COUNT='2' LVM2_VG_ATTR='wz--n-' LVM2_VG_SIZE='<9.99g' LVM2_VG_TAGS='local,@n1' LVM2_PV_NAME='/dev/vdc' LVM2_VG_SYSTEMID='n1'
`
	jsn := `{"report":[{"vg":[
{"vg_name":"data","pv_count":"2","vg_attr":"wz--n-","vg_size":"<9.99g","vg_tags":"local,@n1","pv_name":"/dev/vdb","vg_systemid":"n1"},
{"vg_name":"data","pv_count":"2","vg_attr":"wz--n-","vg_size":"<9.99g","vg_tags":"local,@n1","pv_name":"/dev/vdc","vg_systemid":"n1"}]}]}`
	fromText, err := parseReport([]byte(text))
	require.NoError(t, err)
	fromJSON, err := parseReport([]byte(jsn))
	require.NoError(t, err)
	require.Len(t, fromJSON.Report[0].VG, 2)
	require.Equal(t, fromJSON.Report[0].VG, fromText.Report[0].VG)

	text = `  LVM2_LV_NAME='lv1' LVM2_VG_NAME='data' LVM2_LV_ATTR='-wi-a-----' LVM2_LV_SIZE='264241152' LVM2_POOL_LV='' LVM2_SEGTYPE='linear' LVM2_DEVICES='/dev/vdb(0),/dev/vdc(0)'`
	fromText, err = parseReport([]byte(text))
	require.NoError(t, err)
	require.Equal(t, []LVInfo{{LVName: "lv1", VGName: "data", LVAttr: "-wi-a-----", LVSize: "264241152", SegType: "linear", Devices: "/dev/vdb(0),/dev/vdc(0)"}}, fromText.Report[0].LV)

	fromText, err = parseReport(nil)
	require.NoError(t, err)
	require.Len(t, fromText.Report, 1, "an empty report is no group, not no report")
	require.Empty(t, fromText.Report[0].VG)

	_, err = parseReport([]byte("  Usage: vgs\n"))
	require.Error(t, err)
}

func TestVersionCapabilities(t *testing.T) {
	for v, want := range map[string][]string{
		"  LVM version:     2.03.16(2) (2022-05-18)\n  Library version: 1.02.185": {JSONCapability, AutoActivationCapability},
		"  LVM version:     2.03.12(2) (2021-05-07)":                              {JSONCapability, AutoActivationCapability},
		"  LVM version:     2.03.07(2) (2019-11-30)":                              {JSONCapability},
		"  LVM version:     2.02.187(2)-RHEL7 (2020-03-24)":                       {JSONCapability},
		"  LVM version:     2.02.158(2) (2016-06-25)":                             {JSONCapability},
		"  LVM version:     2.02.133(2) (2015-10-30)":                             nil,
		"  LVM version:     2.02.98(2) (2012-10-15)":                              nil,
		"": nil,
	} {
		require.Equal(t, want, versionCapabilities(v), v)
	}
}

// lvchange before 2.02.99 has no -K, and exits with 3: the volume is
// activated without it.
func TestActivateToWipeWithoutTheSkipOption(t *testing.T) {
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "lvchange"), []byte(`#!/bin/sh
echo "$*" >>`+calls+`
case "$*" in *-K*) exit 3;; esac
`), 0755))
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	require.NoError(t, NewLV("data", "lv1").ActivateToWipe(context.Background()))
	b, err := os.ReadFile(calls)
	require.NoError(t, err)
	require.Equal(t, `-ay --config activation { volume_list=["data"] } -K data/lv1
-ay --config activation { volume_list=["data"] } data/lv1
`, string(b))
}

// lvcreate of the lvm of the distributions of 2014 has no --yes, and exits
// with 3: the volume is made without it, but when lvm is known to have it, the
// command line refused then being the one of the configuration.
func TestLVCreateWithoutTheYesOption(t *testing.T) {
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "lvcreate"), []byte(`#!/bin/sh
echo "$*" >>`+calls+`
case "$*" in *--yes*) exit 3;; esac
`), 0755))
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	create := func() (string, error) {
		_ = os.Remove(calls)
		err := NewLV("data", "lv1").Create(context.Background(), "8m", nil)
		b, _ := os.ReadFile(calls)
		return string(b), err
	}
	scanLVMVersion(t, "2.02.98(2) (2012-10-15)")
	got, err := create()
	require.NoError(t, err)
	require.Equal(t, "-L 8388608B --yes -n lv1 data\n-L 8388608B -n lv1 data\n", got)

	scanLVMVersion(t, "2.03.16(2) (2022-05-18)")
	got, err = create()
	require.Error(t, err)
	require.Equal(t, "-L 8388608B --yes -n lv1 data\n", got)
}

// The report is asked in json of a lvm known to make one, in text of any
// other, as on a node whose capabilities are not scanned yet.
func TestReportArgs(t *testing.T) {
	scanLVMVersion(t, "2.02.98(2) (2012-10-15)")
	require.Equal(t, []string{"--noheadings", "--nameprefixes", "--config", "config{checks=0} report{quoted=1 columns_as_rows=0 colums_as_rows=0}", "-o", "devices"}, reportArgs("-o", "devices"))
	scanLVMVersion(t, "2.03.16(2) (2022-05-18)")
	require.Equal(t, []string{"--reportformat", "json", "-o", "devices"}, reportArgs("-o", "devices"))
}

// The import of the devices is skipped by a lvm with no command for it.
func TestImportDevicesWithoutTheCommand(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	require.NoError(t, NewVG("data", WithLogger(plog.NewDefaultLogger())).importDevices(context.Background()))
}

// A lvm not known to have the property is not asked to change it.
func TestDisableAutoActivation(t *testing.T) {
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	for _, name := range []string{"vgchange", "lvchange"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\necho \"$0 $*\" >>"+calls+"\n"), 0755))
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	disable := func() string {
		require.NoError(t, NewVG("data", WithLogger(plog.NewDefaultLogger())).DisableAutoActivation(context.Background()))
		require.NoError(t, NewLV("data", "lv1").DisableAutoActivation(context.Background()))
		b, _ := os.ReadFile(calls)
		return string(b)
	}
	scanLVMVersion(t, "2.02.187(2)-RHEL7 (2020-03-24)")
	require.Empty(t, disable())
	scanLVMVersion(t, "2.03.16(2) (2022-05-18)")
	require.Equal(t, dir+"/vgchange --setautoactivation n data\n"+dir+"/lvchange --setautoactivation n data/lv1\n", disable())
}
