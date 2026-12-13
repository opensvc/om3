package dns

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"net/netip"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/daemon/daemonsubsystem"
	"github.com/opensvc/om3/v3/daemon/discovered"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/dnsname"
	"github.com/opensvc/om3/v3/util/plog"
)

// primaryManager returns a manager serving the cluster zone and a reverse
// zone, its serials loaded, its zones complete.
func primaryManager(t *testing.T) *Manager {
	t.Helper()
	testhelper.Setup(t)
	m := dnsManager(t)
	m.clusterConfig.DNS = []string{"10.29.0.11"}
	m.clusterConfig.Listener.DNSUID = os.Getuid()
	prev := reverseZonesOf
	reverseZonesOf = func(cluster.Config, *plog.Logger) []string { return []string{"100.10.in-addr.arpa"} }
	t.Cleanup(func() { reverseZonesOf = prev })
	m.setClusterRecords()
	m.loadSerial()
	m.flushDirtyZones()
	m.nameserverAsked = true
	m.status.CompletedAt = time.Now()
	return m
}

// The serial grows by one at each change, never stays behind the time, and
// a manager started again starts past the values reserved on disk.
func TestTheSerialNeverGoesBack(t *testing.T) {
	testhelper.Setup(t)
	m := dnsManager(t)
	// The time of the load, read before it: the serial is not behind it.
	// Read after it, past the synced write of the reserve, the clock may
	// have moved on to the next second on a slow disk.
	before := uint32(time.Now().Unix())
	m.loadSerial()
	first := m.serial
	assert.GreaterOrEqual(t, first, before)
	a := m.nextSerial()
	b := m.nextSerial()
	assert.Less(t, a, b)

	future := uint32(time.Now().Unix()) + 1_000_000
	buf := make([]byte, 4)
	binary.BigEndian.PutUint32(buf, future)
	require.NoError(t, os.WriteFile(serialFile(), buf, 0o644))
	restarted := dnsManager(t)
	restarted.loadSerial()
	assert.GreaterOrEqual(t, restarted.serial, future, "past the values reserved")

	reserved := restarted.serialReserved
	for i := uint32(0); i <= serialReserve; i++ {
		restarted.nextSerial()
	}
	assert.Greater(t, restarted.serialReserved, reserved, "a new block reserved once one is used")
}

// A record changed gives its zone, and its zone only, a new serial.
func TestARecordChangeGivesItsZoneANewSerial(t *testing.T) {
	m := primaryManager(t)
	clusterZone, reverseZone := "cluster1.", "100.10.in-addr.arpa."
	assert.Equal(t, clusterZone, m.zoneOfName("web.ns1.svc.cluster1."))
	assert.Equal(t, reverseZone, m.zoneOfName("7.0.100.10.in-addr.arpa."))
	assert.Empty(t, m.zoneOfName("example.com."))

	before, beforeReverse := m.zoneSerial(clusterZone), m.zoneSerial(reverseZone)
	m.addIndexRecord(Record{Name: "web.ns1.svc.cluster1.", Type: "A", TTL: 60, Content: "10.100.0.7"})
	m.flushDirtyZones()
	assert.Greater(t, m.zoneSerial(clusterZone), before)
	assert.Equal(t, beforeReverse, m.zoneSerial(reverseZone))
}

// The records of an instance staged again the same, as at each update of
// its status, keep the serial of their zone: the nameservers have nothing to
// transfer.
func TestRecordsStagedAgainTheSameKeepTheSerial(t *testing.T) {
	m := primaryManager(t)
	zone := "cluster1."
	key := stateKey{path: "ns1/svc/web", node: "node1"}
	records := func() map[recordKey]Record {
		r := Record{Name: "web.ns1.svc.cluster1.", Type: "A", TTL: 60, Content: "10.100.0.7"}
		return map[recordKey]Record{r.Key(): r}
	}
	m.setStateRecords(key, records())
	m.flushDirtyZones()
	serial := m.zoneSerial(zone)

	m.setStateRecords(key, records())
	m.flushDirtyZones()
	assert.Equal(t, serial, m.zoneSerial(zone), "the same records")

	r := Record{Name: "web.ns1.svc.cluster1.", Type: "A", TTL: 60, Content: "10.100.0.8"}
	m.setStateRecords(key, map[recordKey]Record{r.Key(): r})
	m.flushDirtyZones()
	assert.Greater(t, m.zoneSerial(zone), serial, "a record changed")
	assert.Equal(t, []Record{r}, m.nameIndex["web.ns1.svc.cluster1."])
}

// The zone of a name is found without building the list of the zones served
// again, asked as it is for every record indexed, and the list follows a
// change of the zone of the cluster.
func TestTheZoneOfANameIsFoundWithoutAllocating(t *testing.T) {
	m := primaryManager(t)
	allocs := testing.AllocsPerRun(100, func() { m.zoneOfName("web.ns1.svc.cluster1.") })
	assert.Zero(t, allocs)
	m.clusterConfig.DNSZone = "cluster2"
	assert.Equal(t, "cluster2.", m.zoneOfName("web.ns1.svc.cluster2."))
	assert.Empty(t, m.zoneOfName("web.ns1.svc.cluster1."))
}

