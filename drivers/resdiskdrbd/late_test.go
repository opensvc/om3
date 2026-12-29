//go:build linux

package resdiskdrbd

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/actioncontext"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/drbd"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/plog"
)

func lateConn(name, role, cstate, dstate string, oos uint64) drbd.StatusConnection {
	return drbd.StatusConnection{
		Name:            name,
		PeerRole:        role,
		ConnectionState: cstate,
		PeerDevices:     []drbd.StatusConnPeerDevice{{PeerDiskState: dstate, OutOfSync: oos, Ahead: drbd.AheadYes}},
	}
}

// aheadConn is a connection to a peer not in sync, for which this node counts
// data out of sync, with what the data generations say of it.
func aheadConn(name string, ahead drbd.Ahead) drbd.StatusConnection {
	c := lateConn(name, "Unknown", "Connecting", "DUnknown", 8192)
	c.PeerDevices[0].Ahead = ahead
	return c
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
		"in sync":                               {lateStatus("Primary", "UpToDate", synced), []string{}},
		"a primary writes on without its peer":  {lateStatus("Primary", "UpToDate", cut), []string{"n2"}},
		"a primary resyncing its peer":          {lateStatus("Primary", "UpToDate", syncing), []string{"n2"}},
		"a secondary cut writes nothing":        {lateStatus("Secondary", "UpToDate", cut), []string{}},
		"resynced from another, it misses none": {lateStatus("Secondary", "UpToDate", aheadConn("n2", drbd.AheadNo)), []string{}},
		"its generations not read":              {lateStatus("Secondary", "UpToDate", missing, aheadConn("n3", drbd.AheadUnknown)), []string{"n2", "n3"}},
		"a primary needs no generations":        {lateStatus("Primary", "UpToDate", aheadConn("n2", drbd.AheadUnknown)), []string{"n2"}},
		"a role not known":                      {lateStatus("Unknown", "UpToDate", missing), nil},
		"a former primary, its peer cut since":  {lateStatus("Secondary", "UpToDate", missing), []string{"n2"}},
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
	n3Cut := lateConn("n3", "Unknown", "Connecting", "DUnknown", 0)
	n1Primary := lateConn("n1", "Primary", "Connected", "UpToDate", 0)
	fromN3 := &lateRecord{Since: since, Sources: []string{"n3"}}
	fromBoth := &lateRecord{Since: since, Sources: []string{"n1", "n3"}}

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
		"in sync with the new primary":    {fromN1, lateStatus("Secondary", "UpToDate", n1Cut, n3Primary), nil, nil},
		"the source is not a member":      {fromN1, lateStatus("Secondary", "UpToDate", n3Synced), nil, nil},
		"local disk resynced":             {local, lateStatus("Secondary", "UpToDate", n1Synced), nil, nil},
		"local disk with no peer":         {local, lateStatus("Secondary", "UpToDate", n1Cut), nil, local},
		"a source not saying is kept":     {fromN3, lateStatus("Secondary", "UpToDate", n1Cut, n3Cut), []string{"n1"}, fromBoth},
		"the same, down here":             {fromN3, nil, []string{"n1"}, fromBoth},
		"resyncing from one of them":      {fromBoth, lateStatus("Secondary", "Inconsistent", n1Synced, n3Cut), []string{"n1"}, fromBoth},
		"resynced from one of them":       {fromBoth, lateStatus("Secondary", "UpToDate", n1Synced, n3Cut), nil, fromN3},
		"resynced from the primary":       {fromBoth, lateStatus("Secondary", "UpToDate", n1Primary, n3Cut), nil, nil},
		"resynced from them all":          {fromBoth, lateStatus("Secondary", "UpToDate", n1Synced, n3Synced), nil, nil},
		"one resynced, one not a member":  {fromBoth, lateStatus("Secondary", "UpToDate", n1Synced), nil, nil},
		"one synced, the other says late": {fromBoth, lateStatus("Secondary", "UpToDate", n1Synced, n3Cut), []string{"n3"}, fromN3},
		"promoted, it is the reference":   {fromN1, lateStatus("Primary", "UpToDate", n1Cut), nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, tc.want, nextLate(tc.prev, tc.st, tc.sources, false, now))
		})
	}
}

