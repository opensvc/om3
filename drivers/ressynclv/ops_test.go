//go:build linux

package ressynclv

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/util/lvm2"
)

const kib64 = 64 * 1024

func TestParseLocation(t *testing.T) {
	l, err := parseLocation("data/svc1")
	require.NoError(t, err)
	require.Equal(t, location{vg: "data", lv: "svc1"}, l)
	require.Equal(t, "data/svc1", l.String())
	for _, s := range []string{"", "data", "data/", "/dev/data/svc1", "data/svc1/x", "data/-f", "-f/svc1", "data/a b", "data/a'b", "data/a_osync_sync.1_new"} {
		_, err := parseLocation(s)
		require.Error(t, err, s)
	}
}

func TestRunPrefixIsAName(t *testing.T) {
	o := newTestT(t)
	_, err := parseLocation("vg1/" + o.runPrefix("data"))
	require.ErrorContains(t, err, "names a volume a sync makes")
	require.Equal(t, "data_osync_sync.1_", o.runPrefix("data"))
	require.Regexp(t, `^[a-zA-Z0-9+_.-]+$`, o.runPrefix("data")+newRunName(time.Unix(0, 0), testRunID))
}

// report is what lvs says of a node with the volume, two runs, one of another
// resource, one being received, and a user snapshot.
const report = `
  LVM2_VG_UUID='u1' LVM2_VG_EXTENT_SIZE='4194304' LVM2_LV_NAME='data' LVM2_LV_ATTR='Vwi-aotz--' LVM2_LV_SIZE='67108864' LVM2_LV_TAGS='a,b' LVM2_SEGTYPE='thin' LVM2_POOL_LV='tp' LVM2_THIN_ID='1' LVM2_CHUNK_SIZE='0' LVM2_DISCARDS='' LVM2_ZERO=''
  LVM2_VG_UUID='u1' LVM2_VG_EXTENT_SIZE='4194304' LVM2_LV_NAME='data_osync_sync.1_20260102T150405.000000Z.0a0a0a0a' LVM2_LV_ATTR='Vri---tz-k' LVM2_LV_SIZE='67108864' LVM2_LV_TAGS='' LVM2_SEGTYPE='thin' LVM2_POOL_LV='tp' LVM2_THIN_ID='9' LVM2_CHUNK_SIZE='0' LVM2_DISCARDS='' LVM2_ZERO=''
  LVM2_VG_UUID='u1' LVM2_VG_EXTENT_SIZE='4194304' LVM2_LV_NAME='data_osync_sync.1_20260102T160405.000000Z.0a0a0a0a' LVM2_LV_ATTR='Vri---tz-k' LVM2_LV_SIZE='67108864' LVM2_LV_TAGS='' LVM2_SEGTYPE='thin' LVM2_POOL_LV='tp' LVM2_THIN_ID='4' LVM2_CHUNK_SIZE='0' LVM2_DISCARDS='' LVM2_ZERO=''
  LVM2_VG_UUID='u1' LVM2_VG_EXTENT_SIZE='4194304' LVM2_LV_NAME='data_osync_sync.2_20260102T160405.000000Z.0a0a0a0a' LVM2_LV_ATTR='Vri---tz-k' LVM2_LV_SIZE='67108864' LVM2_LV_TAGS='' LVM2_SEGTYPE='thin' LVM2_POOL_LV='tp' LVM2_THIN_ID='5' LVM2_CHUNK_SIZE='0' LVM2_DISCARDS='' LVM2_ZERO=''
  LVM2_VG_UUID='u1' LVM2_VG_EXTENT_SIZE='4194304' LVM2_LV_NAME='data_osync_sync.1_new' LVM2_LV_ATTR='Vwi-a-tz-k' LVM2_LV_SIZE='67108864' LVM2_LV_TAGS='' LVM2_SEGTYPE='thin' LVM2_POOL_LV='tp' LVM2_THIN_ID='10' LVM2_CHUNK_SIZE='0' LVM2_DISCARDS='' LVM2_ZERO=''
  LVM2_VG_UUID='u1' LVM2_VG_EXTENT_SIZE='4194304' LVM2_LV_NAME='data_osync_sync.1_mine' LVM2_LV_ATTR='Vri---tz-k' LVM2_LV_SIZE='67108864' LVM2_LV_TAGS='' LVM2_SEGTYPE='thin' LVM2_POOL_LV='tp' LVM2_THIN_ID='11' LVM2_CHUNK_SIZE='0' LVM2_DISCARDS='' LVM2_ZERO=''
  LVM2_VG_UUID='u1' LVM2_VG_EXTENT_SIZE='4194304' LVM2_LV_NAME='tp' LVM2_LV_ATTR='twi-aotz--' LVM2_LV_SIZE='104857600' LVM2_LV_TAGS='' LVM2_SEGTYPE='thin-pool' LVM2_POOL_LV='' LVM2_THIN_ID='' LVM2_CHUNK_SIZE='65536' LVM2_DISCARDS='passdown' LVM2_ZERO='zero'
  LVM2_VG_UUID='u1' LVM2_VG_EXTENT_SIZE='4194304' LVM2_LV_NAME='thick' LVM2_LV_ATTR='-wi-a-----' LVM2_LV_SIZE='4194304' LVM2_LV_TAGS='' LVM2_SEGTYPE='linear' LVM2_POOL_LV='' LVM2_THIN_ID='' LVM2_CHUNK_SIZE='0' LVM2_DISCARDS='' LVM2_ZERO=''
`

