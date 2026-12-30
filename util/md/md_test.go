package md

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/util/plog"
)

func TestMD(t *testing.T) {
	blbidOutput := `/dev/sdo: UUID="cb312cd6-bb35-4163-37a5-82650d46acbf" UUID_SUB="62a7ebe8-7dde-864e-0c5b-f1f60720ba27" LABEL="qarh9c19n1:c19mdadm.disk.11" TYPE="linux_raid_member"
/dev/md127: UUID="bbb9d530-2d3a-bf14-be50-6cba3debc489" UUID_SUB="e2ea7f57-456e-11bf-3467-87b73d8f63ae" LABEL="qarh9c19n1:c19mdadm.disk.12" TYPE="linux_raid_member"
/dev/mapper/36001405ac42630253a64595b612c878c: UUID="736f5713-9405-42de-de5d-b10c9ac1667f" UUID_SUB="d32c27b1-602e-aeb3-3491-ea3f9cea11c9" LABEL="qarh9c19n1:c19mdadm.disk.10" TYPE="linux_raid_member"
/dev/sdm: UUID="8b003c2d-50fa-2679-d1e9-2fed607e7821" UUID_SUB="f29097b8-cac5-7bde-9fa6-7ae1fcb4e1b8" LABEL="qarh9c19n1:c19mdadm.disk.10" TYPE="linux_raid_member"
/dev/mapper/36001405f26424345db2471786803a34f: UUID="736f5713-9405-42de-de5d-b10c9ac1667f" UUID_SUB="77985356-cbad-a830-e87f-16d89cd68799" LABEL="qarh9c19n1:c19mdadm.disk.10" TYPE="linux_raid_member"
/dev/sdk: UUID="8b003c2d-50fa-2679-d1e9-2fed607e7821" UUID_SUB="74520ba8-ef23-dcdc-88bc-686768caf56a" LABEL="qarh9c19n1:c19mdadm.disk.10" TYPE="linux_raid_member"
/dev/sdq: UUID="cb312cd6-bb35-4163-37a5-82650d46acbf" UUID_SUB="c8de97cf-8fdb-f6ef-ed09-d4fbeeb9a87a" LABEL="qarh9c19n1:c19mdadm.disk.11" TYPE="linux_raid_member"
/dev/sdg: UUID="8b003c2d-50fa-2679-d1e9-2fed607e7821" UUID_SUB="74520ba8-ef23-dcdc-88bc-686768caf56a" LABEL="qarh9c19n1:c19mdadm.disk.10" TYPE="linux_raid_member"
/dev/sdn: UUID="cb312cd6-bb35-4163-37a5-82650d46acbf" UUID_SUB="c8de97cf-8fdb-f6ef-ed09-d4fbeeb9a87a" LABEL="qarh9c19n1:c19mdadm.disk.11" TYPE="linux_raid_member"
/dev/md126: UUID="bbb9d530-2d3a-bf14-be50-6cba3debc489" UUID_SUB="116cc327-ec3d-9626-db48-1fb4dcdf9fed" LABEL="qarh9c19n1:c19mdadm.disk.12" TYPE="linux_raid_member"
/dev/mapper/36001405c07bfde2b6b143129ffbb65b5: UUID="808a2785-6b4e-2147-7eb9-fb04df6b380a" UUID_SUB="5bffef82-b888-3548-c8be-08d4c7e97c67" LABEL="qarh9c19n1:c19mdadm.disk.11" TYPE="linux_raid_member"
/dev/sdl: UUID="cb312cd6-bb35-4163-37a5-82650d46acbf" UUID_SUB="62a7ebe8-7dde-864e-0c5b-f1f60720ba27" LABEL="qarh9c19n1:c19mdadm.disk.11" TYPE="linux_raid_member"
/dev/sdj: UUID="8b003c2d-50fa-2679-d1e9-2fed607e7821" UUID_SUB="f29097b8-cac5-7bde-9fa6-7ae1fcb4e1b8" LABEL="qarh9c19n1:c19mdadm.disk.10" TYPE="linux_raid_member"
/dev/mapper/360014052b1d369de466462cad34e9741: UUID="808a2785-6b4e-2147-7eb9-fb04df6b380a" UUID_SUB="0b512e4a-7126-4891-b881-9e0d6bbdebda" LABEL="qarh9c19n1:c19mdadm.disk.11" TYPE="linux_raid_member"`

	type (
		testCase struct {
			name string
			uuid string

			// expectations
			found bool
			pathL []string
		}
	)

	cases := map[string]testCase{
		"no matching name, no matching uuid": {name: "c19mdadm.disk.a15", uuid: "808a2785:6b4e2147:7eb9fb04:9ac16688",
			found: false},

		"matching name": {name: "c19mdadm.disk.10", uuid: "found from name...",
			found: true,
			pathL: []string{
				"/dev/mapper/36001405ac42630253a64595b612c878c",
				"/dev/mapper/36001405f26424345db2471786803a34f",
				"/dev/sdm", "/dev/sdk", "/dev/sdj", "/dev/sdg"}},

		"matching uuid only": {
			// empty name, can only match by uuid,
			// but empty name for md is not expected
			name: "",
			uuid: "736f5713:940542de:de5db10c:9ac1667f",

			found: true,
			pathL: []string{
				"/dev/mapper/36001405ac42630253a64595b612c878c",
				"/dev/mapper/36001405f26424345db2471786803a34f",
			},
		},

		"matching uuid1 & name1": {name: "c19mdadm.disk.10", uuid: "736f5713:940542de:de5db10c:9ac1667f",
			found: true,
			pathL: []string{
				"/dev/mapper/36001405ac42630253a64595b612c878c",
				"/dev/mapper/36001405f26424345db2471786803a34f",
				"/dev/sdm", "/dev/sdk", "/dev/sdj", "/dev/sdg"}},

		"matching uuid2 & name2": {name: "c19mdadm.disk.11", uuid: "808a2785:6b4e2147:7eb9fb04:df6b380a",
			found: true,
			pathL: []string{
				"/dev/mapper/36001405c07bfde2b6b143129ffbb65b5",
				"/dev/mapper/360014052b1d369de466462cad34e9741",
				"/dev/sdl", "/dev/sdq", "/dev/sdo", "/dev/sdn"}},

		"md on md match": {name: "c19mdadm.disk.12", uuid: "bbb9d530:2d3abf14:be506cba:3debc489",
			found: true,
			pathL: []string{"/dev/md127", "/dev/md126"}},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			res := T{name: tc.name, uuid: tc.uuid}
			t.Logf("checking %s", res)
			found := res.ContainsUUIDOrName(blbidOutput)
			assert.Equalf(t, tc.found, res.ContainsUUIDOrName(blbidOutput), "ContainsUUIDOrName")
			if found {
				devL := res.devsFromBlkidOutput(blbidOutput)
				assert.ElementsMatch(t, tc.pathL, devL, "devsFromBlkidOutput() expected %v, got %v for %s", tc.pathL, devL, res)
			}
		})
	}
}

