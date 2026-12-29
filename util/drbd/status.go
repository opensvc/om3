package drbd

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/rs/zerolog"

	"github.com/opensvc/om3/v3/util/command"
)

const (
	// DiskStateUpToDate is the disk state of a replica holding the latest
	// data, the only one a promotion accepts.
	DiskStateUpToDate = "UpToDate"
)

const (
	// AheadUnknown is the generations not read.
	AheadUnknown Ahead = iota
	// AheadNo is a peer not known to miss a generation of this node.
	AheadNo
	// AheadYes is a peer left at an earlier generation than this node.
	AheadYes
)

type (
	// Status is the state of a resource as drbdsetup status reports it, the
	// part a start reads: the disk of each local volume, and for each peer
	// the connection and how far behind its resync is.
	Status struct {
		Name        string             `json:"name"`
		Role        string             `json:"role"`
		Devices     []StatusDevice     `json:"devices"`
		Connections []StatusConnection `json:"connections"`
	}

	StatusDevice struct {
		Volume    int    `json:"volume"`
		DiskState string `json:"disk-state"`
	}

	StatusConnection struct {
		PeerNodeID      int                    `json:"peer-node-id"`
		Name            string                 `json:"name"`
		ConnectionState string                 `json:"connection-state"`
		PeerRole        string                 `json:"peer-role"`
		PeerDevices     []StatusConnPeerDevice `json:"peer_devices"`
	}

	StatusConnPeerDevice struct {
		Volume           int     `json:"volume"`
		ReplicationState string  `json:"replication-state"`
		PeerDiskState    string  `json:"peer-disk-state"`
		OutOfSync        uint64  `json:"out-of-sync"`
		PercentInSync    float64 `json:"percent-in-sync"`

		// Ahead says if the data out of sync is writes the peer misses.
		// It is read only of a peer not in sync, by a secondary.
		Ahead Ahead `json:"-"`
	}

	// Ahead says if this node holds a later generation of the data than a
	// peer. The data out of sync alone does not: a node resynced from one
	// peer counts what it received as out of sync for the others, which may
	// have it, and more.
	Ahead int
)

// ParseStatus reads the output of drbdsetup status --json --statistics for a
// resource.
func ParseStatus(b []byte) (Status, error) {
	var l []Status
	if err := json.Unmarshal(b, &l); err != nil {
		return Status{}, err
	}
	if len(l) == 0 {
		return Status{}, fmt.Errorf("no drbd resource found")
	}
	return l[0], nil
}

// Status returns the state of the resource, its disks, its connections and
// their resync.
func (t *T) Status(ctx context.Context) (Status, error) {
	cmd := command.New(
		command.WithName(drbdsetup),
		command.WithVarArgs("status", "--json", "--statistics", t.res),
		command.WithBufferedStdout(),
		command.WithContext(ctx),
		command.WithLogger(t.log),
		command.WithCommandLogLevel(zerolog.TraceLevel),
	)
	b, err := cmd.Output()
	if err != nil {
		return Status{}, err
	}
	st, err := ParseStatus(b)
	if err != nil {
		return st, err
	}
	t.readAhead(ctx, &st)
	return st, nil
}

// readAhead reads if the data out of sync is writes the peers miss. A primary
// writes on: its peers not in sync miss them.
func (t *T) readAhead(ctx context.Context, st *Status) {
	if st.Role == "Primary" {
		return
	}
	for _, c := range st.Connections {
		if c.IsInSync() {
			continue
		}
		for i, pd := range c.PeerDevices {
			if pd.OutOfSync == 0 {
				continue
			}
			ahead, err := t.ahead(ctx, c.PeerNodeID, pd.Volume)
			if err != nil {
				t.log.Debugf("read the data generations of %s volume %d for %s: %s", t.res, pd.Volume, c.Name, err)
			}
			c.PeerDevices[i].Ahead = ahead
		}
	}
}

func (t *T) ahead(ctx context.Context, peerNodeID, volume int) (Ahead, error) {
	cmd := command.New(
		command.WithName(drbdsetup),
		command.WithVarArgs("get-gi", t.res, strconv.Itoa(peerNodeID), strconv.Itoa(volume)),
		command.WithBufferedStdout(),
		command.WithContext(ctx),
		command.WithLogger(t.log),
		command.WithCommandLogLevel(zerolog.TraceLevel),
	)
	b, err := cmd.Output()
	if err != nil {
		return AheadUnknown, err
	}
	return parseAhead(string(b))
}