// The writes of the nodes removed from the object are gone with them, once no
// other is left to have them. No connection does not say so: a down the kernel
// refused leaves none, and the disk up to date.
func TestNextLateAlone(t *testing.T) {
	now := time.Now()
	fromN1 := &lateRecord{Since: now.Add(-time.Hour), Sources: []string{"n1"}}
	local := &lateRecord{Since: now.Add(-time.Hour)}
	noConn := lateStatus("Secondary", "UpToDate")
	for name, tc := range map[string]struct {
		prev    *lateRecord
		st      *drbd.Status
		isAlone bool
		want    *lateRecord
	}{
		"alone":                             {fromN1, noConn, true, nil},
		"alone, down":                       {fromN1, nil, true, nil},
		"alone, its own disk was late":      {local, noConn, true, local},
		"alone, its own disk is late":       {fromN1, lateStatus("Secondary", "Inconsistent"), true, fromN1},
		"other nodes, a down refused":       {fromN1, noConn, false, fromN1},
		"the source removed, the other cut": {fromN1, lateStatus("Secondary", "UpToDate", lateConn("n3", "Unknown", "Connecting", "DUnknown", 0)), false, fromN1},
	} {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, tc.want, nextLate(tc.prev, tc.st, nil, tc.isAlone, now))
		})
	}
}

// A live move waits for the peer to hold the writes of this node, whatever the
// statuses of the daemons say, and gives up on a peer that will not.
func TestAMoveWaitsForThePeerToHoldTheWrites(t *testing.T) {
	origTimeout, origInterval := waitConnectedTimeout, waitUpToDateInterval
	t.Cleanup(func() { waitConnectedTimeout, waitUpToDateInterval = origTimeout, origInterval })
	waitConnectedTimeout, waitUpToDateInterval = 30*time.Millisecond, 5*time.Millisecond

	from := func(conns ...drbd.StatusConnection) *drbd.Status { return lateStatus("Primary", "UpToDate", conns...) }
	conn := func(cstate, rstate, dstate string) drbd.StatusConnection {
		c := lateConn("n2", "Secondary", cstate, dstate, 0)
		c.PeerDevices[0].ReplicationState = rstate
		return c
	}
	synced := from(conn("Connected", "Established", "UpToDate"))
	cut := from(conn("Connecting", "Off", "DUnknown"))
	syncing := from(conn("Connected", "SyncSource", "Inconsistent"))
	verified := conn("Connected", "Established", "UpToDate")
	verified.PeerDevices[0].OutOfSync = 1024
	verifying := conn("Connected", "VerifyS", "UpToDate")
	verifying.PeerDevices[0].OutOfSync = 1024
	otherVerified := lateConn("n3", "Secondary", "Connected", "UpToDate", 1024)
	long := []*drbd.Status{cut}
	for range 20 {
		long = append(long, syncing)
	}
	for name, tc := range map[string]struct {
		statuses []*drbd.Status
		wantErr  string
	}{
		"in sync":                             {statuses: []*drbd.Status{synced}},
		"cut":                                 {statuses: []*drbd.Status{cut}, wantErr: "no resync began"},
		"cut, then in sync":                   {statuses: []*drbd.Status{cut, cut, synced}},
		"a resync longer than the connection": {statuses: slices.Concat(long, []*drbd.Status{synced})},
		"a resync cut":                        {statuses: slices.Concat(long, []*drbd.Status{cut}), wantErr: "no resync began"},
		"a split brain":                       {statuses: []*drbd.Status{from(conn("StandAlone", "Off", "DUnknown"))}, wantErr: "not connected"},
		"the peer diskless":                   {statuses: []*drbd.Status{from(conn("Connected", "Established", "Diskless"))}, wantErr: "no resync began"},
		"blocks a verify found":               {statuses: []*drbd.Status{from(verified)}, wantErr: "differs from the one of this node by 1024 KiB"},
		"a verify runs":                       {statuses: []*drbd.Status{from(verifying), from(verified)}, wantErr: "run drbdadm disconnect r:n2, then drbdadm connect r:n2"},
		"verified, then resynced":             {statuses: []*drbd.Status{from(verified), cut, syncing, synced}},
		"a verify of another peer":            {statuses: []*drbd.Status{from(conn("Connected", "Established", "UpToDate"), otherVerified)}},
		"another peer in sync":                {statuses: []*drbd.Status{from(lateConn("n3", "Secondary", "Connected", "UpToDate", 0))}, wantErr: "not connected"},
	} {
		t.Run(name, func(t *testing.T) {
			drv := &T{Res: "r"}
			require.NoError(t, drv.SetRID("disk#1"))
			drv.SetObject(lateObject{varDir: t.TempDir()})
			err := drv.waitPeerInSync(context.Background(), &startDRBD{statuses: tc.statuses}, "n2")
			if tc.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.wantErr)
			}
		})
	}

	t.Run("the move out of time", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		drv := &T{Res: "r"}
		require.NoError(t, drv.SetRID("disk#1"))
		drv.SetObject(lateObject{varDir: t.TempDir()})
		err := drv.waitPeerInSync(ctx, &startDRBD{statuses: []*drbd.Status{syncing}}, "n2")
		require.ErrorIs(t, err, context.DeadlineExceeded)
	})
}