// A cluster.dns_zone written with capitals is served, its names in lower
// case, as the names asked are compared.
func TestAZoneWithCapitalsIsServed(t *testing.T) {
	m := primaryManager(t)
	m.clusterConfig.DNSZone = "Prod1.Example.com"
	m.setClusterRecords()
	m.markAllDirty()
	m.flushDirtyZones()
	assert.Equal(t, "prod1.example.com.", m.zoneOfName("web.ns1.svc.Prod1.Example.com."))
	assert.Equal(t, dns.RcodeSuccess, m.primaryAnswerOf("Prod1.Example.com.", dns.TypeSOA).rcode)
	assert.Equal(t, dns.RcodeSuccess, m.primaryAnswerOf("prod1.example.com.", dns.TypeSOA).rcode)
}

// The primary answers the SOA of a served zone, with its serial, and its
// records for a transfer, refuses any other query, and every query until
// the zones are complete.
func TestThePrimaryAnswers(t *testing.T) {
	m := primaryManager(t)
	m.addIndexRecord(Record{Name: "web.ns1.svc.cluster1.", Type: "A", TTL: 60, Content: "10.100.0.7"})
	m.flushDirtyZones()

	a := m.primaryAnswerOf("cluster1.", dns.TypeSOA)
	require.Equal(t, dns.RcodeSuccess, a.rcode)
	assert.Equal(t, m.zoneSerial("cluster1."), a.soa.(*dns.SOA).Serial)

	a = m.primaryAnswerOf("cluster1.", dns.TypeAXFR)
	require.Equal(t, dns.RcodeSuccess, a.rcode)
	names := make([]string, 0)
	for _, rr := range a.records {
		names = append(names, rr.Header().Name)
	}
	assert.Contains(t, names, "web.ns1.svc.cluster1.")
	assert.Contains(t, names, "ns1.cluster1.")
	assert.NotContains(t, names, "100.10.in-addr.arpa.", "another zone")

	assert.Equal(t, dns.RcodeRefused, m.primaryAnswerOf("web.ns1.svc.cluster1.", dns.TypeA).rcode, "a lookup")
	assert.Equal(t, dns.RcodeRefused, m.primaryAnswerOf("example.com.", dns.TypeSOA).rcode, "a zone not served")
	m.status.CompletedAt = time.Time{}
	assert.Equal(t, dns.RcodeRefused, m.primaryAnswerOf("cluster1.", dns.TypeSOA).rcode, "zones not complete")
}

// primaryRun is a manager loop answering the primary queries and recording
// the states of its listener, and the listener serving, until the test ends.
type primaryRun struct {
	mu      sync.Mutex
	primary string
	err     string
}

func (r *primaryRun) state() (string, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.primary, r.err
}

// runPrimary starts the manager loop and the primary listener on addr, both
// stopped and waited for when the test ends, before its other cleanups.
func runPrimary(t *testing.T, m *Manager, addr string) *primaryRun {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	m.ctx = ctx
	m.cmdC = make(chan any)
	m.primaryAddrC = make(chan string, 1)
	run := &primaryRun{}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case i := <-m.cmdC:
				switch c := i.(type) {
				case cmdPrimary:
					m.onCmdPrimary(c)
				case cmdPrimaryState:
					run.mu.Lock()
					run.primary, run.err = c.addr, ""
					if c.err != nil {
						run.primary, run.err = "", c.err.Error()
					}
					run.mu.Unlock()
				}
			}
		}
	}()
	go func() {
		defer wg.Done()
		m.runPrimary(ctx)
	}()
	m.primaryUID.Store(int64(m.clusterConfig.Listener.DNSUID))
	m.primaryAddrC <- addr
	t.Cleanup(func() {
		cancel()
		wg.Wait()
	})
	return run
}

// freePort returns a tcp and udp port free on the loopback.
func freePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close())
	return addr
}

// A nameserver transfers the zone from the primary over tcp, and asks its
// SOA over udp.
func TestANameserverTransfersTheZone(t *testing.T) {
	m := primaryManager(t)
	m.addIndexRecord(Record{Name: "web.ns1.svc.cluster1.", Type: "A", TTL: 60, Content: "10.100.0.7"})
	m.flushDirtyZones()
	addr := freePort(t)
	runPrimary(t, m, addr)

	c := &dns.Client{Timeout: time.Second}
	q := new(dns.Msg)
	q.SetQuestion("cluster1.", dns.TypeSOA)
	var r *dns.Msg
	require.Eventually(t, func() bool {
		var err error
		r, _, err = c.Exchange(q, addr)
		return err == nil
	}, 3*time.Second, 50*time.Millisecond)
	require.Len(t, r.Answer, 1)
	assert.Equal(t, m.zoneSerial("cluster1."), r.Answer[0].(*dns.SOA).Serial)

	tr := new(dns.Transfer)
	axfr := new(dns.Msg)
	axfr.SetAxfr("cluster1.")
	envelopes, err := tr.In(axfr, addr)
	require.NoError(t, err)
	names := make([]string, 0)
	for e := range envelopes {
		require.NoError(t, e.Error)
		for _, rr := range e.RR {
			names = append(names, rr.Header().Name)
		}
	}
	assert.Contains(t, names, "web.ns1.svc.cluster1.")
	assert.Equal(t, "cluster1.", names[0], "the SOA first")
	assert.Equal(t, "cluster1.", names[len(names)-1], "the SOA last")
}

