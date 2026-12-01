// Package socktable reads the socket tables of the kernel, in /proc/net, to
// tell the users owning the sockets of the node.
package socktable

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/netip"
	"os"
	"strconv"
	"strings"

	"github.com/opensvc/om3/v3/util/netif"
)

type (
	// Entry is a socket of a table: its local and remote addresses, its
	// state, and the uid owning it.
	Entry struct {
		Local  netip.AddrPort
		Remote netip.AddrPort
		State  uint8
		UID    uint32
	}
)

const (
	// The states of /proc/net/tcp.
	tcpEstablishedState = 0x01
	tcpListen           = 0x0A
)

var (
	// procNet is the directory of the tables. A variable for the tests.
	procNet = "/proc/net"
)

// Owners returns the uids owning the sockets of the node a client at client
// queries server from, over network, "tcp" or "udp": the one of an
// established tcp connection, the one of the udp socket a reply to client
// reaches. It returns none for a client not on the node, in another network
// namespace, or a tcp connection not established. It asks the kernel the one
// socket by sock_diag, and reads the socket tables where it can not.
func Owners(network string, client, server netip.AddrPort) ([]uint32, error) {
	uid, err := diagOwner(network, client, server)
	switch {
	case err == nil:
		return []uint32{uid}, nil
	case errors.Is(err, errNotFound):
		return []uint32{}, nil
	}
	return tableOwners(network, client, server)
}

// tableOwners returns the owners of the sockets as Owners does, from the
// socket tables of /proc/net.
func tableOwners(network string, client, server netip.AddrPort) ([]uint32, error) {
	var files []string
	switch network {
	case "tcp":
		files = []string{"tcp", "tcp6"}
	case "udp":
		files = []string{"udp", "udp6"}
	default:
		return nil, fmt.Errorf("socket table of %s: unsupported network", network)
	}
	entries := make([]Entry, 0)
	for _, name := range files {
		f, err := os.Open(procNet + "/" + name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, err
		}
		l, err := Parse(f)
		_ = f.Close()
		if err != nil {
			return nil, fmt.Errorf("%s/%s: %w", procNet, name, err)
		}
		entries = append(entries, l...)
	}
	if network == "tcp" {
		return TCPOwners(entries, client, server), nil
	}
	// A datagram names its source freely: a client is one of the node
	// only from an address of the node.
	if !isNodeAddr(client.Addr()) {
		return []uint32{}, nil
	}
	return UDPOwners(entries, client, server), nil
}

// isNodeAddr says whether the address is one of the node: a loopback one, or
// one an interface holds.
func isNodeAddr(addr netip.Addr) bool {
	addr = addr.Unmap()
	return addr.IsLoopback() || netif.IsLocalAddr(addr.String())
}

// TCPOwners returns the uid of the established tcp connection from client to
// server in entries. A connection closing, as one its process closed after
// sending a query, is shown owned by root by the kernel, and is not taken.
func TCPOwners(entries []Entry, client, server netip.AddrPort) []uint32 {
	client, server = unmap(client), unmap(server)
	uids := make([]uint32, 0, 1)
	for _, e := range entries {
		if e.State != tcpEstablishedState {
			continue
		}
		if unmap(e.Local) == client && unmap(e.Remote) == server {
			uids = append(uids, e.UID)
		}
	}
	return uids
}

// UDPOwners returns the uids of the udp sockets of entries a datagram from
// client to server may come from: bound to the port of client, on its address
// or on any, and connected to server or to none.
func UDPOwners(entries []Entry, client, server netip.AddrPort) []uint32 {
	client, server = unmap(client), unmap(server)
	uids := make([]uint32, 0, 1)
	for _, e := range entries {
		local, remote := unmap(e.Local), unmap(e.Remote)
		if local.Port() != client.Port() {
			continue
		}
		if local.Addr() != client.Addr() && !local.Addr().IsUnspecified() {
			continue
		}
		if remote.Port() != 0 && remote != server {
			continue
		}
		uids = append(uids, e.UID)
	}
	return uids
}

// Parse reads a table of /proc/net, tcp, tcp6, udp or udp6.
func Parse(r io.Reader) ([]Entry, error) {
	entries := make([]Entry, 0)
	scanner := bufio.NewScanner(r)
	first := true
	for scanner.Scan() {
		if first {
			// the header line
			first = false
			continue
		}
		fields := strings.Fields(scanner.Text())
		if len(fields) < 8 {
			continue
		}
		local, err := parseAddrPort(fields[1])
		if err != nil {
			return nil, err
		}
		remote, err := parseAddrPort(fields[2])
		if err != nil {
			return nil, err
		}
		state, err := strconv.ParseUint(fields[3], 16, 8)
		if err != nil {
			return nil, fmt.Errorf("state %s: %w", fields[3], err)
		}
		uid, err := strconv.ParseUint(fields[7], 10, 32)
		if err != nil {
			return nil, fmt.Errorf("uid %s: %w", fields[7], err)
		}
		entries = append(entries, Entry{Local: local, Remote: remote, State: uint8(state), UID: uint32(uid)})
	}
	return entries, scanner.Err()
}

// parseAddrPort parses an address of a table, as 0100007F:03B9: the address
// in words of 32 bits in the byte order of the host, the port in hex.
func parseAddrPort(s string) (netip.AddrPort, error) {
	a, p, ok := strings.Cut(s, ":")
	if !ok {
		return netip.AddrPort{}, fmt.Errorf("address %s: no port", s)
	}
	port, err := strconv.ParseUint(p, 16, 16)
	if err != nil {
		return netip.AddrPort{}, fmt.Errorf("address %s: %w", s, err)
	}
	raw, err := hex.DecodeString(a)
	if err != nil || (len(raw) != 4 && len(raw) != 16) {
		return netip.AddrPort{}, fmt.Errorf("address %s: not an ip address", s)
	}
	b := make([]byte, len(raw))
	for i := 0; i < len(raw); i += 4 {
		binary.NativeEndian.PutUint32(b[i:], binary.BigEndian.Uint32(raw[i:]))
	}
	addr, _ := netip.AddrFromSlice(b)
	return netip.AddrPortFrom(addr, uint16(port)), nil
}

// unmap returns the IPv4 address of an IPv4-mapped IPv6 address.
func unmap(ap netip.AddrPort) netip.AddrPort {
	return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
}