func testVolumes(t *testing.T) volumes {
	m, err := parseVolumes([]byte(report))
	require.NoError(t, err)
	return m
}

func TestParseVolumes(t *testing.T) {
	m := testVolumes(t)
	require.Len(t, m, 8)
	head, err := m.thin(location{vg: "vg1", lv: "data"})
	require.NoError(t, err)
	require.True(t, head.isOpen() && head.isActive() && !head.isReadOnly())
	require.Equal(t, []string{"a", "b"}, head.tags)
	require.Equal(t, int64(65536), m["tp"].chunk)
	require.True(t, m["tp"].isZeroed)
	_, err = m.thin(location{vg: "vg1", lv: "thick"})
	require.ErrorContains(t, err, "vg1/thick is a linear volume, not a thin one")
	_, err = m.thin(location{vg: "vg1", lv: "none"})
	require.ErrorContains(t, err, "no volume vg1/none")
	_, err = parseVolumes([]byte("LVM2_LV_NAME='x' LVM2_LV_SIZE=''"))
	require.Error(t, err)
}

func TestRunsOf(t *testing.T) {
	require.Equal(t, []run{
		{Name: "20260102T160405.000000Z.0a0a0a0a", ThinID: 4},
		{Name: "20260102T150405.000000Z.0a0a0a0a", ThinID: 9},
	}, runsOf(testVolumes(t), "data_osync_sync.1_"), "by their creation on the node, whatever the clock naming them")
}

func TestDeletedVolumes(t *testing.T) {
	m := testVolumes(t)
	require.Equal(t, []string{"data_osync_sync.1_20260102T150405.000000Z.0a0a0a0a", "data_osync_sync.1_new"},
		deletedVolumes(m, "data_osync_sync.1_", []string{"20260102T160405.000000Z.0a0a0a0a"}))
	require.Equal(t, []string{"data_osync_sync.1_20260102T150405.000000Z.0a0a0a0a", "data_osync_sync.1_20260102T160405.000000Z.0a0a0a0a", "data_osync_sync.1_new"},
		deletedVolumes(m, "data_osync_sync.1_", nil), "neither the volume, nor the ones of a user or of another resource")
}

func TestPlanTransfer(t *testing.T) {
	size := int64(10*kib64 + 4096)
	extents := []lvm2.ThinExtent{
		{Offset: 0, Length: 2 * kib64},
		{Offset: 4 * kib64, Length: 4 * kib64, IsHole: true},
		{Offset: 9 * kib64, Length: 2 * kib64, IsHole: true},
		{Offset: 10 * kib64, Length: 4 * kib64},
		{Offset: 20 * kib64, Length: kib64},
	}
	p := planTransfer(extents, size, volume{chunk: kib64, discards: "passdown"})
	require.Equal(t, []lvm2.ThinExtent{{Offset: 4 * kib64, Length: 4 * kib64, IsHole: true}}, p.discards)
	require.Equal(t, []lvm2.ThinExtent{
		{Offset: 0, Length: 2 * kib64},
		{Offset: 9 * kib64, Length: kib64 + 4096, IsHole: true},
		{Offset: 10 * kib64, Length: 4096},
	}, p.writes, "cut at the size, a hole of a part of a block written")
	require.Equal(t, int64(2*kib64+4096), p.dataSize())

	require.Empty(t, planTransfer(extents, size, volume{chunk: 8 * kib64, discards: "passdown"}).discards, "larger blocks than the hole")
	require.Empty(t, planTransfer(extents, size, volume{chunk: kib64, discards: "ignore"}).discards, "a pool that discards nothing")
}