// The primary answers root and the user of listener.dns_uid, and answers
// nothing to any other user of the node, nor to a client not on the node: a
// udp query is dropped, a tcp connection closed as accepted.
func TestThePrimaryRefusesOtherUsers(t *testing.T) {
	m := primaryManager(t)
	m.clusterConfig.Listener.DNSUID = 64953
	var owners []uint32
	var mu sync.Mutex
	prev := peerOwners
	peerOwners = func(string, netip.AddrPort, netip.AddrPort) ([]uint32, error) {
		mu.Lock()
		defer mu.Unlock()
		return owners, nil
	}
	t.Cleanup(func() { peerOwners = prev })
	// started after the swap of peerOwners, stopped before its restore
	addr := freePort(t)
	run := runPrimary(t, m, addr)
	require.Eventually(t, func() bool { p, _ := run.state(); return p == addr }, 3*time.Second, 20*time.Millisecond)
	ask := func(network string, uids ...uint32) (int, error) {
		mu.Lock()
		owners = uids
		mu.Unlock()
		c := &dns.Client{Net: network, Timeout: 300 * time.Millisecond}
		q := new(dns.Msg)
		q.SetQuestion("cluster1.", dns.TypeSOA)
		r, _, err := c.Exchange(q, addr)
		if err != nil {
			return 0, err
		}
		return r.Rcode, nil
	}
	for _, network := range []string{"udp", "tcp"} {
		rcode, err := ask(network, 64953)
		require.NoError(t, err, "%s: the nameserver of the node", network)
		assert.Equal(t, dns.RcodeSuccess, rcode, network)
		rcode, err = ask(network, 0)
		require.NoError(t, err, "%s: root", network)
		assert.Equal(t, dns.RcodeSuccess, rcode, network)
		_, err = ask(network, 1000)
		assert.Error(t, err, "%s: another user", network)
		_, err = ask(network)
		assert.Error(t, err, "%s: a client not on the node", network)
	}
	_, err := ask("udp", 64953, 1000)
	assert.Error(t, err, "a port another user also holds")

	// A query of a type the primary does not serve is refused to the
	// nameserver of the node, and answered nothing at all to another user:
	// its datagram is dropped before it is parsed.
	askA := func(uids ...uint32) (int, error) {
		mu.Lock()
		owners = uids
		mu.Unlock()
		c := &dns.Client{Net: "udp", Timeout: 300 * time.Millisecond}
		q := new(dns.Msg)
		q.SetQuestion("web.ns1.svc.cluster1.", dns.TypeA)
		r, _, err := c.Exchange(q, addr)
		if err != nil {
			return 0, err
		}
		return r.Rcode, nil
	}
	rcode, err := askA(64953)
	require.NoError(t, err, "the nameserver of the node")
	assert.Equal(t, dns.RcodeRefused, rcode)
	_, err = askA(1000)
	assert.Error(t, err, "another user gets no answer, not even a refusal")
}

// The zones are served on no port in a cluster naming no nameserver, nor
// with listener.dns_port negative: the configuration decides it, not the
// addresses the node holds.
func TestThePrimaryBindsOnlyForNameservers(t *testing.T) {
	m := primaryManager(t)
	m.clusterConfig.Listener.DNSPort = 335
	assert.Equal(t, "127.0.0.1:335", m.primaryAddr())
	assert.Empty(t, m.primaryOffReason())

	m.clusterConfig.DNS = nil
	assert.Empty(t, m.primaryAddr(), "cluster.dns names no nameserver")
	assert.Contains(t, m.primaryOffReason(), "cluster.dns")

	m.clusterConfig.DNS = []string{"10.29.0.11"}
	m.clusterConfig.Listener.DNSPort = -1
	assert.Empty(t, m.primaryAddr(), "listener.dns_port negative")
	assert.Contains(t, m.primaryOffReason(), "listener.dns_port")

	// the status says why
	m.ctx = context.Background()
	m.onCmdPrimaryState(cmdPrimaryState{addr: m.primaryAddr()})
	assert.Empty(t, m.status.Primary)
	assert.Equal(t, "listener.dns_port is negative", m.status.PrimaryError)
}

// An address the primary can not bind, as one another program holds, fails
// nothing: the error is said in the status, and the bind tried again.
func TestAPortHeldElsewhereFailsNothing(t *testing.T) {
	prev := primaryRetryInterval
	primaryRetryInterval = 100 * time.Millisecond
	t.Cleanup(func() { primaryRetryInterval = prev })
	m := primaryManager(t)
	held, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := held.LocalAddr().String()
	run := runPrimary(t, m, addr)
	require.Eventually(t, func() bool { _, e := run.state(); return e != "" }, 3*time.Second, 20*time.Millisecond)

	require.NoError(t, held.Close())
	require.Eventually(t, func() bool { p, _ := run.state(); return p == addr }, 3*time.Second, 20*time.Millisecond, "bound once freed")
}

