package dns

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"github.com/opensvc/om3/v3/util/socktable"
)

// The primary answers root and the nameserver of the node alone, the user of
// listener.dns_uid: the zones list the names and the addresses of the
// cluster, which a user of the node is not to read at once. The daemon asks
// the kernel the user of a client, so a client the node holds no socket of,
// as one on another host or in a network namespace of its own, is refused
// too. A tcp client is checked as its connection is accepted, a refused one
// closed at once, so no other user holds a connection, and a udp one at each
// datagram, as it is read, a refused one dropped before it is parsed and
// answered nothing, a query of a type the primary refuses included: a
// refusal costs the daemon a lookup of a socket, and nothing more.

var (
	// peerOwners returns the uids owning the sockets a client queries
	// from. A variable for the tests.
	peerOwners = socktable.Owners

	// refusalLogInterval is the least delay between two logs of the
	// refusal of a same user.
	refusalLogInterval = time.Minute

	// refusalLogKeys is the count of users the refusal log tells apart in
	// an interval, the others said together.
	refusalLogKeys = 64

	// refusedTTL is how long a udp client refused is refused again without
	// a lookup of its socket: a user flooding the port from a socket costs
	// the daemon a lookup per refusedTTL. An allowed client is never
	// remembered, a port possibly taken by another process the next
	// moment.
	refusedTTL = time.Second

	// refusedMax is the count of udp clients refused remembered at once.
	refusedMax = 4096
)

type (
	// refusalLog says the refused users of the primary, each at most once
	// per refusalLogInterval.
	refusalLog struct {
		mu   sync.Mutex
		last map[string]time.Time
	}

	// refusedCache are the udp clients recently refused.
	refusedCache struct {
		mu sync.Mutex
		m  map[netip.AddrPort]time.Time
	}

	// peerListener is a tcp listener of the primary accepting the
	// connections of root and the nameserver of the node alone, closing
	// the others at once.
	peerListener struct {
		net.Listener
		t *Manager
	}

	// peerPacketConn is the udp socket of the primary, returning the
	// datagrams of root and the nameserver of the node alone, dropping the
	// others as it reads them.
	peerPacketConn struct {
		net.PacketConn
		t *Manager
	}
)

// ReadFrom returns the next datagram of root or of the nameserver of the
// node, the ones of any other client dropped unread by the dns server, which
// parses a datagram only once returned.
func (c peerPacketConn) ReadFrom(b []byte) (int, net.Addr, error) {
	for {
		n, addr, err := c.PacketConn.ReadFrom(b)
		if err != nil {
			return n, addr, err
		}
		client, err1 := netip.ParseAddrPort(addr.String())
		server, err2 := netip.ParseAddrPort(c.PacketConn.LocalAddr().String())
		if err := errors.Join(err1, err2); err != nil {
			c.t.refusals.say(c.t, "", fmt.Sprintf("udp %s: %s", addr, err))
			continue
		}
		if c.t.udpPeerAllowed(client, server) {
			return n, addr, nil
		}
	}
}

// Accept returns the next connection of root or of the nameserver of the
// node.
func (l peerListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return c, err
		}
		client, err1 := netip.ParseAddrPort(c.RemoteAddr().String())
		server, err2 := netip.ParseAddrPort(c.LocalAddr().String())
		if err := errors.Join(err1, err2); err != nil {
			l.t.refusals.say(l.t, "", fmt.Sprintf("tcp %s: %s", c.RemoteAddr(), err))
			_ = c.Close()
			continue
		}
		if l.t.peerAllowed("tcp", client, server) {
			return c, nil
		}
		_ = c.Close()
	}
}

// peerAllowed says whether the client at client querying server over network
// is root or the nameserver of the node, logging the refusal of any other.
func (t *Manager) peerAllowed(network string, client, server netip.AddrPort) bool {
	uids, err := peerOwners(network, client, server)
	if err != nil {
		t.refusals.say(t, "", fmt.Sprintf("%s %s: %s", network, client, err))
		return false
	}
	if len(uids) == 0 {
		t.refusals.say(t, "", fmt.Sprintf("%s %s: no socket of the node sends it: a client on another host, in a network namespace of its own, or gone, as one waiting while the daemon restarted", network, client))
		return false
	}
	// compared as read, not cast to an uid: a value out of the range of
	// the uids, as in a configuration edited by hand, allows no one
	allowed := t.primaryUID.Load()
	for _, uid := range uids {
		if uid != 0 && int64(uid) != allowed {
			t.refusals.say(t, strconv.FormatUint(uint64(uid), 10), fmt.Sprintf("%s %s", network, client))
			return false
		}
	}
	return true
}

// refused says whether the client was refused less than refusedTTL ago.
func (c *refusedCache) refused(client netip.AddrPort, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	at, ok := c.m[client]
	return ok && now.Sub(at) < refusedTTL
}

// add records the refusal of the client.
func (c *refusedCache) add(client netip.AddrPort, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil || len(c.m) >= refusedMax {
		c.m = make(map[netip.AddrPort]time.Time)
	}
	c.m[client] = now
}

// udpPeerAllowed says whether the udp client is root or the nameserver of the
// node, a client refused less than refusedTTL ago refused without a lookup.
func (t *Manager) udpPeerAllowed(client, server netip.AddrPort) bool {
	now := time.Now()
	if t.refusedClients.refused(client, now) {
		return false
	}
	if t.peerAllowed("udp", client, server) {
		return true
	}
	t.refusedClients.add(client, now)
	return false
}

// say logs the refusal of a query, by the user uid, empty when not known, at
// most once per refusalLogInterval for a same user, and for refusalLogKeys
// users at most: a user may send from any address of the loopback.
func (r *refusalLog) say(t *Manager, uid, detail string) {
	k := uid
	now := time.Now()
	r.mu.Lock()
	if r.last == nil {
		r.last = make(map[string]time.Time)
	}
	for key, at := range r.last {
		if now.Sub(at) >= refusalLogInterval {
			delete(r.last, key)
		}
	}
	if _, ok := r.last[k]; !ok && len(r.last) >= refusalLogKeys {
		k = "*"
	}
	if _, ok := r.last[k]; ok {
		r.mu.Unlock()
		return
	}
	r.last[k] = now
	r.mu.Unlock()
	switch {
	case k == "*":
		t.log.Infof("refuse the zones to more users, said once per %s: %s", refusalLogInterval, detail)
	case uid != "":
		t.log.Infof("refuse the zones to uid %s, %s: neither root nor listener.dns_uid", uid, detail)
	default:
		t.log.Infof("refuse the zones: %s", detail)
	}
}
