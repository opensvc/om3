package resip

import (
	"context"
	"fmt"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/miekg/dns"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/util/netif"
	"github.com/opensvc/om3/v3/util/plog"
)

func SplitDevLabel(s string) (string, string) {
	before, after, _ := strings.Cut(s, ":")
	return before, after
}

// dnsQueryTimeout bounds a query to a nameserver: one not answering within
// it is one a resolver moves past too. A variable for the tests.
var dnsQueryTimeout = 2 * time.Second

// peerSettle is how long the peers are given to answer the record, once the
// nameservers of the node answer it: the time it takes to reach them. A
// variable for the tests.
var peerSettle = 5 * time.Second

// dnsAnswer is what a nameserver answers to the query of the record.
type dnsAnswer int

const (
	// dnsNoAnswer is a nameserver not answering, or failing, as with
	// SERVFAIL: a resolver asks the next one.
	dnsNoAnswer dnsAnswer = iota

	// dnsNotYet is a nameserver answering without the address, as with
	// NXDOMAIN: a resolver stops there, and the name does not resolve.
	dnsNotYet

	// dnsHasRecord is a nameserver answering the address.
	dnsHasRecord
)

func (t dnsAnswer) String() string {
	switch t {
	case dnsNotYet:
		return "answers without the address"
	case dnsHasRecord:
		return "answers the address"
	default:
		return "does not answer"
	}
}

// queryDNS asks the nameserver for the record of the address of name, the
// name absolute, so no search list applies. A variable for the tests.
var queryDNS = func(ctx context.Context, nameserver, name string, addr net.IP) dnsAnswer {
	qtype := dns.TypeA
	if addr.To4() == nil {
		qtype = dns.TypeAAAA
	}
	m := new(dns.Msg)
	m.SetQuestion(dns.Fqdn(name), qtype)
	c := &dns.Client{Timeout: dnsQueryTimeout}
	ctx, cancel := context.WithTimeout(ctx, dnsQueryTimeout)
	defer cancel()
	r, _, err := c.ExchangeContext(ctx, m, net.JoinHostPort(nameserver, "53"))
	if err != nil || r == nil {
		return dnsNoAnswer
	}
	switch r.Rcode {
	case dns.RcodeSuccess:
		for _, rr := range r.Answer {
			switch v := rr.(type) {
			case *dns.A:
				if v.A.Equal(addr) {
					return dnsHasRecord
				}
			case *dns.AAAA:
				if v.AAAA.Equal(addr) {
					return dnsHasRecord
				}
			}
		}
		return dnsNotYet
	case dns.RcodeNameError:
		return dnsNotYet
	default:
		return dnsNoAnswer
	}
}

// statusPoster is an object posting its instance status to the daemon.
type statusPoster interface {
	FreshStatus(context.Context) (instance.Status, error)
}

// WaitDNSRecord waits until name resolves to addr on the nameservers of the
// cluster, the ones a resolver of the node, or of a container, asks in turn:
// an app or a container started after the address, binding a listener on the
// name of the object, finds it.
//
// The record is the one the daemons publish from the instance status, posted
// first: the start posts it once every resource is started, after this wait.
// A resolver asks the next nameserver only when one does not answer, so a
// nameserver answering is to answer the address, the nameservers not
// answering left aside as a resolver leaves them, and asked again at each
// pass.
//
// The nameservers the node runs, the addresses of cluster.dns an interface of
// the host holds, are the ones its containers ask first: once those
// answering answer the address, the peers are given peerSettle to answer it
// too, the time the record takes to reach them, counted again when the
// record leaves the nameservers of the node and comes back, and a peer still answering
// without it, as one whose daemon is down serving the zone it held, is
// warned about, the start going on. With no nameserver of the node
// answering, every nameserver answering is to answer the address.
//
// The start fails when the wait ends without, which no nameserver answering
// at all, or the daemon down, makes it do: the name would not resolve for
// what starts next.
func WaitDNSRecord(ctx context.Context, timeout *time.Duration, name string, nameservers []string, addr net.IP, obj any) error {
	if timeout == nil || *timeout == 0 || len(nameservers) == 0 || name == "" {
		return nil
	}
	if addr == nil {
		return fmt.Errorf("wait for the %s record: the address is unknown", name)
	}
	logger := plog.Ctx(ctx)
	if o, ok := obj.(statusPoster); ok {
		if _, err := o.FreshStatus(ctx); err != nil {
			logger.Warnf("post the instance status for the daemons to publish the %s record: %s", name, err)
		}
	}
	limit := time.Now().Add(*timeout)
	local, _ := netif.SplitLocal(nameservers)
	logger.Infof("wait for the %s record of %s on the dns %s", name, addr, strings.Join(nameservers, " "))
	last := make(map[string]dnsAnswer)
	var settled time.Time
	for {
		answering, missing := 0, make([]string, 0)
		localAnswering, localMissing := 0, 0
		for _, nameserver := range nameservers {
			answer := queryDNS(ctx, nameserver, name, addr)
			if prev, ok := last[nameserver]; !ok || prev != answer {
				logger.Infof("dns %s %s for %s", nameserver, answer, name)
				last[nameserver] = answer
			}
			isLocal := slices.Contains(local, nameserver)
			switch answer {
			case dnsHasRecord:
				answering++
				if isLocal {
					localAnswering++
				}
			case dnsNotYet:
				answering++
				missing = append(missing, nameserver)
				if isLocal {
					localAnswering++
					localMissing++
				}
			}
		}
		if answering > 0 && len(missing) == 0 {
			return nil
		}
		if localAnswering > 0 && localMissing == 0 {
			if settled.IsZero() {
				settled = time.Now()
			} else if time.Since(settled) >= peerSettle {
				logger.Warnf("dns %s answer without the %s record of %s, the dns of the node answering it: go on", strings.Join(missing, " "), name, addr)
				return nil
			}
		} else {
			// The record left the nameservers of the node, or they
			// stopped answering: the peers are given peerSettle
			// again once it is back.
			settled = time.Time{}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Now().After(limit) {
			if localAnswering > 0 && localMissing == 0 {
				logger.Warnf("dns %s answer without the %s record of %s, the dns of the node answering it: go on", strings.Join(missing, " "), name, addr)
				return nil
			}
			if answering == 0 {
				return fmt.Errorf("timeout waiting for the %s record: no dns of %s answers", name, strings.Join(nameservers, " "))
			}
			return fmt.Errorf("timeout waiting for the %s record of %s: dns %s answer without it", name, addr, strings.Join(missing, " "))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}