func TestReceivingPool(t *testing.T) {
	dst := location{vg: "vg1", lv: "data"}
	prefix := "data_osync_sync.1_"
	srcVolumes := testVolumes(t)
	from := srcVolumes[prefix+"20260102T150405.000000Z.0a0a0a0a"]
	peer := func(edit func(volumes)) volumes {
		m := testVolumes(t)
		for name, v := range m {
			v.vgUUID = "u2"
			if name == "data" {
				v.attr = "Vwi---tz--"
			}
			m[name] = v
		}
		if edit != nil {
			edit(m)
		}
		return m
	}
	pool, err := receivingPool(srcVolumes, peer(nil), dst, prefix, from)
	require.NoError(t, err)
	require.Equal(t, "tp", pool.name)

	_, err = receivingPool(srcVolumes, peer(func(m volumes) {
		v := m["data"]
		v.attr = "Vwi-aotz--"
		m["data"] = v
	}), dst, prefix, from)
	require.ErrorContains(t, err, "is in use", "refused before the transfer")

	pool, err = receivingPool(srcVolumes, peer(func(m volumes) { delete(m, "data") }), dst, prefix, from)
	require.NoError(t, err, "the volume is lost, not the runs")
	require.Equal(t, "tp", pool.name)

	_, err = receivingPool(srcVolumes, volumes{"tp": pool}, dst, prefix, from)
	require.ErrorContains(t, err, "provision the thin volume")

	_, err = receivingPool(srcVolumes, peer(func(m volumes) { m["data"] = m["thick"] }), dst, prefix, from)
	require.ErrorContains(t, err, "is a linear volume")

	notZeroed := func(chunk int64) func(volumes) {
		return func(m volumes) {
			v := m["tp"]
			v.isZeroed, v.chunk = false, chunk
			m["tp"] = v
		}
	}
	_, err = receivingPool(srcVolumes, peer(notZeroed(2*kib64)), dst, prefix, from)
	require.ErrorContains(t, err, "does not zero its new blocks")
	_, err = receivingPool(srcVolumes, peer(notZeroed(kib64)), dst, prefix, from)
	require.NoError(t, err, "a block sent fills the ones of the peer")
}

// A peer of the volume group of the source lists the volumes of the source.
func TestSharedGroupError(t *testing.T) {
	src, peer := testVolumes(t), testVolumes(t)
	for _, lv := range []string{"data", "other"} {
		require.ErrorContains(t, sharedGroupError(src, peer, location{vg: "vg1", lv: lv}), "is the one of the source")
	}
	for name, v := range peer {
		v.vgUUID = "u2"
		peer[name] = v
	}
	require.NoError(t, sharedGroupError(src, peer, location{vg: "vg1", lv: "data"}))
	require.NoError(t, sharedGroupError(volumes{}, volumes{}, location{vg: "vg1", lv: "data"}))
}

