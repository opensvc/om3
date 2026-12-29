//go:build linux

package lvm2

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseThinDelta(t *testing.T) {
	// Read on Ubuntu 24.04, thin-provisioning-tools 0.9.0.
	const s = `<superblock uuid="" time="2" transaction="3" data_block_size="128" nr_data_blocks="0">
  <diff left="2" right="3">
    <same begin="0" length="10"/>
    <different begin="10" length="2"/>
    <same begin="12" length="4"/>
    <left_only begin="16" length="16"/>
    <same begin="32" length="32"/>
    <right_only begin="320" length="16"/>
    <different begin="336" length="1"/>
    <left_only begin="337" length="1"/>
  </diff>
</superblock>
`
	const block = 64 * 1024
	l, err := ParseThinDelta(strings.NewReader(s))
	require.NoError(t, err)
	require.Equal(t, []ThinExtent{
		{Offset: 10 * block, Length: 2 * block},
		{Offset: 16 * block, Length: 16 * block, IsHole: true},
		{Offset: 320 * block, Length: 17 * block},
		{Offset: 337 * block, Length: block, IsHole: true},
	}, l)

	l, err = ParseThinDelta(strings.NewReader(`<superblock data_block_size="128"><diff left="3" right="3"><same begin="0" length="16"/></diff></superblock>`))
	require.NoError(t, err)
	require.Empty(t, l)

	for name, bad := range map[string]string{
		"empty":           "",
		"cut":             s[:strings.Index(s, "</diff>")],
		"cut in a line":   s[:strings.Index(s, "right_only")],
		"no diff":         `<superblock data_block_size="128"></superblock>`,
		"no block size":   `<superblock><diff></diff></superblock>`,
		"no length":       `<superblock data_block_size="128"><diff><different begin="1"/></diff></superblock>`,
		"not a number":    `<superblock data_block_size="128"><diff><different begin="x" length="1"/></diff></superblock>`,
		"zero block size": `<superblock data_block_size="0"><diff></diff></superblock>`,
	} {
		_, err := ParseThinDelta(strings.NewReader(bad))
		require.Error(t, err, name)
	}
}

func TestParseThinDump(t *testing.T) {
	const s = `<superblock uuid="" time="2" transaction="3" flags="0" version="2" data_block_size="128" nr_data_blocks="0">
  <device dev_id="3" mapped_blocks="64" transaction="2" creation_time="2" snap_time="2">
    <range_mapping origin_begin="0" data_begin="0" length="10" time="0"/>
    <range_mapping origin_begin="10" data_begin="64" length="2" time="1"/>
    <single_mapping origin_block="20" data_block="12" time="0"/>
  </device>
</superblock>
`
	const block = 64 * 1024
	l, err := ParseThinDump(strings.NewReader(s))
	require.NoError(t, err)
	require.Equal(t, []ThinExtent{{Offset: 0, Length: 12 * block}, {Offset: 20 * block, Length: block}}, l)

	_, err = ParseThinDump(strings.NewReader(`<superblock data_block_size="128"></superblock>`))
	require.Error(t, err, "the volume is not in the pool")
}

func TestIsMetadataReserved(t *testing.T) {
	got, err := isMetadataReserved("0 204800 thin-pool 3 114/1024 82/1600 37 rw discard_passdown queue_if_no_space - 256 \n")
	require.NoError(t, err)
	require.True(t, got)
	got, err = isMetadataReserved("0 204800 thin-pool 3 114/1024 82/1600 - rw discard_passdown queue_if_no_space - 256 \n")
	require.NoError(t, err)
	require.False(t, got)
	_, err = isMetadataReserved("0 204800 linear")
	require.Error(t, err)
}

func TestParseTextReport(t *testing.T) {
	rows, err := ParseTextReport([]byte("  LVM2_LV_NAME='data' LVM2_THIN_ID='1' LVM2_POOL_LV='tp'\n  LVM2_LV_NAME='tp' LVM2_THIN_ID='' LVM2_POOL_LV=''\n\n"))
	require.NoError(t, err)
	require.Equal(t, []map[string]string{
		{"lv_name": "data", "thin_id": "1", "pool_lv": "tp"},
		{"lv_name": "tp", "thin_id": "", "pool_lv": ""},
	}, rows)
	_, err = ParseTextReport([]byte("  WARNING: something\n"))
	require.Error(t, err)
}
