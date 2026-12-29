//go:build linux

package lvm2

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/sessioncache"
)

// fakeLVM installs a vgs, a vgchange and a lvm command where the volume group
// data has the system id owner, on a node of the system id local, and returns
// a function reading the vgchange commands run.
func fakeLVM(t *testing.T, owner, local string) func() string {
	t.Helper()
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	write := func(name, script string) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script), 0755))
	}
	row := func(id string) string {
		return `{"report":[{"vg":[{"vg_name":"data","vg_tags":"@n1","pv_name":"/dev/vdb","vg_systemid":"` + id + `"},` +
			`{"vg_name":"data","vg_tags":"@n1","pv_name":"/dev/vdc","vg_systemid":"` + id + `"}]}]}`
	}
	plain := `{"report":[{"vg":[]}]}`
	if owner == "" || owner == local {
		plain = row(owner)
	}
	write("vgs", `case "$*" in
*--foreign*) echo '`+row(owner)+`';;
*) echo '`+plain+`';;
esac
`)
	write("lvm", "echo '  system ID: "+local+"'\n")
	write("vgchange", `for a; do printf '%s|' "$a"; done >>`+calls+"\n")
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	clearCache()
	clearSystemID()
	t.Cleanup(func() {
		clearCache()
		clearSystemID()
	})
	return func() string {
		b, _ := os.ReadFile(calls)
		return string(b)
	}
}

func clearSystemID() {
	_ = sessioncache.Clear("lvm-systemid")
}

func testVG() *VG {
	return NewVG("data", WithLogger(plog.NewDefaultLogger()))
}

func TestTakeSystemID(t *testing.T) {
	ctx := context.Background()

	t.Run("the group of another node is taken", func(t *testing.T) {
		calls := fakeLVM(t, "n1", "n2")
		id, err := testVG().ForeignSystemID(ctx)
		require.NoError(t, err)
		require.Equal(t, "n1", id)
		pvs, err := testVG().ForeignPVs(ctx)
		require.NoError(t, err)
		require.Len(t, pvs, 2)
		tags, err := testVG().ForeignTags(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"@n1"}, tags)
		require.NoError(t, testVG().CheckTakeSystemID(ctx))
		require.Empty(t, calls(), "a check changes nothing")
		require.NoError(t, testVG().TakeSystemID(ctx))
		require.Equal(t, `--yes|--config|local/extra_system_ids=["n1"]|--systemid|n2|data|`, calls())
	})

	t.Run("a node with no system id is refused it", func(t *testing.T) {
		calls := fakeLVM(t, "n1", "")
		err := testVG().TakeSystemID(ctx)
		require.ErrorIs(t, err, ErrNoSystemID)
		require.ErrorContains(t, err, "belongs to the lvm system id n1")
		require.ErrorContains(t, err, `global/system_id_source="uname"`)
		require.Equal(t, err.Error(), testVG().CheckTakeSystemID(ctx).Error())
		require.Empty(t, calls(), "the id of the group is not removed")
	})

	for name, ids := range map[string][2]string{
		"the group of this node":     {"n2", "n2"},
		"a group of no node":         {"", "n2"},
		"a group and a node of none": {"", ""},
	} {
		t.Run(name+" is left", func(t *testing.T) {
			calls := fakeLVM(t, ids[0], ids[1])
			id, err := testVG().ForeignSystemID(ctx)
			require.NoError(t, err)
			require.Empty(t, id)
			require.NoError(t, testVG().CheckTakeSystemID(ctx))
			require.NoError(t, testVG().TakeSystemID(ctx))
			require.Empty(t, calls())
		})
	}

	t.Run("an id making a lvm configuration is refused", func(t *testing.T) {
		calls := fakeLVM(t, `n1\"] x=[\"`, "n2")
		require.ErrorContains(t, testVG().TakeSystemID(ctx), "invalid lvm system id")
		require.Empty(t, calls())
	})

	t.Run("a lvm knowing no system id has no foreign group", func(t *testing.T) {
		fakeLVM(t, "n1", "n2")
		dir := strings.SplitN(os.Getenv("PATH"), ":", 2)[0]
		require.NoError(t, os.WriteFile(filepath.Join(dir, "vgs"), []byte(`#!/bin/sh
case "$*" in *--foreign*) exit 3;; esac
echo '{"report":[{"vg":[]}]}'
`), 0755))
		id, err := testVG().ForeignSystemID(ctx)
		require.NoError(t, err)
		require.Empty(t, id)
	})
}

func TestParseSystemID(t *testing.T) {
	id, err := parseSystemID("  system ID: n1.acme.com\n")
	require.NoError(t, err)
	require.Equal(t, "n1.acme.com", id)
	id, err = parseSystemID("  system ID: \n")
	require.NoError(t, err)
	require.Empty(t, id)
	_, err = parseSystemID("")
	require.Error(t, err)
}

// A group its devices file hides is looked for by its exact name, in both
// formats of report. A report with no group is the one of a group that is gone.
func TestAHiddenVGIsFoundByItsName(t *testing.T) {
	for name, report := range map[string]string{
		"json": `{"report": [{"vg": [{"vg_name":"root"}, {"vg_name":"data1"}]}]}`,
		"text": "  LVM2_VG_NAME='root'\n  LVM2_VG_NAME='data1'\n",
	} {
		t.Run(name, func(t *testing.T) {
			for vg, expected := range map[string]bool{"data1": true, "data": false} {
				v, err := hasVG([]byte(report), vg)
				require.NoError(t, err)
				require.Equal(t, expected, v, vg)
			}
		})
	}
	v, err := hasVG(nil, "data1")
	require.NoError(t, err)
	require.False(t, v)
}