// The zones are complete once every instance of the node posted its status
// since the daemon started, and every peer published its zones refreshed, or
// once node.rejoin_grace_period passed.
func TestTheZonesAreCompleteOnceEveryNodeRefreshed(t *testing.T) {
	m := primaryManager(t)
	m.status.CompletedAt = time.Time{}
	m.localhost = "node1"
	m.clusterConfig.Nodes = []string{"node1", "node2"}
	m.startedAt = time.Now()
	p := webPath
	t.Cleanup(func() { daemonsubsystem.DataDns.Unset("node2") })
	discovered.Reset()
	t.Cleanup(discovered.SetSettled)

	m.checkComplete(time.Now())
	assert.True(t, m.status.RefreshedAt.IsZero(), "no instance known, the discovery not settled")
	discovered.SetSettled()
	instance.ConfigData.Set(p, "node1", &instance.Config{})

	m.checkComplete(time.Now())
	assert.True(t, m.status.RefreshedAt.IsZero(), "the local instance not refreshed")

	update(m, &msgbus.InstanceStatusUpdated{Path: p, Node: "node1", Value: instance.Status{UpdatedAt: time.Now()}})
	m.checkComplete(time.Now())
	assert.False(t, m.status.RefreshedAt.IsZero(), "refreshed")
	assert.True(t, m.status.CompletedAt.IsZero(), "node2 not refreshed")

	daemonsubsystem.DataDns.Set("node2", &daemonsubsystem.Dns{RefreshedAt: time.Now()})
	m.checkComplete(time.Now())
	assert.False(t, m.status.CompletedAt.IsZero(), "complete")

	// node3 not heard from: past node.rejoin_grace_period, the zones are
	// complete when the records read at start hold its instances, else
	// once the delay the cluster forgets a node down passed, here the
	// heartbeats holding a peer stale after 4 minutes, as a relay one.
	prev := staleAfter
	staleAfter = func() time.Duration { return 4 * time.Minute }
	t.Cleanup(func() { staleAfter = prev })
	m = primaryManager(t)
	m.status.CompletedAt = time.Time{}
	m.localhost = "node1"
	m.clusterConfig.Nodes = []string{"node1", "node3"}
	m.startedAt = time.Now()
	m.checkComplete(time.Now().Add(defaultRejoinGracePeriod))
	assert.True(t, m.status.CompletedAt.IsZero(), "node3 neither heard from nor saved")
	m.checkComplete(time.Now().Add(m.forgetDelay()))
	assert.False(t, m.status.CompletedAt.IsZero(), "complete past the forget delay")

	m = primaryManager(t)
	m.status.CompletedAt = time.Time{}
	m.localhost = "node1"
	m.clusterConfig.Nodes = []string{"node1", "node3"}
	m.startedAt = time.Now()
	m.nodesSaved = map[string]struct{}{"node3": {}}
	m.checkComplete(time.Now().Add(defaultRejoinGracePeriod))
	assert.False(t, m.status.CompletedAt.IsZero(), "complete past node.rejoin_grace_period, node3 saved")

	// The heartbeats holding a peer stale sooner, the cluster forgets
	// node3 before node.rejoin_grace_period passes.
	staleAfter = func() time.Duration { return 15 * time.Second }
	m = primaryManager(t)
	m.status.CompletedAt = time.Time{}
	m.localhost = "node1"
	m.clusterConfig.Nodes = []string{"node1", "node3"}
	m.startedAt = time.Now()
	assert.Equal(t, 15*time.Second+defaultMaintenanceGracePeriod, m.forgetDelay())
	m.checkComplete(time.Now().Add(defaultRejoinGracePeriod))
	assert.False(t, m.status.CompletedAt.IsZero(), "complete past node.rejoin_grace_period, node3 forgotten")
}

// The records of the instances of the peers outlive a restart of the daemon:
// saved, read back at start, published as orphans until their node reports
// them, and ended past the forget delay for a node not heard from.
func TestTheRecordsOfThePeersOutliveARestart(t *testing.T) {
	m := primaryManager(t)
	m.localhost = "node1"
	m.clusterConfig.Nodes = []string{"node1", "node2"}
	daemonsubsystem.DataDns.Set("node2", &daemonsubsystem.Dns{RefreshedAt: time.Now()})
	t.Cleanup(func() { daemonsubsystem.DataDns.Unset("node2") })
	for _, nodename := range []string{"node1", "node2", "node9"} {
		update(m, &msgbus.InstanceStatusUpdated{
			Path: naming.Path{Name: "web", Namespace: "ns1", Kind: naming.KindSvc},
			Node: nodename,
			Value: instance.Status{
				Avail: status.Up,
				Resources: instance.ResourceStatuses{
					"ip#1": resource.Status{Status: status.Up, Info: map[string]any{resource.IPAddrInfoKey: "10.100.0.7"}},
				},
			},
		})
	}
	m.saveRecords()
	assert.False(t, m.stateChanged, "saved")

	restarted := dnsManager(t)
	restarted.localhost = "node1"
	restarted.clusterConfig = m.clusterConfig
	restarted.loadRecords()
	assert.Equal(t, []string{"10.100.0.7"}, aRecords(restarted, "web.ns1.svc.node2.node.cluster1."), "the instance of the peer")
	assert.Empty(t, aRecords(restarted, "web.ns1.svc.node1.node.cluster1."), "the local instance, which the node reports")
	assert.Empty(t, aRecords(restarted, "web.ns1.svc.node9.node.cluster1."), "a node out of the cluster")
	key := restarted.stateKey(naming.Path{Name: "web", Namespace: "ns1", Kind: naming.KindSvc}, "node2")
	assert.Contains(t, restarted.orphans, key)
	assert.Contains(t, restarted.nodesSaved, "node2")

	restarted.startedAt = time.Now()
	restarted.expireUnheardOrphans(time.Now().Add(restarted.forgetDelay() - time.Second))
	assert.Contains(t, restarted.orphans, key, "within the forget delay")
	restarted.expireUnheardOrphans(time.Now().Add(restarted.forgetDelay()))
	assert.NotContains(t, restarted.orphans, key, "past the forget delay")
	assert.Empty(t, aRecords(restarted, "web.ns1.svc.node2.node.cluster1."))
}