// An array is grown once it is whole. mdadm grows a degraded one without a
// word, and the space that adds is as unprotected as the array it is added
// to: a raid5 missing a member grows onto members that have no parity for the
// new space and no member to rebuild it from.
func TestSizesIsWhole(t *testing.T) {
	for _, tc := range []struct {
		state string
		whole bool
	}{
		{"clean", true},
		{"active", true},
		{"", true},
		{"clean, degraded", false},
		{"active, degraded", false},
		{"clean, degraded, recovering", false},
		{"active, resyncing", false},
		{"clean, reshaping", false},
		{"clean, FAILED", false},
		{"clean, checking", false},
	} {
		t.Run(tc.state, func(t *testing.T) {
			assert.Equal(t, tc.whole, Sizes{State: tc.state}.IsWhole())
		})
	}
}

// A path of a multipath device is no member of an array: blkid reads it from
// its buffers, which go on holding the superblock zeroed through the multipath
// device. The array of a wiped LUN, reported by its paths only, does not exist.
func TestThePathsOfAMultipathDeviceAreNoMembers(t *testing.T) {
	paths := map[string]bool{"/dev/sdm": true, "/dev/sdk": true}
	prev := isMultipathPath
	isMultipathPath = func(devpath string) bool { return paths[devpath] }
	t.Cleanup(func() { isMultipathPath = prev })

	const uuid = "736f5713-9405-42de-de5d-b10c9ac1667f"
	stale := `/dev/sdm: UUID="` + uuid + `" LABEL="n1:c19mdadm.disk.10" TYPE="linux_raid_member"
/dev/sdk: UUID="` + uuid + `" LABEL="n1:c19mdadm.disk.10" TYPE="linux_raid_member"
`
	res := T{name: "c19mdadm.disk.10", uuid: "736f5713:940542de:de5db10c:9ac1667f"}
	assert.Empty(t, res.members(stale), "the paths alone")

	live := `/dev/mapper/36001405ac42630253a64595b612c878c: UUID="` + uuid + `" LABEL="n1:c19mdadm.disk.10" TYPE="linux_raid_member"
` + stale
	assert.Equal(t, []string{"/dev/mapper/36001405ac42630253a64595b612c878c"}, res.members(live))
}

