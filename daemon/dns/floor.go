package dns

import (
	"context"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/miekg/dns"
)

// The nameserver of the node keeps the copy of a zone whose serial is the
// higher, in the arithmetic of RFC 1982, and a primary answering a lower
// serial renews that copy rather than replacing it: a serial going back
// leaves the nameserver serving a stale zone for as long as the daemon
// answers. The serials can go back when the file of the counter is lost, its
// last reservation not written, or when another program answered on the port
// of the primary while the daemon was down. So, each time the primary binds
// its port, the daemon asks the nameserver of the node the serial of each
// zone it holds, raises the counter past the highest, and gives every zone a
// new serial. The zones are not served complete before the first answer.

type (
	// cmdNameserverSerials tells the manager the serials of the zones the
	// nameserver of the node holds.
	cmdNameserverSerials struct {
		serials map[string]uint32
	}
)

var (
	// askSerial returns the serial of the zone the nameserver at target,
	// address:port, holds, asked from the loopback. A variable for the
	// tests.
	askSerial = func(ctx context.Context, zone, target string) (uint32, error) {
		m := new(dns.Msg)
		m.SetQuestion(zone, dns.TypeSOA)
		m.RecursionDesired = false
		c := &dns.Client{
			Timeout: time.Second,
			Dialer:  &net.Dialer{Timeout: time.Second, LocalAddr: &net.UDPAddr{IP: net.ParseIP(loopbackFor(target))}},
		}
		r, _, err := c.ExchangeContext(ctx, m, target)
		if err != nil {
			return 0, err
		}
		if r.Rcode != dns.RcodeSuccess {
			return 0, fmt.Errorf("%s", dns.RcodeToString[r.Rcode])
		}
		for _, rr := range r.Answer {
			if soa, ok := rr.(*dns.SOA); ok && strings.EqualFold(soa.Hdr.Name, zone) {
				return soa.Serial, nil
			}
		}
		return 0, fmt.Errorf("no SOA in the answer")
	}

	// askSerialConcurrency is the count of zones asked at once.
	askSerialConcurrency = 16
)

// loopbackFor returns the loopback address of the family of the address of
// target, address:port.
func loopbackFor(target string) string {
	host, _, _ := net.SplitHostPort(target)
	if ip := net.ParseIP(host); ip != nil && ip.To4() == nil {
		return "::1"
	}
	return "127.0.0.1"
}

// serialAfter says whether the serial a comes after b, in the arithmetic of
// RFC 1982.
func serialAfter(a, b uint32) bool {
	return a != b && a-b < 1<<31
}

// askNameserverSerials asks the nameserver of the node the serials of the
// zones served, apart from the manager loop, and tells the manager the
// answers.
func (t *Manager) askNameserverSerials(ctx context.Context) {
	zones := t.servedZones()
	targets := t.notifyTargets()
	cmdC := t.cmdC
	go func() {
		serials := make(map[string]uint32)
		var mu sync.Mutex
		var wg sync.WaitGroup
		sem := make(chan struct{}, askSerialConcurrency)
		for _, zone := range zones {
			for _, target := range targets {
				wg.Add(1)
				sem <- struct{}{}
				go func(zone, target string) {
					defer wg.Done()
					defer func() { <-sem }()
					s, err := askSerial(ctx, zone, target)
					if err != nil {
						return
					}
					mu.Lock()
					if v, ok := serials[zone]; !ok || serialAfter(s, v) {
						serials[zone] = s
					}
					mu.Unlock()
				}(zone, target)
			}
		}
		wg.Wait()
		select {
		case cmdC <- cmdNameserverSerials{serials: serials}:
		case <-ctx.Done():
		}
	}()
}

// onCmdNameserverSerials raises the counter of the serials past the serials
// the nameserver of the node holds, and gives every zone a new serial when
// one of them was not behind it.
func (t *Manager) onCmdNameserverSerials(c cmdNameserverSerials) {
	defer func() {
		if !t.nameserverAsked {
			t.nameserverAsked = true
			t.checkComplete(time.Now())
		}
	}()
	var highest uint32
	found := false
	for zone, s := range c.serials {
		if s == t.zoneSerial(zone) || serialAfter(t.zoneSerial(zone), s) {
			continue
		}
		if !found || serialAfter(s, highest) {
			highest, found = s, true
		}
	}
	if !found {
		return
	}
	t.log.Warnf("the nameserver of the node holds a zone serial %d, not behind the zones served: give every zone a serial past it", highest)
	if serialAfter(highest, t.serial) {
		t.serial = highest
		if !serialAfter(t.serialReserved, highest) {
			t.reserveSerials(highest)
		}
	}
	t.markAllDirty()
	t.flushDirtyZones()
}
