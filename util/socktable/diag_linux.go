//go:build linux

package socktable

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"syscall"

	"golang.org/x/sys/unix"
)

// The sock_diag netlink interface finds one socket by its addresses, as the
// kernel does to deliver a packet: a lookup costs a request and its answer,
// where reading /proc/net reads every socket of the node.

const (
	// sizes of struct inet_diag_req_v2 and struct inet_diag_msg
	diagReqLen = 56
	diagMsgLen = 72

	// offsets in struct inet_diag_msg
	diagMsgState = 1
	diagMsgSport = 4
	diagMsgUID   = 64

	// INET_DIAG_NOCOOKIE
	diagNoCookie = ^uint32(0)

	tcpEstablished = 0x01
)

var (
	// errNotFound is the answer of the kernel for no such socket.
	errNotFound = errors.New("no such socket")
)

// diagSocket is a sock_diag netlink socket kept open between lookups, with
// its request and answer buffers: a lookup opened a socket, set its timeout
// and closed it, for a request and its answer, and allocated its buffers.
type diagSocket struct {
	fd  int
	seq uint32
	req []byte
	buf []byte
}

// diagSocketsKept is the count of sockets kept open for the next lookups. A
// lookup finding none free opens one, kept after it while fewer are kept.
const diagSocketsKept = 4

var diagSockets = make(chan *diagSocket, diagSocketsKept)

// getDiagSocket returns a socket kept free, or a new one.
func getDiagSocket() (*diagSocket, error) {
	select {
	case s := <-diagSockets:
		return s, nil
	default:
	}
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, unix.NETLINK_SOCK_DIAG)
	if err != nil {
		return nil, err
	}
	tv := unix.Timeval{Sec: 1}
	if err := unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &tv); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	return &diagSocket{fd: fd, req: make([]byte, unix.NLMSG_HDRLEN+diagReqLen), buf: make([]byte, 4096)}, nil
}

// putDiagSocket keeps s for the next lookups, or closes it when enough are
// kept.
func putDiagSocket(s *diagSocket) {
	select {
	case diagSockets <- s:
	default:
		_ = unix.Close(s.fd)
	}
}

// lookup returns the uid and the state of the socket of the node whose local
// end is local and remote end is remote, for proto, unix.IPPROTO_TCP or
// unix.IPPROTO_UDP, and its local port, as the kernel tells it.
//
// The socket of the lookup is kept for the next one when the kernel answered
// it, closed on any other error: a timeout may leave the answer of the
// request in it. The answer is the one of the sequence number of the
// request, any other one is read past: the owner of another socket must not
// be taken for the one asked for.
func lookup(proto uint8, local, remote netip.AddrPort) (uid uint32, state uint8, localPort uint16, err error) {
	s, err := getDiagSocket()
	if err != nil {
		return 0, 0, 0, err
	}
	uid, state, localPort, err = s.lookup(proto, local, remote)
	if err == nil || errors.Is(err, errNotFound) {
		putDiagSocket(s)
	} else {
		_ = unix.Close(s.fd)
	}
	return uid, state, localPort, err
}

func (s *diagSocket) lookup(proto uint8, local, remote netip.AddrPort) (uid uint32, state uint8, localPort uint16, err error) {
	family := uint8(unix.AF_INET)
	if !local.Addr().Is4() || !remote.Addr().Is4() {
		family = unix.AF_INET6
	}
	s.seq++
	req := s.req
	clear(req)
	binary.NativeEndian.PutUint32(req[0:], uint32(len(req)))
	binary.NativeEndian.PutUint16(req[4:], 20) // SOCK_DIAG_BY_FAMILY
	binary.NativeEndian.PutUint16(req[6:], unix.NLM_F_REQUEST)
	binary.NativeEndian.PutUint32(req[8:], s.seq)
	r := req[unix.NLMSG_HDRLEN:]
	r[0] = family
	r[1] = proto
	binary.NativeEndian.PutUint32(r[4:], ^uint32(0)) // all states
	id := r[8:]
	binary.BigEndian.PutUint16(id[0:], local.Port())
	binary.BigEndian.PutUint16(id[2:], remote.Port())
	putAddr(id[4:20], local.Addr(), family)
	putAddr(id[20:36], remote.Addr(), family)
	binary.NativeEndian.PutUint32(id[40:], diagNoCookie)
	binary.NativeEndian.PutUint32(id[44:], diagNoCookie)

	if err := unix.Sendto(s.fd, req, 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return 0, 0, 0, err
	}
	for {
		n, _, err := unix.Recvfrom(s.fd, s.buf, 0)
		if err != nil {
			return 0, 0, 0, err
		}
		uid, state, localPort, ok, err := s.parse(s.buf[:n])
		if ok {
			return uid, state, localPort, err
		}
	}
}