// A probe answer is the one of a member when its type says so.
func TestARaidMemberIsToldByItsType(t *testing.T) {
	assert.True(t, isRaidMember(`/dev/sdb: UUID="x" TYPE="linux_raid_member" USAGE="raid"`))
	assert.False(t, isRaidMember(`/dev/sdb: UUID="x" TYPE="ext4" USAGE="filesystem"`))
	assert.False(t, isRaidMember(""))
}

// The kernel name of an array is the md device its link by uuid leads to,
// else its link by name, and none when neither does.
func TestKernelName(t *testing.T) {
	root := t.TempDir()
	prev := devRoot
	devRoot = root
	t.Cleanup(func() { devRoot = prev })
	for _, d := range []string{"disk/by-id", "md"} {
		require.NoError(t, os.MkdirAll(filepath.Join(root, d), 0o755))
	}
	for _, f := range []string{"md127", "md126", "sda"} {
		require.NoError(t, os.WriteFile(filepath.Join(root, f), nil, 0o644))
	}
	res := T{name: "svc1.disk.10", uuid: "736f5713:940542de:de5db10c:9ac1667f"}
	assert.Equal(t, "", res.KernelName(), "no link")

	require.NoError(t, os.Symlink("../md126", filepath.Join(root, "md", "svc1.disk.10")))
	assert.Equal(t, "md126", res.KernelName(), "the link by name")

	require.NoError(t, os.Symlink("../../md127", filepath.Join(root, "disk/by-id", "md-uuid-"+res.uuid)))
	assert.Equal(t, "md127", res.KernelName(), "the link by uuid first")

	other := T{name: "svc2.disk.10"}
	require.NoError(t, os.Symlink("../sda", filepath.Join(root, "md", "svc2.disk.10")))
	assert.Equal(t, "", other.KernelName(), "not an md device")

	assert.Equal(t, res.uuid, UUIDOfKernelName("md127"), "the uuid of the array a link by uuid leads to")
	assert.Equal(t, "", UUIDOfKernelName("md126"), "no link by uuid leads to it")
}

