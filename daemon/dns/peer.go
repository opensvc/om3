package dns

import (
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"github.com/miekg/dns"

	"github.com/opensvc/om3/v3/util/socktable"
)

// The primary answers root and the nameserver of the node alone, the user of
// listener.dns_uid: the zones list the names and the addresses of the
// cluster, which a user of the node is not to read at once. The daemon reads
// the user of a client from the socket tables of the kernel, so a client not
// in them, as one on another host or in a network namespace of its own, is
// refused too.

var (
	// peerOwners returns the uids owning the sockets a client queries
	// from. A variable for the tests.
	peerOwners = socktable.Owners

	// refusalLogInterval is the least delay between two logs of the
	// refusal of a same user.
	refusalLogInterval = time.Minute
)

type (
	// refusalLog says the refused users of the primary, each at most once
	// per refusalLogInterval.
	refusalLog struct {
		mu   sync.Mutex
		last map[string]time.Time
	}
)

// peerAllowed says whether the client of w is root or the nameserver of the
// node, logging the refusal of any other.
func (t *Manager) peerAllowed(w dns.ResponseWriter) bool {
	network := "tcp"
	if _, ok := w.LocalAddr().(*net.UDPAddr); ok {
		network = "udp"
	}
	client, err := netip.ParseAddrPort(w.RemoteAddr().String())
	if err != nil {
		t.refusals.say(t, "?", "", err.Error())
		return false
	}
	server, err := netip.ParseAddrPort(w.LocalAddr().String())
	if err != nil {
		t.refusals.say(t, client.Addr().String(), "", err.Error())
		return false
	}
	uids, err := peerOwners(network, client, server)
	if err != nil {
		t.refusals.say(t, client.Addr().String(), "", err.Error())
		return false
	}
	if len(uids) == 0 {
		t.refusals.say(t, client.Addr().String(), "", fmt.Sprintf("%s %s: no socket of the node sends it: a client on another host, in a network namespace of its own, or gone, as one waiting while the daemon restarted", network, client))
		return false
	}
	allowed := uint32(t.primaryUID.Load())
	for _, uid := range uids {
		if uid != 0 && uid != allowed {
			t.refusals.say(t, client.Addr().String(), strconv.FormatUint(uint64(uid), 10), fmt.Sprintf("%s %s", network, client))
			return false
		}
	}
	return true
}

// say logs the refusal of a query from addr, by the user uid when known, at
// most once per refusalLogInterval for a same user and address.
func (r *refusalLog) say(t *Manager, addr, uid, reason string) {
	k := addr + " " + uid
	now := time.Now()
	r.mu.Lock()
	if r.last == nil {
		r.last = make(map[string]time.Time)
	}
	last, ok := r.last[k]
	if ok && now.Sub(last) < refusalLogInterval {
		r.mu.Unlock()
		return
	}
	for key, at := range r.last {
		if now.Sub(at) >= refusalLogInterval {
			delete(r.last, key)
		}
	}
	r.last[k] = now
	r.mu.Unlock()
	switch {
	case uid != "":
		t.log.Infof("refuse the zones to uid %s, %s: neither root nor listener.dns_uid", uid, reason)
	default:
		t.log.Infof("refuse the zones to %s: %s", addr, reason)
	}
}
