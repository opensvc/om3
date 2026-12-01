package socktable

import (
	"net"
	"net/netip"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const tcpTable = `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:03B9 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 1001 1 0000000000000000 100 0 0 10 0
   1: 0100007F:D431 0100007F:03B9 01 00000000:00000000 00:00000000 00000000 64953        0 1002 1 0000000000000000 20 4 30 10 -1
   2: 0100007F:03B9 0100007F:D431 01 00000000:00000000 00:00000000 00000000     0        0 1003 1 0000000000000000 20 4 30 10 -1
   3: 0100007F:D432 0100007F:03B9 06 00000000:00000000 03:00000F00 00000000     0        0 0 3 0000000000000000
`

const tcp6Table = `  sl  local_address                         remote_address                        st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0000000000000000FFFF00000100007F:D433 0000000000000000FFFF00000100007F:03B9 01 00000000:00000000 00:00000000 00000000  1000        0 1004 1 0000000000000000 20 4 30 10 -1
   1: 00000000000000000000000001000000:0035 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 1005 1 0000000000000000 100 0 0 10 0
`

const udpTable = `   sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode ref pointer drops
  10: 00000000:9C40 00000000:0000 07 00000000:00000000 00:00000000 00000000 64953        0 2001 2 0000000000000000 0
  11: 0100007F:9C41 00000000:0000 07 00000000:00000000 00:00000000 00000000  1000        0 2002 2 0000000000000000 0
  12: 0100007F:9C42 0100007F:0035 01 00000000:00000000 00:00000000 00000000  1001        0 2003 2 0000000000000000 0
`

func parse(t *testing.T, table string) []Entry {
	t.Helper()
	entries, err := Parse(strings.NewReader(table))
	require.NoError(t, err)
	return entries
}

func ap(s string) netip.AddrPort {
	return netip.MustParseAddrPort(s)
}

func TestParse(t *testing.T) {
	if runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		t.Skip("the tables of the test are little-endian")
	}
	entries := parse(t, tcpTable)
	require.Len(t, entries, 4)
	assert.Equal(t, ap("127.0.0.1:953"), entries[0].Local)
	assert.Equal(t, uint8(tcpListen), entries[0].State)
	assert.Equal(t, ap("127.0.0.1:54321"), entries[1].Local)
	assert.Equal(t, ap("127.0.0.1:953"), entries[1].Remote)
	assert.Equal(t, uint32(64953), entries[1].UID)

	entries = parse(t, tcp6Table)
	require.Len(t, entries, 2)
	assert.Equal(t, ap("[::ffff:127.0.0.1]:54323"), entries[0].Local)
	assert.Equal(t, ap("[::1]:53"), entries[1].Local)
}

// The uid of a tcp client is the one of its connection, not the server's
// end, the listener or a connection closed.
func TestTCPOwners(t *testing.T) {
	if runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		t.Skip("the tables of the test are little-endian")
	}
	entries := append(parse(t, tcpTable), parse(t, tcp6Table)...)
	server := ap("127.0.0.1:953")
	assert.Equal(t, []uint32{64953}, TCPOwners(entries, ap("127.0.0.1:54321"), server))
	assert.Empty(t, TCPOwners(entries, ap("127.0.0.1:54322"), server), "a connection closed")
	assert.Equal(t, []uint32{1000}, TCPOwners(entries, ap("127.0.0.1:54323"), server), "an IPv4-mapped connection")
	assert.Empty(t, TCPOwners(entries, ap("10.0.0.2:54321"), server), "a client on another host")
}

// The uids of a udp client are the ones of the sockets bound to its port,
// on its address or on any, and connected to the server or to none.
func TestUDPOwners(t *testing.T) {
	if runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		t.Skip("the tables of the test are little-endian")
	}
	entries := parse(t, udpTable)
	server := ap("127.0.0.1:953")
	assert.Equal(t, []uint32{64953}, UDPOwners(entries, ap("127.0.0.1:40000"), server), "bound to any address")
	assert.Equal(t, []uint32{1000}, UDPOwners(entries, ap("127.0.0.1:40001"), server))
	assert.Empty(t, UDPOwners(entries, ap("127.0.0.1:40002"), server), "connected to another server")
	assert.Empty(t, UDPOwners(entries, ap("127.0.0.1:40003"), server), "no socket on the port")
}

// The tables of the kernel tell the uid of a client of the test process.
func TestOwners(t *testing.T) {
	if _, err := os.Stat("/proc/net/tcp"); err != nil {
		t.Skip("no socket tables")
	}
	uid := uint32(os.Getuid())

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = ln.Close() }()
	accepted := make(chan net.Conn, 1)
	go func() {
		c, _ := ln.Accept()
		accepted <- c
	}()
	client, err := net.Dial("tcp", ln.Addr().String())
	require.NoError(t, err)
	defer func() { _ = client.Close() }()
	server := <-accepted
	require.NotNil(t, server)
	defer func() { _ = server.Close() }()
	uids, err := Owners("tcp", server.RemoteAddr().(*net.TCPAddr).AddrPort(), server.LocalAddr().(*net.TCPAddr).AddrPort())
	require.NoError(t, err)
	assert.Equal(t, []uint32{uid}, uids)

	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = pc.Close() }()
	sender, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = sender.Close() }()
	uids, err = Owners("udp", sender.LocalAddr().(*net.UDPAddr).AddrPort(), pc.LocalAddr().(*net.UDPAddr).AddrPort())
	require.NoError(t, err)
	assert.Equal(t, []uint32{uid}, uids)
}
