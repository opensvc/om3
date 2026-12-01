package resip

import (
	"context"
	"net"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/util/netif"
)

type fakePoster struct{ posted int }

func (t *fakePoster) FreshStatus(context.Context) (instance.Status, error) {
	t.posted++
	return instance.Status{}, nil
}

// fakeDNS answers per nameserver, the answers of a nameserver changing at
// each query, the last one kept.
func fakeDNS(t *testing.T, answers map[string][]dnsAnswer) {
	t.Helper()
	var mu sync.Mutex
	prev := queryDNS
	queryDNS = func(_ context.Context, nameserver, _ string, _ net.IP) dnsAnswer {
		mu.Lock()
		defer mu.Unlock()
		l := answers[nameserver]
		if len(l) == 0 {
			return dnsNoAnswer
		}
		a := l[0]
		if len(l) > 1 {
			answers[nameserver] = l[1:]
		}
		return a
	}
	t.Cleanup(func() { queryDNS = prev })
}

// The wait posts the instance status, for the daemons to publish the record,
// then ends once every nameserver answering answers the address, a
// nameserver answering NXDOMAIN waited for, one not answering left aside.
// It fails when the time is up, as when no nameserver answers: what starts
// next would not resolve the name.
func TestWaitDNSRecord(t *testing.T) {
	addr := net.ParseIP("10.0.0.5")
	timeout := 2 * time.Second
	ctx := context.Background()

	fakeDNS(t, map[string][]dnsAnswer{"n1": {dnsNotYet, dnsNotYet, dnsHasRecord}, "n2": {dnsHasRecord}, "n3": {dnsNoAnswer}})
	poster := &fakePoster{}
	require.NoError(t, WaitDNSRecord(ctx, &timeout, "svc1.ns1.svc.c1", []string{"n1", "n2", "n3"}, addr, poster))
	assert.Equal(t, 1, poster.posted)

	short := 400 * time.Millisecond
	fakeDNS(t, map[string][]dnsAnswer{"n1": {dnsNotYet}, "n2": {dnsHasRecord}})
	err := WaitDNSRecord(ctx, &short, "svc1.ns1.svc.c1", []string{"n1", "n2"}, addr, nil)
	assert.ErrorContains(t, err, "dns n1 answer without it")

	fakeDNS(t, map[string][]dnsAnswer{})
	err = WaitDNSRecord(ctx, &short, "svc1.ns1.svc.c1", []string{"n1", "n2"}, addr, nil)
	assert.ErrorContains(t, err, "no dns of n1 n2 answers")

	zero := time.Duration(0)
	assert.NoError(t, WaitDNSRecord(ctx, &zero, "svc1.ns1.svc.c1", []string{"n1"}, addr, nil), "no wait asked")
}

// fakeLocal makes the nameservers named the ones the node runs.
func fakeLocal(t *testing.T, local ...string) {
	t.Helper()
	prev := netif.IsLocalAddr
	netif.IsLocalAddr = func(s string) bool { return slices.Contains(local, s) }
	t.Cleanup(func() { netif.IsLocalAddr = prev })
}

// With a nameserver of the node, which its containers ask first, the wait
// ends once it answers the address and the peers had peerSettle to answer
// it: a peer still answering without it, as one whose daemon is down, is
// warned about, and does not fail the start. The nameserver of the node
// answering without the address does.
func TestWaitDNSRecordOnTheNodeNameserver(t *testing.T) {
	addr := net.ParseIP("10.0.0.5")
	ctx := context.Background()
	prev := peerSettle
	peerSettle = 300 * time.Millisecond
	t.Cleanup(func() { peerSettle = prev })
	fakeLocal(t, "n1")

	timeout := 3 * time.Second
	fakeDNS(t, map[string][]dnsAnswer{"n1": {dnsHasRecord}, "n2": {dnsNotYet}, "n3": {dnsHasRecord}})
	begin := time.Now()
	require.NoError(t, WaitDNSRecord(ctx, &timeout, "svc1.ns1.svc.c1", []string{"n1", "n2", "n3"}, addr, nil))
	assert.Less(t, time.Since(begin), 2*time.Second, "a peer without the record does not hold the start past peerSettle")

	fakeDNS(t, map[string][]dnsAnswer{"n1": {dnsHasRecord}, "n2": {dnsNotYet, dnsHasRecord}})
	require.NoError(t, WaitDNSRecord(ctx, &timeout, "svc1.ns1.svc.c1", []string{"n1", "n2"}, addr, nil), "a peer catching up")

	short := 400 * time.Millisecond
	fakeDNS(t, map[string][]dnsAnswer{"n1": {dnsNotYet}, "n2": {dnsHasRecord}})
	err := WaitDNSRecord(ctx, &short, "svc1.ns1.svc.c1", []string{"n1", "n2"}, addr, nil)
	assert.ErrorContains(t, err, "dns n1 answer without it", "the nameserver of the node without the record")

	fakeDNS(t, map[string][]dnsAnswer{"n1": {dnsNoAnswer}, "n2": {dnsHasRecord}, "n3": {dnsHasRecord}})
	require.NoError(t, WaitDNSRecord(ctx, &timeout, "svc1.ns1.svc.c1", []string{"n1", "n2", "n3"}, addr, nil), "the nameserver of the node not answering, the peers are asked")

	// The record leaving the nameserver of the node and coming back, the
	// peers are given peerSettle again: one more pass, the passes 300ms
	// apart as peerSettle.
	fakeDNS(t, map[string][]dnsAnswer{"n1": {dnsHasRecord, dnsNotYet, dnsNotYet, dnsHasRecord}, "n2": {dnsNotYet}})
	queries := 0
	fake := queryDNS
	queryDNS = func(ctx context.Context, nameserver, name string, addr net.IP) dnsAnswer {
		if nameserver == "n1" {
			queries++
		}
		return fake(ctx, nameserver, name, addr)
	}
	require.NoError(t, WaitDNSRecord(ctx, &timeout, "svc1.ns1.svc.c1", []string{"n1", "n2"}, addr, nil))
	assert.Equal(t, 5, queries, "the peers given peerSettle once the record is back")
}
