package drbd

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseStatus(t *testing.T) {
	b, err := os.ReadFile("testdata/status-synctarget.json")
	require.NoError(t, err)
	st, err := ParseStatus(b)
	require.NoError(t, err)
	assert.Equal(t, "c33kvm1.root.vol.cluster33", st.Name)
	assert.False(t, st.IsUpToDate(), "a resync target is not up to date")
	assert.Equal(t, "Inconsistent", st.DiskStates())
	assert.True(t, st.HasConnected())
	assert.True(t, st.HasUpToDatePeer())
	assert.Equal(t, uint64(2048), st.OutOfSync())
	assert.Equal(t, "labu24c33n1 Connected SyncTarget UpToDate", st.Peers())

	st.Devices[0].DiskState = DiskStateUpToDate
	assert.True(t, st.IsUpToDate())
	st.Connections[0].ConnectionState = ConnStateStandAlone
	assert.False(t, st.HasConnected())
	assert.False(t, st.HasUpToDatePeer(), "a peer not connected is no source")

	_, err = ParseStatus([]byte("[]"))
	assert.Error(t, err)
}

// The generations read from drbd 9.3 on 3 nodes: the second field is zero for a
// peer this node has no writes for, whatever it counts out of sync.
func TestParseAhead(t *testing.T) {
	const flags = ":7F626C29FF3B1538:0000000000000000:1:1:0:0:0:0:0:0:0:0:0:1:0:0\n"
	for name, tc := range map[string]struct {
		s       string
		want    Ahead
		wantErr bool
	}{
		"resynced from another peer": {"A1EACE1B1D4A394A:0000000000000000" + flags, AheadNo, false},
		"wrote without the peer":     {"05DA9695EE7B9DD4:A1EACE1B1D4A394A" + flags, AheadYes, false},
		"the flag of the primary":    {"05DA9695EE7B9DD5:0000000000000001" + flags, AheadNo, false},
		"empty":                      {"", AheadUnknown, true},
		"not generations":            {"foo:bar", AheadUnknown, true},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := parseAhead(tc.s)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, tc.wantErr, err != nil)
		})
	}
}

func TestConnectionOutOfSync(t *testing.T) {
	c := StatusConnection{ConnectionState: ConnStateConnected, PeerDevices: []StatusConnPeerDevice{
		{PeerDiskState: DiskStateUpToDate},
		{PeerDiskState: DiskStateUpToDate},
	}}
	assert.Zero(t, c.OutOfSync())
	c.PeerDevices[0].OutOfSync = 4
	c.PeerDevices[1].OutOfSync = 1024
	assert.Equal(t, uint64(1028), c.OutOfSync())
	assert.True(t, c.IsInSync(), "a verify leaves the peer up to date")
}

func TestMissesWrites(t *testing.T) {
	conn := func(l ...StatusConnPeerDevice) StatusConnection { return StatusConnection{PeerDevices: l} }
	synced := StatusConnPeerDevice{}
	no := StatusConnPeerDevice{OutOfSync: 8, Ahead: AheadNo}
	yes := StatusConnPeerDevice{OutOfSync: 8, Ahead: AheadYes}
	unknown := StatusConnPeerDevice{OutOfSync: 8}
	assert.Equal(t, AheadNo, conn(synced).MissesWrites())
	assert.Equal(t, AheadNo, conn(synced, no).MissesWrites())
	assert.Equal(t, AheadUnknown, conn(unknown, no).MissesWrites())
	assert.Equal(t, AheadYes, conn(unknown, yes).MissesWrites(), "one volume is enough")
}