// The late record of nodes removed since does not block the last one.
func TestTheLastNodeStarts(t *testing.T) {
	orig := askPeers
	t.Cleanup(func() { askPeers = orig })
	askPeers = func(context.Context, naming.Path, string, string) (peerSayings, error) {
		return peerSayings{}, &net.OpError{Op: "dial", Net: "unix", Err: syscall.ECONNREFUSED}
	}
	drv := &T{Res: "r", Nodes: []string{hostname.Hostname()}}
	require.NoError(t, drv.SetRID("disk#1"))
	drv.SetObject(lateObject{varDir: t.TempDir()})
	require.NoError(t, drv.saveLate(&lateRecord{Since: time.Now(), Sources: []string{"n1"}}))
	require.NoError(t, drv.waitNotLate(context.Background(), &startDRBD{statuses: []*drbd.Status{lateStatus("Secondary", "UpToDate")}}))
}

func TestPeerSayings(t *testing.T) {
	p := naming.Path{Namespace: "root", Kind: naming.KindVol, Name: "v"}
	none := []string{}
	item := func(object, node string, s status.T, late []string) api.InstanceItem {
		return api.InstanceItem{
			Meta: api.InstanceMeta{Object: object, Node: node},
			Data: api.Instance{Status: &instance.Status{Resources: instance.ResourceStatuses{
				"disk#2": resource.Status{Status: s, LatePeers: late},
			}}},
		}
	}
	items := api.InstanceItems{
		item(p.String(), "n1", status.Up, []string{"n2", "n3"}),
		item(p.String(), "n2", status.Standby, []string{"n2"}),
		item(p.String(), "n3", status.Standby, none),
		item(p.String(), "n4", status.Warn, none),
		item(p.String(), "n5", status.Down, none),
		item("other", "n6", status.Up, []string{"n2"}),
		// A node says only with the list it read, whatever its status.
		item(p.String(), "s1", status.Up, nil),
		item(p.String(), "s2", status.Standby, nil),
		item(p.String(), "s3", status.Warn, nil),
		item(p.String(), "s4", status.Down, nil),
		item(p.String(), "s5", status.NotApplicable, nil),
		item(p.String(), "s6", status.Undef, nil),
		{Meta: api.InstanceMeta{Object: p.String(), Node: "s7"}},
	}
	silent := []string{"s1", "s2", "s3", "s4", "s5", "s6", "s7"}
	require.Equal(t, peerSayings{late: []string{"n1"}, silent: silent}, newPeerSayings(items, p, "disk#2", "n2"))
	require.Equal(t, peerSayings{silent: append([]string{"n1", "n3", "n4", "n5"}, silent...)}, newPeerSayings(items, p, "disk#1", "n2"), "a resource they do not have")

	// The list goes through json: none late is not the same as not said.
	b, err := json.Marshal(items)
	require.NoError(t, err)
	var decoded api.InstanceItems
	require.NoError(t, json.Unmarshal(b, &decoded))
	require.Equal(t, newPeerSayings(items, p, "disk#2", "n2"), newPeerSayings(decoded, p, "disk#2", "n2"))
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

// lateObject is the object of a drbd keeping its late record in varDir.
type lateObject struct {
	resource.ObjectDriver
	varDir string
}

func (o lateObject) Log() *plog.Logger { return plog.NewDefaultLogger() }
func (o lateObject) VarDir() string    { return o.varDir }

// startDRBD is a drbd defined and connecting, whose status is the next of
// statuses each time it is read, the last one repeated.
type startDRBD struct {
	DRBDDriver
	statuses []*drbd.Status
}

func (f *startDRBD) Status(context.Context) (drbd.Status, error) {
	st := *f.statuses[0]
	if len(f.statuses) > 1 {
		f.statuses = f.statuses[1:]
	}
	return st, nil
}

// A start does not promote a replica a peer there says late, but once in sync,
// and does when the node having the writes is lost.
func TestAStartWaitsForTheWritesTheReplicaMisses(t *testing.T) {
	synced := lateStatus("Secondary", "UpToDate", lateConn("n1", "Secondary", "Connected", "UpToDate", 0))
	cut := lateStatus("Secondary", "UpToDate", lateConn("n1", "Unknown", "Connecting", "DUnknown", 0))
	syncing := lateStatus("Secondary", "Inconsistent", lateConn("n1", "Secondary", "Connected", "UpToDate", 10))
	diverged := lateStatus("Secondary", "UpToDate", lateConn("n1", "Unknown", "StandAlone", "DUnknown", 10))
	n1Says := func() (peerSayings, error) { return peerSayings{late: []string{"n1"}}, nil }
	n1Silent := func() (peerSayings, error) { return peerSayings{silent: []string{"n1"}}, nil }
	nobody := func() (peerSayings, error) { return peerSayings{}, nil }
	noDaemon := func() (peerSayings, error) {
		return peerSayings{}, &net.OpError{Op: "dial", Net: "unix", Err: syscall.ECONNREFUSED}
	}
	noAnswer := func() (peerSayings, error) { return peerSayings{}, context.DeadlineExceeded }
	answers := func(l ...func() (peerSayings, error)) func() (peerSayings, error) {
		return func() (peerSayings, error) {
			f := l[0]
			if len(l) > 1 {
				l = l[1:]
			}
			return f()
		}
	}
	alone := lateStatus("Secondary", "UpToDate")
	fromN1 := &lateRecord{Since: time.Now(), Sources: []string{"n1"}}
	n1SaysN3Silent := func() (peerSayings, error) {
		return peerSayings{late: []string{"n1"}, silent: []string{"n3"}}, nil
	}
	n3Conn := lateConn("n3", "Unknown", "Connecting", "DUnknown", 0)
	bothCut := lateStatus("Secondary", "UpToDate", lateConn("n1", "Unknown", "Connecting", "DUnknown", 0), n3Conn)
	n3Cut := lateStatus("Secondary", "UpToDate", lateConn("n1", "Secondary", "Connected", "UpToDate", 0), n3Conn)

	origTimeout, origInterval, origPeers := waitConnectedTimeout, waitUpToDateInterval, askPeers
	t.Cleanup(func() {
		waitConnectedTimeout, waitUpToDateInterval, askPeers = origTimeout, origInterval, origPeers
	})
	waitConnectedTimeout, waitUpToDateInterval = 50*time.Millisecond, 5*time.Millisecond

	for name, tc := range map[string]struct {
		statuses []*drbd.Status
		peers    func() (peerSayings, error)
		record   *lateRecord
		isBroken bool
		isForced bool
		isAsked  bool
		wantErr  string
	}{
		"in sync, nothing asked":              {statuses: []*drbd.Status{synced}, peers: n1Says},
		"cut from the node having the writes": {statuses: []*drbd.Status{cut}, peers: n1Says, isAsked: true, wantErr: "misses writes of n1"},
		"cut, forced":                         {statuses: []*drbd.Status{cut}, peers: n1Says, isAsked: true, isForced: true},
		"cut, then in sync":                   {statuses: []*drbd.Status{cut, cut, synced}, peers: n1Says, isAsked: true},
		"resyncing, then in sync":             {statuses: []*drbd.Status{syncing, synced}, peers: n1Says},
		"cut from a node lost, or idle":       {statuses: []*drbd.Status{cut}, peers: nobody, isAsked: true},
		"cut, no daemon to ask":               {statuses: []*drbd.Status{cut}, peers: noDaemon, isAsked: true},
		"cut, no daemon, known late":          {statuses: []*drbd.Status{cut}, peers: noDaemon, record: fromN1, isAsked: true, wantErr: "misses writes of n1"},
		"cut, no daemon, known late, forced":  {statuses: []*drbd.Status{cut}, peers: noDaemon, record: fromN1, isAsked: true, isForced: true},
		"no daemon, resynced since":           {statuses: []*drbd.Status{cut, synced}, peers: noDaemon, record: fromN1, isAsked: true},
		"no daemon, its own disk was late":    {statuses: []*drbd.Status{cut}, peers: noDaemon, record: &lateRecord{Since: time.Now()}, isAsked: true},
		"late, the node lost":                 {statuses: []*drbd.Status{cut}, peers: nobody, record: fromN1, isAsked: true},
		"cut, no answer":                      {statuses: []*drbd.Status{cut}, peers: noAnswer, isAsked: true, wantErr: "did not say"},
		"cut, no answer, forced":              {statuses: []*drbd.Status{cut}, peers: noAnswer, isAsked: true, isForced: true},
		"cut, an answer at last":              {statuses: []*drbd.Status{cut}, peers: answers(noAnswer, noAnswer, nobody), isAsked: true},
		"cut, no daemon, record broken":       {statuses: []*drbd.Status{cut}, peers: noDaemon, isBroken: true, isAsked: true, wantErr: "the late record does not say"},
		"cut, record broken, forced":          {statuses: []*drbd.Status{cut}, peers: noDaemon, isBroken: true, isAsked: true, isForced: true},
		"cut, record broken, not needed":      {statuses: []*drbd.Status{cut}, peers: nobody, isBroken: true, isAsked: true},
		"late from a node with its drbd down": {statuses: []*drbd.Status{cut}, peers: n1Silent, record: fromN1, isAsked: true, wantErr: "misses writes of n1"},
		"the same, forced":                    {statuses: []*drbd.Status{cut}, peers: n1Silent, record: fromN1, isAsked: true, isForced: true},
		"the same, resynced at last":          {statuses: []*drbd.Status{cut, cut, synced}, peers: n1Silent, record: fromN1, isAsked: true},
		"the same, record broken":             {statuses: []*drbd.Status{cut}, peers: n1Silent, isBroken: true, isAsked: true, wantErr: "may miss writes of n1"},
		"the same, the peer says at last":     {statuses: []*drbd.Status{cut}, peers: answers(n1Silent, nobody), isBroken: true, isAsked: true},
		"resynced from n1, n3 not saying": {
			statuses: []*drbd.Status{bothCut, bothCut, n3Cut}, peers: n1SaysN3Silent, isBroken: true, isAsked: true, wantErr: "may miss writes of n3",
		},
		"resynced from n1, n3 named and not saying": {
			statuses: []*drbd.Status{n3Cut}, peers: func() (peerSayings, error) { return peerSayings{silent: []string{"n3"}}, nil },
			record: &lateRecord{Since: time.Now(), Sources: []string{"n3"}}, isAsked: true, wantErr: "misses writes of n3",
		},
		"resynced from n1, its data counted out of sync for n3": {
			statuses: []*drbd.Status{lateStatus("Secondary", "UpToDate", lateConn("n1", "Secondary", "Connected", "UpToDate", 0), aheadConn("n3", drbd.AheadNo))},
			peers:    func() (peerSayings, error) { return peerSayings{silent: []string{"n3"}}, nil },
			record:   &lateRecord{Since: time.Now(), Sources: []string{"n3"}}, isAsked: true, wantErr: "misses writes of n3",
		},
		"split brain not known": {
			statuses: []*drbd.Status{lateStatus("Secondary", "UpToDate", aheadConn("n1", drbd.AheadUnknown))},
			peers:    n1Says, isAsked: true, wantErr: "misses writes of n1",
		},
		"resynced from n1, n3 lost": {
			statuses: []*drbd.Status{n3Cut}, peers: nobody,
			record: &lateRecord{Since: time.Now(), Sources: []string{"n3"}}, isAsked: true,
		},
		"resynced from n1, n3 not named": {
			statuses: []*drbd.Status{bothCut, bothCut, n3Cut}, peers: n1SaysN3Silent, record: fromN1, isAsked: true,
		},
		"a node with its drbd down, not late": {statuses: []*drbd.Status{cut}, peers: n1Silent, isAsked: true},
		"no connection, late":                 {statuses: []*drbd.Status{alone}, peers: n1Says, isAsked: true, wantErr: "misses writes of n1"},
		"no peer":                             {statuses: []*drbd.Status{alone}, peers: nobody, isAsked: true},
		"split brain":                         {statuses: []*drbd.Status{diverged}, peers: n1Says, isAsked: true},
	} {
		t.Run(name, func(t *testing.T) {
			isAsked := false
			askPeers = func(context.Context, naming.Path, string, string) (peerSayings, error) {
				isAsked = true
				return tc.peers()
			}
			ctx := actioncontext.WithForce(context.Background(), tc.isForced)
			drv := &T{Res: "r"}
			require.NoError(t, drv.SetRID("disk#1"))
			drv.SetObject(lateObject{varDir: t.TempDir()})
			require.NoError(t, drv.saveLate(tc.record))
			if tc.isBroken {
				breakLate(t, drv)
			}
			err := drv.waitNotLate(ctx, &startDRBD{statuses: tc.statuses})
			require.Equal(t, tc.isAsked, isAsked, "the daemon asked")
			if tc.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.wantErr)
			}
		})
	}
}