// An assembly leaves out a leg whose superblock is older than the one of
// the other legs, not even as faulty: resync adds back the configured legs
// absent from the array, but only those whose superblock says they are a
// leg of this very array. A configured device holding the superblock of
// another array, or none, may be the device of someone else: it is left
// alone, as are the legs in the array and the devices not resolved.
func TestAbsentLegs(t *testing.T) {
	const uuid = "a3787a83:face569a:4529876e:cf84ac40"
	detail := `/dev/md/c26t540.md.disk.10:
           Version : 1.2
        Raid Level : raid1
      Raid Devices : 2
     Total Devices : 1
             State : clean, degraded
              UUID : a3787a83:face569a:4529876e:cf84ac40

    Number   Major   Minor   RaidDevice State
       -       0        0        0      removed
       1     253        5        1      active sync   /dev/dm-5
`
	links := map[string]string{
		"/dev/mapper/lun42": "/dev/dm-9",
		"/dev/mapper/lun43": "/dev/dm-5",
		"/dev/mapper/other": "/dev/dm-10",
		"/dev/mapper/blank": "/dev/dm-11",
		"/dev/dm-5":         "/dev/dm-5",
	}
	resolve := func(p string) (string, error) {
		if r, ok := links[p]; ok {
			return r, nil
		}
		return "", errors.New("no such device")
	}
	arrays := map[string]string{
		"/dev/mapper/lun42": "A3787A83:FACE569A:4529876E:CF84AC40",
		"/dev/mapper/other": "99e6d55c:2d847b20:dde16f43:166e6abc",
	}
	arrayUUIDOf := func(p string) (string, error) {
		if u, ok := arrays[p]; ok {
			return u, nil
		}
		return "", errors.New("no md superblock read")
	}
	configured := []string{"/dev/mapper/lun42", "/dev/mapper/lun43", "/dev/mapper/other", "/dev/mapper/blank", "/dev/mapper/gone"}
	got := absentLegs(detail, configured, uuid, resolve, arrayUUIDOf, plog.NewDefaultLogger())
	assert.Equal(t, []string{"/dev/mapper/lun42"}, got)
	assert.Empty(t, absentLegs(detail, nil, uuid, resolve, arrayUUIDOf, plog.NewDefaultLogger()), "no configured leg, nothing added back")
}

// The array uuid of a superblock is on its "Array UUID" line for a 1.x one,
// apart from its "Device UUID" line, and on its "UUID" line for a 0.90 one,
// followed by the host it is local to.
func TestExaminedArrayUUID(t *testing.T) {
	v12 := `/dev/loop0:
          Magic : a92b4efc
        Version : 1.2
    Feature Map : 0x0
     Array UUID : 5eb84bf3:1c6a1d2e:7f0b9a11:2d3e4f50
           Name : dev2n1:aikidotest
    Device UUID : 0f1e2d3c:4b5a6978:8796a5b4:c3d2e1f0
    Array State : AA ('A' == active, '.' == missing, 'R' == replacing)
`
	v090 := `/dev/loop0:
          Magic : a92b4efc
        Version : 0.90.00
           UUID : 681965c3:5c0f4e1a:9d8b7c6e:5f4e3d2c (local to host dev2n1)
  Creation Time : Wed Dec  9 14:00:00 2026
     Raid Level : raid1
`
	assert.Equal(t, "5eb84bf3:1c6a1d2e:7f0b9a11:2d3e4f50", examinedArrayUUID(v12))
	assert.Equal(t, "681965c3:5c0f4e1a:9d8b7c6e:5f4e3d2c", examinedArrayUUID(v090))
	assert.Empty(t, examinedArrayUUID("mdadm: No md superblock detected on /dev/loop0.\n"))
}

// mdadm not run, as on a canceled action, is not a no of mdadm: manage says
// why, rather than "error -1", and addBack does not try --add-spare after
// such a --re-add.
func TestManageNotRun(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := T{name: "test.disk.10"}.manage(ctx, "--re-add", "/dev/null", nil)
	require.Error(t, err)
	assert.ErrorIs(t, err, errNotRun)
	assert.ErrorIs(t, err, context.Canceled)
	err = T{name: "test.disk.10"}.addBack(ctx, "/dev/null")
	assert.ErrorIs(t, err, errNotRun)
}