// A rename of cluster.dns_zone moves the records of the instances to the new
// zone, of a running daemon as of a daemon down at the rename: the records
// saved say the zone they were named under.
func TestARenameOfTheZoneMovesTheRecords(t *testing.T) {
	m := primaryManager(t)
	m.localhost = "node1"
	m.clusterConfig.Nodes = []string{"node1", "node2"}
	for _, nodename := range []string{"node1", "node2"} {
		update(m, &msgbus.InstanceStatusUpdated{
			Path: naming.Path{Name: "web", Namespace: "ns1", Kind: naming.KindSvc},
			Node: nodename,
			Value: instance.Status{
				Avail: status.Up,
				Resources: instance.ResourceStatuses{
					"ip#1": resource.Status{Status: status.Up, Info: map[string]any{resource.IPAddrInfoKey: "10.100.0.7"}},
				},
			},
		})
	}
	m.saveRecords()

	renamed := m.clusterConfig
	renamed.DNSZone = "prod1.example.com"
	m.onClusterConfigUpdated(&msgbus.ClusterConfigUpdated{Value: renamed})
	assert.Equal(t, []string{"10.100.0.7"}, aRecords(m, "web.ns1.svc.prod1.example.com."))
	assert.Equal(t, []string{"10.100.0.7"}, aRecords(m, "web.ns1.svc.node2.node.prod1.example.com."))
	for name, records := range m.nameIndex {
		for _, record := range records {
			assert.NotContains(t, name, "cluster1", name)
			assert.NotContains(t, record.Content, "cluster1.", name)
		}
	}

	restarted := dnsManager(t)
	restarted.localhost = "node1"
	restarted.clusterConfig = renamed
	restarted.loadRecords()
	assert.Equal(t, []string{"10.100.0.7"}, aRecords(restarted, "web.ns1.svc.node2.node.prod1.example.com."), "the records saved under the former zone")
	assert.Empty(t, aRecords(restarted, "web.ns1.svc.node2.node.cluster1."))
}

// A file of records older than the expiry of the zones is not read.
func TestOldRecordsAreNotRead(t *testing.T) {
	m := primaryManager(t)
	m.localhost = "node1"
	m.clusterConfig.Nodes = []string{"node1", "node2"}
	data := savedRecords{
		SavedAt: time.Now().Add(-2 * defaultExpire),
		Nodes:   []string{"node2"},
		Instances: []savedInstance{{Path: "ns1/svc/web", Node: "node2", Records: []Record{
			{Name: "web.ns1.svc.node2.node.cluster1.", Type: "A", TTL: 60, Content: "10.100.0.7"},
		}}},
	}
	b, err := json.Marshal(data)
	require.NoError(t, err)
	require.NoError(t, writeSynced(recordsFile(), b))
	m.loadRecords()
	assert.Empty(t, aRecords(m, "web.ns1.svc.node2.node.cluster1."))
	assert.Empty(t, m.nodesSaved)

	data.SavedAt = time.Now()
	data.Instances[0].Records = append(data.Instances[0].Records, Record{Name: "x y.cluster1.", Type: "A", TTL: 60, Content: "6.6.6.6"})
	b, err = json.Marshal(data)
	require.NoError(t, err)
	require.NoError(t, writeSynced(recordsFile(), b))
	m.loadRecords()
	assert.Equal(t, []string{"10.100.0.7"}, aRecords(m, "web.ns1.svc.node2.node.cluster1."))
	assert.Empty(t, aRecords(m, "x y.cluster1."), "a record of names not plain labels")

	// an expiry below the bounds, as edited by hand, keeps the records as
	// long as the SOA says
	m = primaryManager(t)
	m.localhost = "node1"
	m.clusterConfig.Nodes = []string{"node1", "node2"}
	m.clusterConfig.DNSExpire = 500 * time.Millisecond
	data.SavedAt = time.Now().Add(-30 * time.Second)
	b, err = json.Marshal(data)
	require.NoError(t, err)
	require.NoError(t, writeSynced(recordsFile(), b))
	m.loadRecords()
	assert.Equal(t, []string{"10.100.0.7"}, aRecords(m, "web.ns1.svc.node2.node.cluster1."))
}