func TestInstallScript(t *testing.T) {
	l := location{vg: "vg1", lv: "data"}
	prefix := "data_osync_sync.1_"
	r := run{Name: "20260102T160405.000000Z.0a0a0a0a"}

	m := testVolumes(t)
	_, err := installScript(m, l, prefix, r)
	require.ErrorContains(t, err, "vg1/data is in use")

	setAttr := func(attr string) {
		v := m["data"]
		v.attr = attr
		m["data"] = v
	}
	setAttr("Vwi-a-tz--")
	s, err := installScript(m, l, prefix, r)
	require.NoError(t, err)
	require.Contains(t, s, "'--addtag' 'a' '--addtag' 'b'")
	require.Contains(t, s, "'lvchange' '-ay' 'vg1/data'", "active before, active after")
	require.True(t, strings.HasSuffix(s, "'lvremove' '-f' 'vg1/data_osync_sync.1_old'"), "removed last")

	setAttr("Vwi---tz--")
	s, err = installScript(m, l, prefix, r)
	require.NoError(t, err)
	require.NotContains(t, s, "'-ay'")

	left := m["data"]
	delete(m, "data")
	s, err = installScript(m, l, prefix, r)
	require.NoError(t, err)
	require.True(t, strings.HasSuffix(s, "'lvrename' 'vg1' 'data_osync_sync.1_head' 'data'"))

	// An install cut between its two renames.
	m[prefix+oldHeadName] = left
	s, err = installScript(m, l, prefix, r)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(s, "set -e\n'lvrename' 'vg1' 'data_osync_sync.1_old' 'data'\n'lvcreate'"), "back before the copy is made: %s", s)
	require.Contains(t, s, "'--addtag' 'a' '--addtag' 'b'", "with its tags")
	require.Equal(t, 1, strings.Count(s, "lvremove"))
	require.True(t, strings.HasSuffix(s, "'lvremove' '-f' 'vg1/data_osync_sync.1_old'"), "removed last")

	m["data"] = left
	s, err = installScript(m, l, prefix, r)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(s, "set -e\n'lvremove' '-f' 'vg1/data_osync_sync.1_old'"), "one an install cut later left")

	m["data"] = m["thick"]
	_, err = installScript(m, l, prefix, r)
	require.ErrorContains(t, err, "is a linear volume")
}

func TestStageScript(t *testing.T) {
	l := location{vg: "vg1", lv: "data"}
	prefix := "data_osync_sync.1_"
	base := &run{Name: "20260102T160405.000000Z.0a0a0a0a"}
	m := testVolumes(t)
	s := stageScript(m, l, prefix, m["tp"], base, 67108864)
	require.Contains(t, s, "'lvremove' '-f' 'vg1/data_osync_sync.1_new'", "what a sync cut left")
	require.NotContains(t, s, "lvextend")
	require.NotContains(t, s, "lvreduce")
	require.Contains(t, stageScript(m, l, prefix, m["tp"], base, 71303168), "'lvextend' '-L' '71303168b'", "the source was resized")
	require.Contains(t, stageScript(m, l, prefix, m["tp"], base, 33554432), "'lvreduce' '-f' '-L' '33554432b'", "the source was reduced")
	tp := m["tp"]
	tp.extent = 33554432
	s = stageScript(m, l, prefix, tp, base, 37748736)
	require.NotContains(t, s, "lvreduce", "the size of the copy in the larger extents of the peer")
	require.NotContains(t, s, "lvextend")
	delete(m, prefix+stagedRunName)
	s = stageScript(m, l, prefix, m["tp"], nil, 67108864)
	require.NotContains(t, s, "lvremove")
	require.Contains(t, s, "'-V' '67108864b'")
}

func TestCopyExtents(t *testing.T) {
	dir := t.TempDir()
	data := bytes.Repeat([]byte("0123456789abcdef"), (transferSize+kib64)/16)
	src := bytes.NewReader(data)
	dst, err := os.Create(dir + "/dst")
	require.NoError(t, err)
	defer dst.Close()
	_, err = dst.Write(bytes.Repeat([]byte("x"), len(data)))
	require.NoError(t, err)
	extents := []lvm2.ThinExtent{{Offset: 4096, Length: 4096, IsHole: true}, {Offset: 8192, Length: int64(len(data)) - 8192}}
	n, err := copyExtents(context.Background(), dst, src, extents)
	require.NoError(t, err)
	require.Equal(t, int64(len(data)-8192), n)
	got, err := os.ReadFile(dir + "/dst")
	require.NoError(t, err)
	require.True(t, bytes.Equal(bytes.Repeat([]byte("x"), 4096), got[:4096]), "not sent")
	require.True(t, bytes.Equal(make([]byte, 4096), got[4096:8192]), "a hole")
	require.True(t, bytes.Equal(data[8192:], got[8192:]), "the data, in several writes")

	_, err = copyExtents(context.Background(), dst, src, []lvm2.ThinExtent{{Offset: int64(len(data)) - 10, Length: 20}})
	require.ErrorIs(t, err, io.ErrUnexpectedEOF, "a short read is not sent")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = copyExtents(ctx, dst, src, extents)
	require.ErrorIs(t, err, context.Canceled)
}