// setArray replaces mdadm and blkid by scripts telling the array uuid degraded,
// its leg /dev/dm-4 being state, as faulty, or absent when empty, and its
// superblock of the array legUUID, or not read when empty. The script refuses the
// --re-add when the array has no bitmap, and lists in the file returned the
// commands changing the array.
func setArray(t *testing.T, uuid, state, legUUID string, bitmap bool) (calls string) {
	t.Helper()
	dir := t.TempDir()
	calls = filepath.Join(dir, "calls")
	examine, readd, detail := "exit 1", "exit 1", ""
	if legUUID != "" {
		examine = "echo '     Array UUID : " + legUUID + "'"
	}
	if bitmap {
		readd = "exit 0"
	}
	if uuid != "" {
		detail = "              UUID : " + uuid + "\n"
	}
	if state != "" {
		state = "       0     253        4        -      " + state + "   /dev/dm-4\n"
	}
	script := func(name, body string) string {
		p := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0755))
		return p
	}
	prevMdadm, prevBlkid := mdadm, blkid
	mdadm = script("mdadm", `case "$1" in
--detail)
	cat <<EOF
        Raid Level : raid1
             State : clean, degraded
`+detail+`    Number   Major   Minor   RaidDevice State
       -       0        0        0      removed
       1     253        2        1      active sync   /dev/dm-2
`+state+`EOF
	exit
	;;
--examine)
	`+examine+`
	exit
	;;
esac
echo "$1 $3" >>`+calls+`
case "$1" in
--re-add)
	`+readd+`
	;;
--add-spare)
	echo "mdadm: added $3" >&2
	;;
esac
`)
	blkid = script("blkid", `echo '/dev/dm-2: UUID="7bcae73a-1f84-d1bb-e7a9-df5f63810fe2" LABEL="n1:svc.disk.10" TYPE="linux_raid_member"'`+"\n")
	forgetProbes()
	t.Cleanup(func() {
		mdadm, blkid = prevMdadm, prevBlkid
		forgetProbes()
	})
	return calls
}

// A faulty leg re-added while still in an array with no bitmap comes back in
// sync, without the writes made since it failed. And a leg of another array would
// be overwritten: the uuid of the array tells it, as the configured one may be
// empty.
func TestResyncAddsBackTheLegsOfTheArrayOnly(t *testing.T) {
	const (
		uuid     = "7bcae73a:1f84d1bb:e7a9df5f:63810fe2"
		bareUUID = "7bcae73a1f84d1bbe7a9df5f63810fe2"
		other    = "c0b8de66:2b1752b2:a135da57:b858322a"

		addBack = "--re-add /dev/dm-4\n--add-spare /dev/dm-4\n"
		replace = "--remove /dev/dm-4\n" + addBack
	)
	for name, c := range map[string]struct {
		configured string
		array      string
		state      string
		leg        string
		bitmap     bool
		calls      string
		err        string
	}{
		"faulty":                        {uuid, uuid, "faulty", uuid, false, replace, ""},
		"faulty, bitmap":                {uuid, uuid, "faulty", uuid, true, "--remove /dev/dm-4\n--re-add /dev/dm-4\n", ""},
		"faulty, uuid not configured":   {"", uuid, "faulty", uuid, false, replace, ""},
		"faulty, uuid with no colon":    {bareUUID, uuid, "faulty", uuid, false, replace, ""},
		"faulty, array uuid not told":   {uuid, "", "faulty", uuid, false, replace, ""},
		"faulty, no uuid":               {"", "", "faulty", uuid, false, "", "is not known"},
		"faulty, still lost":            {uuid, uuid, "faulty", "", false, "", "no md superblock read"},
		"faulty, of another array":      {uuid, uuid, "faulty", other, false, "", "not of this one"},
		"faulty, of another, no config": {"", uuid, "faulty", other, false, "", "not of this one"},
		"absent":                        {uuid, uuid, "", uuid, false, addBack, ""},
		"absent, uuid not configured":   {"", uuid, "", uuid, false, addBack, ""},
		"absent, of another, no config": {"", uuid, "", other, false, "", "1 removed legs remain"},
		"another array than configured": {other, uuid, "faulty", other, false, "", "not the configured one"},
	} {
		t.Run(name, func(t *testing.T) {
			calls := setArray(t, c.array, c.state, c.leg, c.bitmap)
			// The absent leg is resolved, so it has to exist.
			leg := "/dev/dm-4"
			if c.state == "" {
				leg = "/dev/null"
			}
			err := New("svc.disk.10", c.configured, WithLogger(plog.NewDefaultLogger())).Resync(context.Background(), []string{leg})
			b, _ := os.ReadFile(calls)
			assert.Equal(t, strings.ReplaceAll(c.calls, "/dev/dm-4", leg), string(b))
			if c.err == "" {
				assert.NoError(t, err)
			} else {
				assert.ErrorContains(t, err, c.err)
			}
		})
	}
}