// A hostname carrying the text of another record, or a zone file directive,
// publishes nothing: its record is refused for its names, and the transfer
// holds no record its text named. The names of the object stay published.
func TestAHostnameCanNotCarryAnotherRecord(t *testing.T) {
	for _, hostname := range []string{
		"victim.ns2.svc.cluster1. 60 IN A 6.6.6.6 ;",
		"$INCLUDE /etc/shadow",
		"a\tb",
		"web(1)",
	} {
		m := primaryManager(t)
		update(m, &msgbus.InstanceStatusUpdated{
			Path: naming.Path{Name: "web", Namespace: "ns1", Kind: naming.KindSvc},
			Node: "node1",
			Value: instance.Status{
				Avail: status.Up,
				Resources: instance.ResourceStatuses{
					"ip#1": resource.Status{
						Status: status.Up,
						Info:   map[string]any{resource.IPAddrInfoKey: "10.100.0.7", hostnameInfoKey: hostname},
					},
				},
			},
		})
		m.flushDirtyZones()
		for name := range m.nameIndex {
			require.NoError(t, dnsname.CheckName(name), "%q: indexed %q", hostname, name)
		}
		names := make([]string, 0)
		for _, rr := range m.zoneRRs("cluster1.") {
			names = append(names, rr.Header().Name)
			if a, ok := rr.(*dns.A); ok {
				require.NotEqual(t, "6.6.6.6", a.A.String(), hostname)
			}
		}
		require.NotContains(t, names, "victim.ns2.svc.cluster1.", hostname)
		require.Contains(t, names, "web.ns1.svc.cluster1.", hostname)
	}
}

// The records are built from their fields: each type the zones hold comes
// out as it went in, and a record whose names are not plain labels is
// refused.
func TestARecordIsBuiltFromItsFields(t *testing.T) {
	for _, c := range []struct {
		record Record
		want   string
	}{
		{Record{Name: "web.ns1.svc.cluster1.", Type: "A", TTL: 60, Content: "10.100.0.7"}, "web.ns1.svc.cluster1.\t60\tIN\tA\t10.100.0.7"},
		{Record{Name: "web.ns1.svc.cluster1.", Type: "AAAA", TTL: 60, Content: "fd00::7"}, "web.ns1.svc.cluster1.\t60\tIN\tAAAA\tfd00::7"},
		{Record{Name: "7.0.100.10.in-addr.arpa.", Type: "PTR", TTL: 60, Content: "web.ns1.svc.cluster1."}, "7.0.100.10.in-addr.arpa.\t60\tIN\tPTR\tweb.ns1.svc.cluster1."},
		{Record{Name: "_80._tcp.web.ns1.svc.cluster1.", Type: "SRV", TTL: 60, Content: "10 10 8080 web.ns1.svc.node1.node.cluster1."}, "_80._tcp.web.ns1.svc.cluster1.\t60\tIN\tSRV\t10 10 8080 web.ns1.svc.node1.node.cluster1."},
		{Record{Name: "cluster1.", Type: "NS", TTL: 60, Content: "ns1.cluster1."}, "cluster1.\t60\tIN\tNS\tns1.cluster1."},
		{Record{Name: "cluster1.", Type: "SOA", TTL: 60, Content: "ns1.cluster1. first\\.last.example.com. 0 60 5 3600 5"}, "cluster1.\t60\tIN\tSOA\tns1.cluster1. first\\.last.example.com. 42 60 5 3600 5"},
	} {
		rr, err := rrOf(c.record, 42)
		require.NoError(t, err, c.record)
		assert.Equal(t, c.want, rr.String())
	}
	for _, record := range []Record{
		{Name: "victim.ns2.svc.cluster1. 60 IN A 6.6.6.6 ;.web.ns1.svc.cluster1.", Type: "A", TTL: 60, Content: "10.100.0.7"},
		{Name: "web.ns1.svc.cluster1.", Type: "A", TTL: 60, Content: "10.100.0.7 ; x"},
		{Name: "web.ns1.svc.cluster1.", Type: "A", TTL: 60, Content: "fd00::7"},
		{Name: "7.0.100.10.in-addr.arpa.", Type: "PTR", TTL: 60, Content: "a b.cluster1."},
		{Name: "_80._tcp.web.ns1.svc.cluster1.", Type: "SRV", TTL: 60, Content: "10 10 8080 a;b.cluster1."},
		{Name: "web.ns1.svc.cluster1.", Type: "TXT", TTL: 60, Content: "x"},
	} {
		_, err := rrOf(record, 0)
		assert.Error(t, err, "%+v", record)
	}
}

// The zones are not complete before the nameserver of the node told the
// serials it holds.
func TestTheZonesWaitForTheSerialsOfTheNameserver(t *testing.T) {
	m := primaryManager(t)
	m.status.CompletedAt = time.Time{}
	m.nameserverAsked = false
	m.localhost = "node1"
	m.clusterConfig.Nodes = []string{"node1"}
	m.startedAt = time.Now()
	m.checkComplete(time.Now().Add(defaultRejoinGracePeriod))
	assert.True(t, m.status.CompletedAt.IsZero(), "the nameserver not asked")
	m.onCmdNameserverSerials(cmdNameserverSerials{})
	assert.False(t, m.status.CompletedAt.IsZero(), "complete once asked")
}

