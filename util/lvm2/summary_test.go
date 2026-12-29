//go:build linux

package lvm2

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSummaryOf(t *testing.T) {
	l := []LVInfo{
		{LVName: "pool", LVAttr: "twi-aotz--"},
		{LVName: "data", LVAttr: "Vwi---tz--"},
		{LVName: "logs", LVAttr: "Vwi---tz--"},
		{LVName: "data_osync_sync.1_20260102T150405.000000Z.0a0a0a0a", LVAttr: "Vri---tz-k"},
	}
	require.Equal(t, LVSummary{Total: 3, Activated: 1, Inactive: []string{"data", "logs"}}, summaryOf(l, nil), "a snapshot is not to activate")
	require.Equal(t, LVSummary{Total: 2, Activated: 1, Inactive: []string{"logs"}}, summaryOf(l, []string{"data"}))
	require.Equal(t, LVSummary{Total: 1, Activated: 1}, summaryOf(l, []string{"data", "logs"}))
}