// parse reads the answer to the request of sequence number s.seq in b. It
// says ok false for an answer to another request, to read past.
func (s *diagSocket) parse(b []byte) (uid uint32, state uint8, localPort uint16, ok bool, err error) {
	msgs, err := syscall.ParseNetlinkMessage(b)
	if err != nil {
		return 0, 0, 0, true, err
	}
	for _, m := range msgs {
		if m.Header.Seq != s.seq {
			continue
		}
		switch m.Header.Type {
		case unix.NLMSG_ERROR:
			if len(m.Data) < 4 {
				return 0, 0, 0, true, fmt.Errorf("sock_diag: short error")
			}
			errno := -int32(binary.NativeEndian.Uint32(m.Data))
			if errno == 0 {
				continue
			}
			if unix.Errno(errno) == unix.ENOENT {
				return 0, 0, 0, true, errNotFound
			}
			return 0, 0, 0, true, fmt.Errorf("sock_diag: %w", unix.Errno(errno))
		case 20: // SOCK_DIAG_BY_FAMILY
			if len(m.Data) < diagMsgLen {
				return 0, 0, 0, true, fmt.Errorf("sock_diag: short answer")
			}
			return binary.NativeEndian.Uint32(m.Data[diagMsgUID:]),
				m.Data[diagMsgState],
				binary.BigEndian.Uint16(m.Data[diagMsgSport:]),
				true, nil
		}
	}
	for _, m := range msgs {
		if m.Header.Seq == s.seq {
			return 0, 0, 0, true, fmt.Errorf("sock_diag: no answer")
		}
	}
	return 0, 0, 0, false, nil
}

// putAddr writes the address in the 16 bytes of an address of struct
// inet_diag_sockid, an IPv4 one in the first 4 for the AF_INET family, an
// IPv4-mapped one for AF_INET6.
func putAddr(b []byte, addr netip.Addr, family uint8) {
	if family == unix.AF_INET {
		a := addr.Unmap().As4()
		copy(b, a[:])
		return
	}
	a := addr.As16()
	copy(b, a[:])
}

// diagOwner returns the uid owning the socket of the node a client at client
// queries server from, over network: the established tcp connection, or the
// udp socket a reply to client would reach. It returns errNotFound for a
// client not on the node, in another network namespace, or a tcp
// connection not established.
func diagOwner(network string, client, server netip.AddrPort) (uint32, error) {
	switch network {
	case "tcp":
		uid, state, _, err := lookupBothFamilies(unix.IPPROTO_TCP, client, server)
		if err != nil {
			return 0, err
		}
		if state != tcpEstablished {
			return 0, errNotFound
		}
		return uid, nil
	case "udp":
		// A datagram names its source freely: a reply to a remote
		// address reaches a socket of the node bound to any address on
		// that port. A udp client is one of the node only from an
		// address of the node.
		if !isNodeAddr(client.Addr()) {
			return 0, errNotFound
		}
		// The local port of the socket found is what tells the socket
		// of the client from the one of the server: a client on the
		// port of the server, gone once its query sent, would be found
		// as the server.
		if client.Port() == server.Port() {
			return 0, errNotFound
		}
		// The udp lookup is the one of a datagram delivery, its
		// addresses those of the datagram: the reply, from server to
		// client, reaches the socket of the client. A kernel reading the
		// fields the other way finds the socket of the server: the
		// local port of the answer tells them apart.
		uid, _, port, err := lookupBothFamilies(unix.IPPROTO_UDP, server, client)
		if err == nil && port == client.Port() {
			return uid, nil
		}
		uid, _, port, err = lookupBothFamilies(unix.IPPROTO_UDP, client, server)
		if err != nil {
			return 0, err
		}
		if port != client.Port() {
			return 0, errNotFound
		}
		return uid, nil
	}
	return 0, fmt.Errorf("socket of %s: unsupported network", network)
}

// lookupBothFamilies looks the socket up as IPv4, then, an IPv4 address
// possibly held by an IPv6 socket, as IPv4-mapped IPv6.
func lookupBothFamilies(proto uint8, local, remote netip.AddrPort) (uint32, uint8, uint16, error) {
	uid, state, port, err := lookup(proto, local, remote)
	if !errors.Is(err, errNotFound) || !local.Addr().Unmap().Is4() {
		return uid, state, port, err
	}
	mapped := func(ap netip.AddrPort) netip.AddrPort {
		return netip.AddrPortFrom(netip.AddrFrom16(ap.Addr().Unmap().As16()), ap.Port())
	}
	return lookup(proto, mapped(local), mapped(remote))
}