// parseAhead reads the output of drbdsetup get-gi: the current generation of
// the data, then the one the bitmap for the peer begins at, zero when this node
// began none the peer misses.
func parseAhead(s string) (Ahead, error) {
	l := strings.Split(strings.TrimSpace(s), ":")
	if len(l) < 2 {
		return AheadUnknown, fmt.Errorf("unexpected data generations: %q", s)
	}
	n, err := strconv.ParseUint(l[1], 16, 64)
	if err != nil {
		return AheadUnknown, fmt.Errorf("unexpected data generations: %w", err)
	}
	// The lowest bit is a flag of the primary.
	if n&^1 == 0 {
		return AheadNo, nil
	}
	return AheadYes, nil
}

// IsUpToDate says whether every local volume holds the latest data, which a
// promotion needs.
func (t Status) IsUpToDate() bool {
	if len(t.Devices) == 0 {
		return false
	}
	for _, d := range t.Devices {
		if d.DiskState != DiskStateUpToDate {
			return false
		}
	}
	return true
}

// DiskStates returns the disk states of the local volumes, joined.
func (t Status) DiskStates() string {
	l := make([]string, len(t.Devices))
	for i, d := range t.Devices {
		l[i] = d.DiskState
	}
	return strings.Join(l, "/")
}

// HasConnected says whether a peer is connected, which a resync needs.
func (t Status) HasConnected() bool {
	for _, c := range t.Connections {
		if c.ConnectionState == ConnStateConnected {
			return true
		}
	}
	return false
}

// HasUpToDatePeer says whether a connected peer holds the latest data, the
// source a resync of the local disk needs.
func (t Status) HasUpToDatePeer() bool {
	for _, c := range t.Connections {
		if c.ConnectionState != ConnStateConnected {
			continue
		}
		for _, pd := range c.PeerDevices {
			if pd.PeerDiskState == DiskStateUpToDate {
				return true
			}
		}
	}
	return false
}

// IsInSync says whether the peer receives the writes, or sends its own, and
// lacks none: connected, each of its volumes up to date. It says nothing of the
// local disk, which the target of a resync has Inconsistent until its end.
func (t StatusConnection) IsInSync() bool {
	if t.ConnectionState != ConnStateConnected || len(t.PeerDevices) == 0 {
		return false
	}
	for _, pd := range t.PeerDevices {
		if pd.PeerDiskState != DiskStateUpToDate {
			return false
		}
	}
	return true
}

// OutOfSync returns the data, in KiB, the replicas of this node and of the peer
// are known to differ by. A peer in sync has some after a verify that found
// blocks that differ: its disk stays up to date, and no resync begins until a
// new connection.
func (t StatusConnection) OutOfSync() uint64 {
	var n uint64
	for _, pd := range t.PeerDevices {
		n += pd.OutOfSync
	}
	return n
}

// IsResyncing says whether a resync with the peer runs, begins, or is paused.
func (t StatusConnection) IsResyncing() bool {
	if t.ConnectionState != ConnStateConnected {
		return false
	}
	for _, pd := range t.PeerDevices {
		switch pd.ReplicationState {
		case "", "Off", "Established":
		default:
			return true
		}
	}
	return false
}

// MissesWrites says if the peer misses writes this node has, or that it is not
// known.
func (t StatusConnection) MissesWrites() Ahead {
	ahead := AheadNo
	for _, pd := range t.PeerDevices {
		switch {
		case pd.OutOfSync == 0:
		case pd.Ahead == AheadYes:
			return AheadYes
		case pd.Ahead == AheadUnknown:
			ahead = AheadUnknown
		}
	}
	return ahead
}

// Connection returns the connection to the peer of that name, nil if none.
func (t Status) Connection(name string) *StatusConnection {
	for i := range t.Connections {
		if t.Connections[i].Name == name {
			return &t.Connections[i]
		}
	}
	return nil
}

// IsInSync says whether the resource is in sync with all its peers.
func (t Status) IsInSync() bool {
	if !t.IsUpToDate() {
		return false
	}
	for _, c := range t.Connections {
		if !c.IsInSync() {
			return false
		}
	}
	return true
}

// OutOfSync returns the data, in KiB, still to resync from the peers, the
// largest a peer reports for each volume.
func (t Status) OutOfSync() uint64 {
	perVolume := make(map[int]uint64)
	for _, c := range t.Connections {
		for _, pd := range c.PeerDevices {
			if pd.OutOfSync > perVolume[pd.Volume] {
				perVolume[pd.Volume] = pd.OutOfSync
			}
		}
	}
	var n uint64
	for _, v := range perVolume {
		n += v
	}
	return n
}

// Peers says, for each peer, its connection, its replication and its disk:
// "n2 Connected SyncTarget UpToDate".
func (t Status) Peers() string {
	l := make([]string, 0, len(t.Connections))
	for _, c := range t.Connections {
		s := fmt.Sprintf("%s %s", c.Name, c.ConnectionState)
		for _, pd := range c.PeerDevices {
			s += fmt.Sprintf(" %s %s", pd.ReplicationState, pd.PeerDiskState)
		}
		l = append(l, s)
	}
	return strings.Join(l, ", ")
}