// breakLate leaves the late record of drv as a power loss may: there, empty.
func breakLate(t *testing.T, drv *T) {
	t.Helper()
	require.NoError(t, os.MkdirAll(drv.VarDir(), 0o755))
	require.NoError(t, os.WriteFile(drv.lateFile(), nil, 0o644))
}

// A status keeps a record not readable while a peer may have writes this
// replica misses without saying it: the next start would find none, and promote.
func TestAStatusKeepsARecordNotReadableUntilThePeersSay(t *testing.T) {
	orig := askPeers
	t.Cleanup(func() { askPeers = orig })
	cut := lateStatus("Secondary", "UpToDate", lateConn("n1", "Unknown", "Connecting", "DUnknown", 0))
	synced := lateStatus("Secondary", "UpToDate", lateConn("n1", "Primary", "Connected", "UpToDate", 0))
	daemonDown := &net.OpError{Op: "dial", Net: "unix", Err: syscall.ECONNREFUSED}

	for name, tc := range map[string]struct {
		st      *drbd.Status
		says    peerSayings
		err     error
		isKept  bool
		sources []string
	}{
		"no daemon":            {st: cut, err: daemonDown, isKept: true},
		"no daemon, drbd down": {err: daemonDown, isKept: true},
		"a peer silent":        {st: cut, says: peerSayings{silent: []string{"n1"}}, isKept: true},
		"nobody says late":     {st: cut},
		"late, a peer silent":  {st: cut, says: peerSayings{late: []string{"n1"}, silent: []string{"n3"}}, isKept: true},
		"a peer says late":     {st: cut, says: peerSayings{late: []string{"n1"}}, sources: []string{"n1"}},
		"in sync":              {st: synced, err: daemonDown},
	} {
		t.Run(name, func(t *testing.T) {
			askPeers = func(context.Context, naming.Path, string, string) (peerSayings, error) { return tc.says, tc.err }
			drv := &T{Res: "r"}
			require.NoError(t, drv.SetRID("disk#1"))
			drv.SetObject(lateObject{varDir: t.TempDir()})
			breakLate(t, drv)
			drv.evalLate(context.Background(), tc.st)
			rec, err := drv.loadLate()
			if tc.isKept {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			if tc.sources == nil {
				require.Nil(t, rec)
			} else {
				require.Equal(t, tc.sources, rec.Sources)
			}
		})
	}
}
