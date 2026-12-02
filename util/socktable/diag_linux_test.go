//go:build linux

package socktable

import (
	"net"
	"net/netip"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The kernel tells the owner of the one socket of a client: an established
// tcp connection, the udp socket a reply reaches, and no socket for a client
// not on the node.
func TestDiagOwner(t *testing.T) {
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
	server := <-accepted
	require.NotNil(t, server)
	defer func() { _ = server.Close() }()
	clientAddr := server.RemoteAddr().(*net.TCPAddr).AddrPort()
	serverAddr := server.LocalAddr().(*net.TCPAddr).AddrPort()
	got, err := diagOwner("tcp", clientAddr, serverAddr)
	require.NoError(t, err, "tcp")
	assert.Equal(t, uid, got)

	// The client closed: its end is no longer established.
	require.NoError(t, client.Close())
	_, err = diagOwner("tcp", clientAddr, serverAddr)
	assert.ErrorIs(t, err, errNotFound, "a tcp connection the client closed")

	_, err = diagOwner("tcp", netip.MustParseAddrPort("10.255.255.1:40000"), serverAddr)
	assert.ErrorIs(t, err, errNotFound, "a tcp client not on the node")

	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = pc.Close() }()
	for _, bind := range []string{"127.0.0.1:0", "0.0.0.0:0"} {
		sender, err := net.ListenPacket("udp", bind)
		require.NoError(t, err)
		port := sender.LocalAddr().(*net.UDPAddr).AddrPort().Port()
		got, err := diagOwner("udp", netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), port), pc.LocalAddr().(*net.UDPAddr).AddrPort())
		require.NoError(t, err, "udp bound to %s", bind)
		assert.Equal(t, uid, got)
		_ = sender.Close()
	}
	_, err = diagOwner("udp", netip.MustParseAddrPort("127.0.0.1:1"), pc.LocalAddr().(*net.UDPAddr).AddrPort())
	assert.ErrorIs(t, err, errNotFound, "no udp socket on the port")
	_, err = diagOwner("udp", netip.MustParseAddrPort("10.255.255.1:40000"), pc.LocalAddr().(*net.UDPAddr).AddrPort())
	assert.ErrorIs(t, err, errNotFound, "a udp client not on the node")

	// A client of the node on the port of the server, gone once its
	// query sent, is not the server.
	serverAddr = pc.LocalAddr().(*net.UDPAddr).AddrPort()
	same, err := net.ListenPacket("udp", netip.AddrPortFrom(netip.MustParseAddr("127.0.0.2"), serverAddr.Port()).String())
	require.NoError(t, err)
	_ = same.Close()
	_, err = diagOwner("udp", netip.AddrPortFrom(netip.MustParseAddr("127.0.0.2"), serverAddr.Port()), serverAddr)
	assert.ErrorIs(t, err, errNotFound, "a udp client on the port of the server")

	// A remote client using the port of a socket of the node bound to
	// any address is not that socket.
	wildcard, err := net.ListenPacket("udp", "0.0.0.0:0")
	require.NoError(t, err)
	defer func() { _ = wildcard.Close() }()
	port := wildcard.LocalAddr().(*net.UDPAddr).AddrPort().Port()
	_, err = diagOwner("udp", netip.AddrPortFrom(netip.MustParseAddr("10.255.255.1"), port), pc.LocalAddr().(*net.UDPAddr).AddrPort())
	assert.ErrorIs(t, err, errNotFound, "a remote client on the port of a wildcard socket")
}