// TestParseVolumesReadsBinaryValuesAsNumbers pins that a pool not zeroing its
// blocks is read as such whatever binary_values_as_numeric says in lvm.conf.
func TestParseVolumesReadsBinaryValuesAsNumbers(t *testing.T) {
	for value, want := range map[string]bool{"zero": true, "1": true, "": false, "0": false, "-1": false} {
		m, err := parseVolumes([]byte(strings.Replace(report, "LVM2_ZERO='zero'", "LVM2_ZERO='"+value+"'", 1)))
		require.NoError(t, err)
		require.Equal(t, want, m["tp"].isZeroed, "zero=%q", value)
	}
}

func TestHasExternalOrigin(t *testing.T) {
	require.False(t, hasExternalOrigin("0 131072 thin 252:34 2\n"))
	require.True(t, hasExternalOrigin("0 65536 thin 252:34 4 252:38\n"))
	require.False(t, hasExternalOrigin("0 65536 thin 252:34 4\n65536 65536 thin 252:34 5\n"), "the segments are told apart")
	require.True(t, hasExternalOrigin("0 65536 thin 252:34 4\n65536 65536 thin 252:34 5 252:38\n"))
	require.False(t, hasExternalOrigin("0 65536 striped 2 128 8:0 0 8:16 0\n"))
}

// TestReplaceTail pins that what a peer has past the end of its base is not told
// from the changes: a volume reduced then extended has its former blocks there,
// the same as in the base, which the copy of the peer does not have.
func TestReplaceTail(t *testing.T) {
	changes := []lvm2.ThinExtent{
		{Offset: 0, Length: kib64},
		{Offset: 3 * kib64, Length: 3 * kib64},
		{Offset: 9 * kib64, Length: kib64, IsHole: true},
	}
	mapped := []lvm2.ThinExtent{
		{Offset: 0, Length: 5 * kib64},
		{Offset: 6 * kib64, Length: kib64},
		{Offset: 9 * kib64, Length: 9 * kib64},
	}
	require.Equal(t, []lvm2.ThinExtent{
		{Offset: 0, Length: kib64},
		{Offset: 3 * kib64, Length: kib64},
		{Offset: 4 * kib64, Length: kib64},
		{Offset: 5 * kib64, Length: kib64, IsHole: true},
		{Offset: 6 * kib64, Length: kib64},
		{Offset: 7 * kib64, Length: 2 * kib64, IsHole: true},
		{Offset: 9 * kib64, Length: 3 * kib64},
	}, replaceTail(changes, mapped, 4*kib64, 12*kib64))
	require.Equal(t, []lvm2.ThinExtent{{Offset: 0, Length: 2 * kib64, IsHole: true}}, replaceTail(nil, nil, 0, 2*kib64))
}

// TestStageScriptReducesOnce pins that the reduction is retried with no --fs by a
// lvm not knowing the option only, another failure being the one of the sync.
func TestStageScriptReducesOnce(t *testing.T) {
	m := testVolumes(t)
	s := stageScript(m, location{vg: "vg1", lv: "data"}, "data_osync_sync.1_", m["tp"], &run{Name: "20260102T160405.000000Z.0a0a0a0a"}, 33554432)
	for rc, want := range map[int]string{0: "1", 3: "2", 5: "1"} {
		dir := t.TempDir()
		log := dir + "/log"
		// Every other lvm command succeeds, and lvreduce exits with rc when
		// it is given --fs.
		stub := "lvreduce() { echo x >>" + log + "; case \"$*\" in *--fs*) return " + strconv.Itoa(rc) + ";; esac; }\n" +
			"lvremove() { :; }; lvcreate() { :; }; lvextend() { :; }; lvchange() { echo activated >>" + log + ".after; }\n"
		err := exec.Command("/bin/sh", "-c", stub+s).Run()
		b, readErr := os.ReadFile(log)
		require.NoError(t, readErr)
		require.Equal(t, want, strconv.Itoa(strings.Count(string(b), "x")), "exit code %d", rc)
		_, statErr := os.Stat(log + ".after")
		if rc == 5 {
			require.Error(t, err)
			require.Error(t, statErr, "stopped at the failure")
		} else {
			require.NoError(t, err)
			require.NoError(t, statErr)
		}
	}
}

func TestRoundUp(t *testing.T) {
	v := volume{extent: 32}
	for size, want := range map[int64]int64{1: 32, 32: 32, 33: 64, 64: 64} {
		require.Equal(t, want, v.roundUp(size))
	}
}
