//go:build linux

package resdiskdrbd

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/drbd"
)

func lateConn(name, role, cstate, dstate string, oos uint64) drbd.StatusConnection {
	return drbd.StatusConnection{
		Name:            name,
		PeerRole:        role,
		ConnectionState: cstate,
		PeerDevices:     []drbd.StatusConnPeerDevice{{PeerDiskState: dstate, OutOfSync: oos}},
	}
}

func lateStatus(role, disk string, conns ...drbd.StatusConnection) *drbd.Status {
	return &drbd.Status{
		Role:        role,
		Devices:     []drbd.StatusDevice{{DiskState: disk}},
		Connections: conns,
	}
}

func TestLatePeers(t *testing.T) {
	synced := lateConn("n2", "Secondary", "Connected", "UpToDate", 0)
	cut := lateConn("n2", "Unknown", "Connecting", "DUnknown", 0)
	missing := lateConn("n2", "Unknown", "Connecting", "DUnknown", 8212)
	syncing := lateConn("n2", "Secondary", "Connected", "Inconsistent", 100)
	for name, tc := range map[string]struct {
		st   *drbd.Status
		want []string
	}{
		"in sync":                              {lateStatus("Primary", "UpToDate", synced), nil},
		"a primary writes on without its peer": {lateStatus("Primary", "UpToDate", cut), []string{"n2"}},
		"a primary resyncing its peer":         {lateStatus("Primary", "UpToDate", syncing), []string{"n2"}},
		"a secondary cut writes nothing":       {lateStatus("Secondary", "UpToDate", cut), nil},
		"a former primary, its peer cut since": {lateStatus("Secondary", "UpToDate", missing), []string{"n2"}},
	} {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, tc.want, latePeers(*tc.st))
		})
	}
}

func TestNextLate(t *testing.T) {
	now := time.Now()
	since := now.Add(-time.Hour)
	fromN1 := &lateRecord{Since: since, Sources: []string{"n1"}}
	local := &lateRecord{Since: since}

	n1Synced := lateConn("n1", "Secondary", "Connected", "UpToDate", 0)
	n1Cut := lateConn("n1", "Unknown", "Connecting", "DUnknown", 0)
	n3Synced := lateConn("n3", "Secondary", "Connected", "UpToDate", 0)
	n3Primary := lateConn("n3", "Primary", "Connected", "UpToDate", 0)

	for name, tc := range map[string]struct {
		prev    *lateRecord
		st      *drbd.Status
		sources []string
		want    *lateRecord
	}{
		"in sync":                     {nil, lateStatus("Secondary", "UpToDate", n1Synced), nil, nil},
		"the primary died, no delay":  {nil, lateStatus("Secondary", "UpToDate", n1Cut), nil, nil},
		"the primary writes on":       {nil, lateStatus("Secondary", "UpToDate", n1Cut), []string{"n1"}, &lateRecord{now, []string{"n1"}}},
		"still late, since the first": {fromN1, lateStatus("Secondary", "UpToDate", n1Cut), []string{"n1"}, fromN1},
		"late, then the primary died": {fromN1, lateStatus("Secondary", "UpToDate", n1Cut), nil, fromN1},
		"down here, written there":    {nil, nil, []string{"n1"}, &lateRecord{now, []string{"n1"}}},
		"late, then down":             {fromN1, nil, nil, fromN1},
		"local disk not up to date":   {nil, lateStatus("Secondary", "Inconsistent", n1Synced), nil, &lateRecord{Since: now}},
		"resyncing keeps the source":  {fromN1, lateStatus("Secondary", "Inconsistent", n1Synced), nil, fromN1},
		"resynced from the source":    {fromN1, lateStatus("Secondary", "UpToDate", n1Synced), nil, nil},
		"another secondary may be late too": {
			fromN1, lateStatus("Secondary", "UpToDate", n1Cut, n3Synced), nil, fromN1,
		},
		"in sync with the new primary":  {fromN1, lateStatus("Secondary", "UpToDate", n1Cut, n3Primary), nil, nil},
		"the source is not a member":    {fromN1, lateStatus("Secondary", "UpToDate", n3Synced), nil, nil},
		"local disk resynced":           {local, lateStatus("Secondary", "UpToDate", n1Synced), nil, nil},
		"local disk with no peer":       {local, lateStatus("Secondary", "UpToDate", n1Cut), nil, local},
		"promoted, it is the reference": {fromN1, lateStatus("Primary", "UpToDate", n1Cut), nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, tc.want, nextLate(tc.prev, tc.st, tc.sources, now))
		})
	}
}

func TestFindingLate(t *testing.T) {
	p := naming.Path{Namespace: "root", Kind: naming.KindVol, Name: "v"}
	item := func(object, node string, late ...string) api.InstanceItem {
		return api.InstanceItem{
			Meta: api.InstanceMeta{Object: object, Node: node},
			Data: api.Instance{Status: &instance.Status{Resources: instance.ResourceStatuses{
				"disk#2": resource.Status{LatePeers: late},
			}}},
		}
	}
	items := api.InstanceItems{
		item(p.String(), "n1", "n2", "n3"),
		item(p.String(), "n2", "n2"),
		item(p.String(), "n3"),
		item("other", "n4", "n2"),
		{Meta: api.InstanceMeta{Object: p.String(), Node: "n5"}},
	}
	require.Equal(t, []string{"n1"}, findingLate(items, p, "disk#2", "n2"))
	require.Empty(t, findingLate(items, p, "disk#1", "n2"))
}

// A source says the peer late until its own status is read again: drbd here
// already says both in sync.
func TestNotInSync(t *testing.T) {
	st := lateStatus("Secondary", "UpToDate",
		lateConn("n1", "Primary", "Connected", "UpToDate", 0),
		lateConn("n3", "Unknown", "Connecting", "DUnknown", 0))
	require.Equal(t, []string{"n3"}, notInSync(st, []string{"n1", "n3"}))
	require.Equal(t, []string{"n1", "n3"}, notInSync(nil, []string{"n1", "n3"}))
}

func TestLateReasonNeedsASource(t *testing.T) {
	st := lateStatus("Secondary", "UpToDate", lateConn("n1", "Unknown", "Connecting", "DUnknown", 0))
	drv := &T{Res: "r", late: &lateRecord{Since: time.Now(), Sources: []string{"n1"}}}
	require.Empty(t, drv.lateReason(*st), "the source is lost: nothing to resync from")
	drv.lateSources = []string{"n1"}
	require.Contains(t, drv.lateReason(*st), "drbd r misses writes of n1 since ")
}