// A nameserver holding a zone of a serial not behind the zones served, as
// after the loss of the file of the counter, or a zone another program
// served on the port of the primary, makes every zone take a serial past
// it, so the nameserver replaces its copy.
func TestTheSerialsPassTheSerialsOfTheNameserver(t *testing.T) {
	m := primaryManager(t)
	clusterZone, reverseZone := "cluster1.", "100.10.in-addr.arpa."
	ahead := m.zoneSerial(clusterZone) + 5000
	m.onCmdNameserverSerials(cmdNameserverSerials{serials: map[string]uint32{clusterZone: ahead, reverseZone: 1}})
	assert.True(t, serialAfter(m.zoneSerial(clusterZone), ahead), "the cluster zone past the nameserver")
	assert.True(t, serialAfter(m.zoneSerial(reverseZone), ahead), "every zone past the nameserver")

	before := m.zoneSerial(clusterZone)
	m.onCmdNameserverSerials(cmdNameserverSerials{serials: map[string]uint32{clusterZone: before - 10}})
	assert.Equal(t, before, m.zoneSerial(clusterZone), "a nameserver behind changes nothing")

	// A serial past the half of the space wraps: the counter follows it.
	wrapped := m.zoneSerial(clusterZone) + 1<<31 - 1
	m.onCmdNameserverSerials(cmdNameserverSerials{serials: map[string]uint32{clusterZone: wrapped}})
	assert.True(t, serialAfter(m.zoneSerial(clusterZone), wrapped))
	assert.True(t, serialAfter(m.nextSerial(), wrapped), "the next serials too")
}

// The primary asks the nameserver of the node the serial of each zone, once
// its port bound.
func TestThePrimaryAsksTheSerialsOfTheNameserver(t *testing.T) {
	m := primaryManager(t)
	m.clusterConfig.DNS = []string{"127.0.0.1"}
	asked := make(chan string, 16)
	prev := askSerial
	askSerial = func(_ context.Context, zone, target string) (uint32, error) {
		asked <- zone + " " + target
		return 0, net.ErrClosed
	}
	t.Cleanup(func() { askSerial = prev })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	m.cmdC = make(chan any, 1)
	m.askNameserverSerials(ctx)
	got := make([]string, 0)
	for len(got) < len(m.servedZones()) {
		select {
		case s := <-asked:
			got = append(got, s)
		case <-time.After(3 * time.Second):
			t.Fatalf("asked %v", got)
		}
	}
	assert.Contains(t, got, "cluster1. 127.0.0.1:53")
	c := (<-m.cmdC).(cmdNameserverSerials)
	assert.Empty(t, c.serials)
}

// failingWriter is a tcp ResponseWriter whose writes fail after the first.
type failingWriter struct {
	writes int
	closed bool
}

func (w *failingWriter) LocalAddr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 953}
}
func (w *failingWriter) RemoteAddr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 40000}
}
func (w *failingWriter) WriteMsg(*dns.Msg) error {
	w.writes++
	if w.writes > 1 {
		return net.ErrClosed
	}
	return nil
}
func (w *failingWriter) Write(b []byte) (int, error) { return 0, net.ErrClosed }
func (w *failingWriter) Close() error                { w.closed = true; return nil }
func (w *failingWriter) TsigStatus() error           { return nil }
func (w *failingWriter) TsigTimersOnly(bool)         {}
func (w *failingWriter) Hijack()                     {}
func (w *failingWriter) Network() string             { return "tcp" }

// A transfer the client aborts returns at once, its connection closed: a
// handler left waiting would hold the shutdown of the listener, so the stop
// of the daemon.
func TestAnAbortedTransferReturns(t *testing.T) {
	m := primaryManager(t)
	for i := 0; i < 3*transferChunk; i++ {
		m.addIndexRecord(Record{Name: fmt.Sprintf("web%d.ns1.svc.cluster1.", i), Type: "A", TTL: 60, Content: "10.100.0.7"})
	}
	m.flushDirtyZones()
	runPrimary(t, m, freePort(t))
	q := new(dns.Msg)
	q.SetAxfr("cluster1.")
	w := &failingWriter{}
	done := make(chan struct{})
	go func() {
		m.servePrimary(m.ctx, make(chan struct{}, 1), w, q)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("the transfer handler did not return")
	}
	assert.True(t, w.closed, "the connection closed")
}

// A udp client refused is refused again without a lookup for refusedTTL, and
// looked up again past it. An allowed one is looked up at each query.
func TestARefusedUDPClientIsRememberedAWhile(t *testing.T) {
	m := primaryManager(t)
	m.primaryUID.Store(64953)
	lookups := 0
	owner := uint32(1000)
	prev := peerOwners
	peerOwners = func(string, netip.AddrPort, netip.AddrPort) ([]uint32, error) {
		lookups++
		return []uint32{owner}, nil
	}
	t.Cleanup(func() { peerOwners = prev })
	prevTTL := refusedTTL
	refusedTTL = 100 * time.Millisecond
	t.Cleanup(func() { refusedTTL = prevTTL })
	client, server := netip.MustParseAddrPort("127.0.0.1:40000"), netip.MustParseAddrPort("127.0.0.1:953")

	assert.False(t, m.udpPeerAllowed(client, server))
	assert.False(t, m.udpPeerAllowed(client, server))
	assert.Equal(t, 1, lookups, "refused again without a lookup")

	owner = 64953
	time.Sleep(refusedTTL)
	assert.True(t, m.udpPeerAllowed(client, server), "looked up again past the ttl")
	assert.True(t, m.udpPeerAllowed(client, server))
	assert.Equal(t, 3, lookups, "an allowed client looked up at each query")
}

// A primary bound on a port any user of the node may bind says so in the dns
// subsystem status, as it serves the zones.
func TestAnUnprivilegedPrimaryPortIsSaid(t *testing.T) {
	m := primaryManager(t)
	m.ctx = context.Background()
	m.cmdC = make(chan any, 1)
	prev := unprivilegedPortStart
	t.Cleanup(func() { unprivilegedPortStart = prev })

	unprivilegedPortStart = func() int { return 1024 }
	m.onCmdPrimaryState(cmdPrimaryState{addr: "127.0.0.1:953"})
	assert.Equal(t, "127.0.0.1:953", m.status.Primary)
	assert.Empty(t, m.status.PrimaryError, "a privileged port")

	unprivilegedPortStart = func() int { return 0 }
	m.onCmdPrimaryState(cmdPrimaryState{addr: "127.0.0.1:5301"})
	assert.Equal(t, "127.0.0.1:5301", m.status.Primary, "served")
	assert.Contains(t, m.status.PrimaryError, "not privileged")
}

// The user of listener.dns_uid is compared as configured: a value out of
// the range of the uids, cast to one, would allow another user.
func TestTheUserOfTheNameserverIsNotCast(t *testing.T) {
	m := primaryManager(t)
	var owner uint32
	prev := peerOwners
	peerOwners = func(string, netip.AddrPort, netip.AddrPort) ([]uint32, error) {
		return []uint32{owner}, nil
	}
	t.Cleanup(func() { peerOwners = prev })
	client, server := netip.MustParseAddrPort("127.0.0.1:40000"), netip.MustParseAddrPort("127.0.0.1:953")
	for _, tc := range []struct {
		configured int64
		owner      uint32
		allowed    bool
	}{
		{64953, 64953, true},
		{64953, 0, true},
		{1<<32 + 1, 1, false},
		{-1, math.MaxUint32, false},
		{-1, 0, true},
	} {
		m.primaryUID.Store(tc.configured)
		owner = tc.owner
		assert.Equal(t, tc.allowed, m.peerAllowed("udp", client, server), "uid %d, configured %d", tc.owner, tc.configured)
	}
}

// A rename moves the names made under the zone, and the targets naming
// them, not the name of a PTR, an address under arpa, even when the zone is
// a suffix of it.
func TestARenameOfTheZoneKeepsThePTRNames(t *testing.T) {
	for _, tc := range []struct{ record, want Record }{
		{
			Record{Name: "7.0.100.10.in-addr.arpa.", Type: "PTR", Content: "web.ns1.svc.in-addr.arpa."},
			Record{Name: "7.0.100.10.in-addr.arpa.", Type: "PTR", Content: "web.ns1.svc.prod1.example.com."},
		},
		{
			Record{Name: "web.ns1.svc.in-addr.arpa.", Type: "A", Content: "10.100.0.7"},
			Record{Name: "web.ns1.svc.prod1.example.com.", Type: "A", Content: "10.100.0.7"},
		},
	} {
		assert.Equal(t, tc.want, renameRecordZone(tc.record, "in-addr.arpa", "prod1.example.com"), tc.record.Type)
	}
}

// The file of the records says a peer has all its instances in it once the
// peer published its zones refreshed, which it does once the daemon received
// every instance of it, not on the first of its instances; and keeps saying
// it of a peer the file read at start said it of.
func TestThePeersCoveredAreTheOnesRefreshed(t *testing.T) {
	web := naming.Path{Name: "web", Namespace: "ns1", Kind: naming.KindSvc}
	stage := func(m *Manager) {
		update(m, &msgbus.InstanceStatusUpdated{
			Path: web,
			Node: "node2",
			Value: instance.Status{
				Avail: status.Up,
				Resources: instance.ResourceStatuses{
					"ip#1": resource.Status{Status: status.Up, Info: map[string]any{resource.IPAddrInfoKey: "10.100.0.7"}},
				},
			},
		})
	}
	restart := func(m *Manager) *Manager {
		r := dnsManager(t)
		r.localhost = "node1"
		r.clusterConfig = m.clusterConfig
		r.loadRecords()
		return r
	}
	m := primaryManager(t)
	m.localhost = "node1"
	m.clusterConfig.Nodes = []string{"node1", "node2"}
	stage(m)
	m.saveRecords()
	assert.NotContains(t, restart(m).nodesSaved, "node2", "an instance of the peer, its zones not refreshed")

	daemonsubsystem.DataDns.Set("node2", &daemonsubsystem.Dns{RefreshedAt: time.Now()})
	t.Cleanup(func() { daemonsubsystem.DataDns.Unset("node2") })
	m.stateChanged = true
	m.saveRecords()
	restarted := restart(m)
	assert.Contains(t, restarted.nodesSaved, "node2", "the peer refreshed")

	daemonsubsystem.DataDns.Unset("node2")
	restarted.stateChanged = true
	restarted.saveRecords()
	assert.Contains(t, restart(restarted).nodesSaved, "node2", "saved again by a daemon that read it covered")
}
