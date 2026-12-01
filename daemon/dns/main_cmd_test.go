package dns

import (
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/pubsub"
)

// nameIndexFromScratch builds the name index the way a full rebuild would,
// to compare it with the incrementally maintained one.
func nameIndexFromScratch(t *Manager) map[string][]Record {
	index := make(map[string][]Record)
	for _, record := range t.clusterRecords {
		index[record.Name] = append(index[record.Name], record)
	}
	for _, recordMap := range t.state {
		for _, record := range recordMap {
			index[record.Name] = append(index[record.Name], record)
		}
	}
	return index
}

// requireIndexInSync verifies the name index holds, for each name, the same
// records as a full rebuild would. Both are compared as multisets: the index
// order is not significant, and a record indexed twice must stay indexed
// twice.
func requireIndexInSync(t *testing.T, m *Manager) {
	t.Helper()
	count := func(index map[string][]Record) map[Record]int {
		counted := make(map[Record]int)
		for name, records := range index {
			require.NotEmpty(t, records, "name %s is indexed with no record", name)
			for _, record := range records {
				require.Equal(t, name, record.Name, "record indexed under the wrong name")
				counted[record]++
			}
		}
		return counted
	}
	require.Equal(t, count(nameIndexFromScratch(m)), count(m.nameIndex))
}

func recordMapOf(records ...Record) map[recordKey]Record {
	recordMap := make(map[recordKey]Record)
	for _, record := range records {
		recordMap[record.Key()] = record
	}
	return recordMap
}

func TestNameIndexIsMaintainedIncrementally(t *testing.T) {
	m := &Manager{
		state:     make(map[stateKey]map[recordKey]Record),
		nameIndex: make(map[string][]Record),
		clusterConfig: cluster.Config{
			Name: "cluster1",
			DNS:  []string{"10.0.0.1", "10.0.0.2"},
		},
	}

	var (
		key1 = stateKey{path: "system/svc/svc1", node: "node1"}
		key2 = stateKey{path: "system/svc/svc1", node: "node2"}

		// the fqdn record both instances of svc1 yield, indexed twice
		shared = Record{Name: "svc1.system.svc.cluster1.", Type: "A", TTL: 60, Content: "10.1.1.1"}

		onNode1 = Record{Name: "svc1.system.svc.node1.cluster1.", Type: "A", TTL: 60, Content: "10.1.1.1"}
		onNode2 = Record{Name: "svc1.system.svc.node2.cluster1.", Type: "A", TTL: 60, Content: "10.1.1.2"}
	)

	m.setClusterRecords()
	requireIndexInSync(t, m)

	t.Run("index the records of a state key", func(t *testing.T) {
		m.setStateRecords(key1, recordMapOf(shared, onNode1))
		requireIndexInSync(t, m)
	})

	t.Run("index a record another state key already yields", func(t *testing.T) {
		m.setStateRecords(key2, recordMapOf(shared, onNode2))
		requireIndexInSync(t, m)
		require.Len(t, m.nameIndex[shared.Name], 2, "the shared record must be indexed once per state key")
	})

	t.Run("dropping a state key keeps the records of the others", func(t *testing.T) {
		m.setStateRecords(key1, nil)
		requireIndexInSync(t, m)
		require.NotContains(t, m.nameIndex, onNode1.Name)
		require.Len(t, m.nameIndex[shared.Name], 1, "the shared record must stay indexed for the remaining key")
	})

	t.Run("changing the records of a state key", func(t *testing.T) {
		changed := onNode2
		changed.Content = "10.1.1.3"
		m.setStateRecords(key2, recordMapOf(shared, changed))
		requireIndexInSync(t, m)
		require.Equal(t, []Record{changed}, m.nameIndex[changed.Name])
	})

	t.Run("changing the ttl of a record", func(t *testing.T) {
		reTTLed := shared
		reTTLed.TTL = 30
		m.setStateRecords(key2, recordMapOf(reTTLed))
		requireIndexInSync(t, m)
		require.Equal(t, []Record{reTTLed}, m.nameIndex[shared.Name])
	})

	t.Run("changing the cluster nameservers", func(t *testing.T) {
		m.clusterConfig.DNS = []string{"10.0.0.3"}
		m.setClusterRecords()
		requireIndexInSync(t, m)
		require.NotContains(t, m.nameIndex, "ns2.cluster1.")
	})

	t.Run("dropping the last state key empties the index", func(t *testing.T) {
		m.setStateRecords(key2, nil)
		requireIndexInSync(t, m)
		require.Empty(t, m.state)
		for name := range m.nameIndex {
			require.Contains(t, []string{"cluster1.", "ns1.cluster1."}, name, "only cluster records must be left")
		}
	})
}

type nopPublisher struct{}

func (nopPublisher) Pub(_ pubsub.Messager, _ ...pubsub.Label) {}

// dnsManager is a manager with just enough in it to stage the records of an
// instance status, over an empty instance status cache: whether an address
// answers for the object is decided across the instances, and the cache is
// where the peers are read.
func dnsManager(t *testing.T) *Manager {
	instance.InitData()
	t.Cleanup(instance.InitData)
	return &Manager{
		state:         make(map[stateKey]map[recordKey]Record),
		nameIndex:     make(map[string][]Record),
		orphans:       make(map[stateKey]orphan),
		nodesBack:     make(map[string]time.Time),
		zoneSerials:   make(map[string]uint32),
		dirtyZones:    make(map[string]struct{}),
		publisher:     nopPublisher{},
		log:           plog.NewDefaultLogger(),
		clusterConfig: cluster.Config{Name: "cluster1"},
	}
}

// update feeds an instance status the way the daemon does: into the cache the
// peers are read from, then to the handler.
func update(m *Manager, c *msgbus.InstanceStatusUpdated) {
	value := c.Value
	instance.StatusData.Set(c.Path, c.Node, &value)
	m.onInstanceStatusUpdated(c)
}

// scopedStandbyIP is the shape that showed the resource status cannot decide:
// a failover object whose ipaddr is scoped, carried by a standby resource, so
// every node reports a different address and every one of them is "stdby up".
func scopedStandbyIP(avail status.T, addr string) *msgbus.InstanceStatusUpdated {
	return &msgbus.InstanceStatusUpdated{
		Path: naming.Path{Name: "svc11", Namespace: "root", Kind: naming.KindSvc},
		Value: instance.Status{
			Avail: avail,
			Resources: instance.ResourceStatuses{
				"ip#0": resource.Status{
					Status:    status.StandbyUp,
					IsStandby: true,
					Info:      map[string]any{resource.IPAddrInfoKey: addr},
				},
			},
		},
	}
}

// aRecords is the recordset a name answers with, which for an object name is
// one address per serving instance.
func aRecords(m *Manager, name string) []string {
	contents := make([]string, 0)
	for _, record := range m.nameIndex[name] {
		if record.Type == "A" {
			contents = append(contents, record.Content)
		}
	}
	sort.Strings(contents)
	return contents
}

// The name of the object answers with the addresses of the instances serving
// it. A failover has one, whichever node it is on.
func TestOnlyAServingInstanceAnswersForTheObject(t *testing.T) {
	m := dnsManager(t)

	up := scopedStandbyIP(status.Up, "10.29.0.11")
	up.Node = "node1"
	update(m, up)

	down := scopedStandbyIP(status.Down, "10.29.0.13")
	down.Node = "node3"
	update(m, down)

	require.Equal(t, []string{"10.29.0.11"}, aRecords(m, "svc11.root.svc.cluster1."),
		"the object resolves to the address of the instance serving it, and to no other")
	require.Equal(t, []string{"10.29.0.11"}, aRecords(m, "svc11.root.svc.node1.node.cluster1."))
	require.Equal(t, []string{"10.29.0.13"}, aRecords(m, "svc11.root.svc.node3.node.cluster1."),
		"the node affine name answers for the instance on that node, serving or not")
	requireIndexInSync(t, m)
}

// A flex object is allowed several instances up at once, and the recordset of
// its name is all of their addresses.
func TestAFlexObjectAnswersWithEveryServingInstance(t *testing.T) {
	m := dnsManager(t)
	for node, addr := range map[string]string{"node1": "10.29.0.11", "node2": "10.29.0.12"} {
		c := scopedStandbyIP(status.Up, addr)
		c.Node = node
		update(m, c)
	}
	require.Equal(t, []string{"10.29.0.11", "10.29.0.12"}, aRecords(m, "svc11.root.svc.cluster1."))
}

// A frozen object stays fully usable by its clients, so its address keeps
// resolving. Freezing does not change the availability, which is what this
// reads.
func TestAFrozenInstanceKeepsAnsweringForTheObject(t *testing.T) {
	m := dnsManager(t)
	c := scopedStandbyIP(status.Up, "10.29.0.11")
	c.Node = "node1"
	c.Value.FrozenAt = time.Now()
	update(m, c)

	require.Equal(t, []string{"10.29.0.11"}, aRecords(m, "svc11.root.svc.cluster1."))
}

// An instance whose warning does not stop it serving still answers.
func TestAWarnInstanceAnswersForTheObject(t *testing.T) {
	m := dnsManager(t)
	c := scopedStandbyIP(status.Warn, "10.29.0.11")
	c.Node = "node1"
	update(m, c)

	require.Equal(t, []string{"10.29.0.11"}, aRecords(m, "svc11.root.svc.cluster1."))
}

// An instance running one address and three containers keeps its address
// resolvable when one of the containers dies. The address is the ip
// resource's, and a failed database is no reason to make the object
// unreachable by name: the outage would read as a name resolution problem.
func TestADeadResourceDoesNotUnpublishTheAddress(t *testing.T) {
	for _, avail := range []status.T{status.Warn, status.Down} {
		t.Run(avail.String(), func(t *testing.T) {
			m := dnsManager(t)
			update(m, &msgbus.InstanceStatusUpdated{
				Path: naming.Path{Name: "pod1", Namespace: "root", Kind: naming.KindSvc},
				Node: "node1",
				Value: instance.Status{
					Avail: avail,
					Resources: instance.ResourceStatuses{
						"ip#0":        resource.Status{Status: status.Up, Info: map[string]any{resource.IPAddrInfoKey: "10.100.0.240"}},
						"container#0": resource.Status{Status: status.Up},
						"container#1": resource.Status{Status: status.Up},
						"container#2": resource.Status{Status: status.Down},
					},
				},
			})
			require.Equal(t, []string{"10.100.0.240"}, aRecords(m, "pod1.root.svc.cluster1."),
				"the ip is up, so the object answers with it whatever died beside it")
		})
	}
}

// scopedIP is an address the configuration scopes, so each instance names a
// different one.
func scopedIP(node, addr string, avail status.T) *msgbus.InstanceStatusUpdated {
	return &msgbus.InstanceStatusUpdated{
		Path: naming.Path{Name: "svc1", Namespace: "root", Kind: naming.KindSvc},
		Node: node,
		Value: instance.Status{
			Avail: avail,
			Resources: instance.ResourceStatuses{
				"ip#0": resource.Status{
					Status: avail,
					Info:   map[string]any{resource.IPAddrInfoKey: addr},
				},
			},
		},
	}
}

// A scoped address of a stopped object stays out of the zone, which is what
// the whole filter is for. The instances name different addresses, so none of
// them is the object's own and only a serving one may answer.
func TestAStoppedObjectWithScopedAddressesAnswersForNothing(t *testing.T) {
	m := dnsManager(t)
	update(m, scopedIP("node1", "128.0.0.11", status.Down))
	update(m, scopedIP("node2", "128.0.0.12", status.Down))

	require.Empty(t, aRecords(m, "svc1.root.svc.cluster1."))
	require.Equal(t, []string{"128.0.0.11"}, aRecords(m, "svc1.root.svc.node1.node.cluster1."),
		"the node affine name still answers for the instance on that node")
}

// An address every instance names is the object's own, so the object keeps
// answering with it while it is stopped: a client is told the connection is
// refused rather than that the name does not exist.
func TestAnAddressEveryInstanceSharesAnswersWhateverTheState(t *testing.T) {
	m := dnsManager(t)
	update(m, scopedIP("node1", "128.0.0.10", status.Down))
	update(m, scopedIP("node2", "128.0.0.10", status.Down))
	update(m, scopedIP("node3", "128.0.0.10", status.Down))

	require.Equal(t, []string{"128.0.0.10"}, aRecords(m, "svc1.root.svc.cluster1."),
		"staged once, by one instance, so the zone holds the address once")
	requireIndexInSync(t, m)
}

// Until the peers are known an address looks like the object's own. When one
// of them names a different address it is no longer, and the record staged
// for it goes.
func TestAPeerNamingAnotherAddressRetractsTheSharedRecord(t *testing.T) {
	m := dnsManager(t)
	update(m, scopedIP("node1", "128.0.0.11", status.Down))
	require.Equal(t, []string{"128.0.0.11"}, aRecords(m, "svc1.root.svc.cluster1."),
		"one instance, one address, nothing to disagree with it yet")

	update(m, scopedIP("node2", "128.0.0.12", status.Down))
	require.Empty(t, aRecords(m, "svc1.root.svc.cluster1."),
		"the addresses differ now, so neither is the object's own")
	requireIndexInSync(t, m)
}

// The cluster zone and each reverse zone have one SOA, and an NS per
// configured nameserver, whose address is an A or an AAAA record.
func TestZoneApexes(t *testing.T) {
	m := dnsManager(t)
	m.clusterConfig.DNS = []string{"10.29.0.11", "fd00::53"}
	zones := []string{"0.100.10.in-addr.arpa"}
	m.reverseZones.Store(&zones)
	count := func(name, recordType string) int {
		n := 0
		for _, record := range m.clusterRecordZone() {
			if record.Name == name && record.Type == recordType {
				n++
			}
		}
		return n
	}
	for _, zone := range []string{"cluster1.", "0.100.10.in-addr.arpa."} {
		require.Equal(t, 1, count(zone, "SOA"), zone)
		require.Equal(t, 2, count(zone, "NS"), zone)
	}
	require.Equal(t, 1, count("ns1.cluster1.", "A"))
	require.Equal(t, 1, count("ns2.cluster1.", "AAAA"))
}

// An address is answered one name: the object's when an instance serving it
// stages it, else one node affine name, the same whatever the order.
func TestOnePTR(t *testing.T) {
	m := dnsManager(t)
	ptr := func(content string) Record {
		return Record{Name: "5.0.100.10.in-addr.arpa.", Type: "PTR", TTL: 60, Content: content}
	}
	object := ptr("0.svc1.root.svc.cluster1.")
	node1 := ptr("0.svc1.root.svc.node1.node.cluster1.")
	node2 := ptr("0.svc1.root.svc.node2.node.cluster1.")
	require.Equal(t, Zone{object}, m.onePTR(Zone{node1, object, node2}))
	require.Equal(t, Zone{object}, m.onePTR(Zone{node2, node1, object}))
	require.Equal(t, Zone{node1}, m.onePTR(Zone{node2, node1}))
	soa := Record{Name: "cluster1.", Type: "SOA"}
	require.Equal(t, Zone{soa}, m.onePTR(Zone{soa}), "no PTR, nothing taken away")
}

// A zone transfer gives the records of the names in the zone only, one PTR a
// reverse name.
func TestZoneRecords(t *testing.T) {
	m := dnsManager(t)
	records := Zone{
		{Name: "cluster1.", Type: "SOA"},
		{Name: "svc1.root.svc.cluster1.", Type: "A", Content: "10.100.0.5"},
		{Name: "0.100.10.in-addr.arpa.", Type: "SOA"},
		{Name: "5.0.100.10.in-addr.arpa.", Type: "PTR", Content: "svc1.root.svc.node1.node.cluster1."},
		{Name: "5.0.100.10.in-addr.arpa.", Type: "PTR", Content: "svc1.root.svc.cluster1."},
		{Name: "5.1.100.10.in-addr.arpa.", Type: "PTR", Content: "svc2.root.svc.cluster1."},
	}
	require.Equal(t, Zone{records[2], records[4]}, m.zoneRecords(records, "0.100.10.in-addr.arpa"))
	require.Equal(t, Zone{records[0], records[1]}, m.zoneRecords(records, "cluster1"))
}

// A hostname in the cluster domain is the name of the address as it is, with
// nothing appended, which doubled it.
func TestAHostnameInTheClusterDomainIsNotDoubled(t *testing.T) {
	m := dnsManager(t)
	c := &msgbus.InstanceStatusUpdated{
		Path: naming.Path{Name: "um1", Namespace: "cstry", Kind: naming.KindSvc},
		Node: "node1",
		Value: instance.Status{
			Avail: status.Up,
			Resources: instance.ResourceStatuses{
				"ip#1": resource.Status{
					Status: status.Up,
					Info:   map[string]any{resource.IPAddrInfoKey: "10.100.0.7", hostnameInfoKey: "um1.cstry.svc.cluster1"},
				},
			},
		},
	}
	update(m, c)
	for name := range m.nameIndex {
		require.NotContains(t, name, "um1.cstry.svc.cluster1.um1", name)
	}
	ptrs := make([]string, 0)
	for _, record := range m.onePTR(m.nameIndex["7.0.100.10.in-addr.arpa."]) {
		ptrs = append(ptrs, record.Content)
	}
	require.Equal(t, []string{"um1.cstry.svc.cluster1."}, ptrs)
}

// A hostname not naming the object, nor a name under it, is put under the
// object name, as before: a hostname in the cluster domain, as the cluster
// apex, a nameserver or the name of another object, would publish the
// address under a name the object does not own.
func TestAHostnameIsPublishedUnderTheObjectName(t *testing.T) {
	for hostname, want := range map[string]string{
		"db.um1.cstry.svc.cluster1": "db.um1.cstry.svc.cluster1.",
		"cluster1":                  "cluster1.um1.cstry.svc.cluster1.",
		"ns1.cluster1":              "ns1.cluster1.um1.cstry.svc.cluster1.",
		"web.ns2.svc.cluster1":      "web.ns2.svc.cluster1.um1.cstry.svc.cluster1.",
		"web":                       "web.um1.cstry.svc.cluster1.",
	} {
		m := dnsManager(t)
		update(m, &msgbus.InstanceStatusUpdated{
			Path: naming.Path{Name: "um1", Namespace: "cstry", Kind: naming.KindSvc},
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
		require.Equal(t, []string{"10.100.0.7"}, aRecords(m, want), hostname)
		for _, reserved := range []string{"cluster1.", "ns1.cluster1.", "web.ns2.svc.cluster1."} {
			if reserved != want {
				require.Empty(t, aRecords(m, reserved), "%s: %s", hostname, reserved)
			}
		}
	}
}

// A reverse name outside the zones the nameservers answer for is answered by
// no backend lookup, all of them when no zone is served.
func TestAReverseNameOutsideTheZonesIsNotAnswered(t *testing.T) {
	m := dnsManager(t)
	ptr := Record{Name: "5.0.100.10.in-addr.arpa.", Type: "PTR", TTL: 60, Content: "svc1.root.svc.cluster1."}
	m.addIndexRecord(ptr)
	get := func(name string) Zone {
		errC := make(chan error, 1)
		c := cmdGet{errC: errC, resp: make(chan Zone, 1), Name: name, Type: "ANY"}
		m.onCmdGet(c)
		require.NoError(t, <-errC)
		return <-c.resp
	}
	require.Empty(t, get(ptr.Name), "no zone served")
	zones := []string{"0.100.10.in-addr.arpa"}
	m.reverseZones.Store(&zones)
	require.Equal(t, Zone{ptr}, get(ptr.Name))
	zones = []string{"1.100.10.in-addr.arpa"}
	m.reverseZones.Store(&zones)
	require.Empty(t, get(ptr.Name), "another zone served")
}

// aaaaRecords is the ipv6 recordset a name answers with.
func aaaaRecords(m *Manager, name string) []string {
	contents := make([]string, 0)
	for _, record := range m.nameIndex[name] {
		if record.Type == "AAAA" {
			contents = append(contents, record.Content)
		}
	}
	sort.Strings(contents)
	return contents
}

// A guest on an ipv4 and an ipv6 network publishes both addresses, and its
// name answers with both.
func TestAResourceHoldingSeveralAddresses(t *testing.T) {
	m := dnsManager(t)
	update(m, &msgbus.InstanceStatusUpdated{
		Path: naming.Path{Name: "vm1", Namespace: "root", Kind: naming.KindSvc},
		Node: "node1",
		Value: instance.Status{
			Avail: status.Up,
			Resources: instance.ResourceStatuses{
				"container#1": resource.Status{Status: status.Up, Info: map[string]any{
					resource.IPAddrInfoKey:  "10.100.0.19",
					resource.IPAddrsInfoKey: []any{"10.100.0.19", "fd01::213"},
				}},
			},
		},
	})
	require.Equal(t, []string{"10.100.0.19"}, aRecords(m, "vm1.root.svc.cluster1."))
	require.Equal(t, []string{"fd01::213"}, aaaaRecords(m, "vm1.root.svc.cluster1."))
	require.Equal(t, []string{"10.100.0.19"}, aRecords(m, "1.vm1.root.svc.cluster1."))
	require.Equal(t, []string{"fd01::213"}, aaaaRecords(m, "1.vm1.root.svc.cluster1."))
}

// The zone of a reader of some namespaces holds the records of their objects,
// and of the cluster, and none of the objects of the others.
func TestTheZoneOfAReaderHoldsTheObjectsOfItsNamespaces(t *testing.T) {
	m := dnsManager(t)
	for ns, addr := range map[string]string{"root": "10.29.0.11", "prod": "10.29.0.12"} {
		c := scopedStandbyIP(status.Up, addr)
		c.Path.Namespace = ns
		c.Node = "node1"
		update(m, c)
	}
	names := func(zone Zone) (l []string) {
		for _, record := range zone {
			if record.Type == "A" {
				l = append(l, record.Name)
			}
		}
		sort.Strings(l)
		return l
	}
	require.Equal(t, []string{
		"0.svc11.prod.svc.cluster1.", "0.svc11.prod.svc.node1.node.cluster1.",
		"0.svc11.root.svc.cluster1.", "0.svc11.root.svc.node1.node.cluster1.",
		"svc11.prod.svc.cluster1.", "svc11.prod.svc.node1.node.cluster1.",
		"svc11.root.svc.cluster1.", "svc11.root.svc.node1.node.cluster1.",
	}, names(m.zoneOf(nil)))
	require.Equal(t, []string{
		"0.svc11.prod.svc.cluster1.", "0.svc11.prod.svc.node1.node.cluster1.",
		"svc11.prod.svc.cluster1.", "svc11.prod.svc.node1.node.cluster1.",
	}, names(m.zoneOf(func(ns string) bool { return ns == "prod" })))
	require.Empty(t, names(m.zoneOf(func(string) bool { return false })))
	require.Equal(t, len(m.clusterRecordZone()), len(m.zoneOf(func(string) bool { return false })),
		"the records of the cluster name no object, and are every reader's")
}

// The SOA of the cluster zones names the first nameserver, the hostmaster of
// the zone unless cluster.dns_contact says another mailbox, and a refresh of
// 60s, a retry of 5s, the expiry cluster.dns_expire says, 1h by default, and
// a negative TTL of 5s: a name looked up before its record exists is not
// held unanswered for longer.
func TestTheSOAOfTheClusterZones(t *testing.T) {
	m := dnsManager(t)
	m.clusterConfig.DNS = []string{"10.29.0.11"}
	soa := func() string {
		for _, record := range m.zoneApex("cluster1.") {
			if record.Type == "SOA" {
				return record.Content
			}
		}
		return ""
	}
	require.Equal(t, "ns1.cluster1. hostmaster.cluster1. 1 60 5 3600 5", soa())

	m.clusterConfig.DNSExpire = 2 * time.Hour
	m.clusterConfig.DNSContact = "dns.admin@example.com"
	require.Equal(t, `ns1.cluster1. dns\.admin.example.com. 1 60 5 7200 5`, soa())
}

// A mailbox is written in the SOA as a domain name, its local part the first
// label, its dots escaped.
func TestSOARName(t *testing.T) {
	cases := []struct{ mailbox, want string }{
		{"", "hostmaster.cluster1."},
		{"admin@example.com", "admin.example.com."},
		{"dns.admin@example.com.", `dns\.admin.example.com.`},
		{"admin.example.com", "admin.example.com."},
	}
	for _, c := range cases {
		require.Equal(t, c.want, soaRName(c.mailbox, "cluster1"), c.mailbox)
	}
}

// The SRV records of an exposed port weigh the same for every instance, on
// every node: they are the same records whatever the node scores when it
// stages them.
func TestAnSRVRecordWeighsTheSameOnEveryNode(t *testing.T) {
	m := dnsManager(t)
	p := naming.Path{Name: "web", Namespace: "ns1", Kind: naming.KindSvc}
	for i, node := range []string{"node1", "node2"} {
		update(m, &msgbus.InstanceStatusUpdated{
			Path: p,
			Node: node,
			Value: instance.Status{
				Avail: status.Up,
				Resources: instance.ResourceStatuses{
					"ip#1": resource.Status{
						Status: status.Up,
						Info: map[string]any{
							resource.IPAddrInfoKey: []string{"10.100.0.7", "10.100.0.8"}[i],
							exposeInfoKey:          []any{"8080:80/tcp"},
						},
					},
				},
			},
		})
	}
	srvs := make([]string, 0)
	for _, record := range m.nameIndex["_8080._tcp.web.ns1.svc.cluster1."] {
		srvs = append(srvs, record.Content)
	}
	sort.Strings(srvs)
	require.Equal(t, []string{
		"0 10 80 web.ns1.svc.node1.node.cluster1.",
		"0 10 80 web.ns1.svc.node2.node.cluster1.",
	}, srvs)
}

// With cluster.dns_zone set, the records are published under it: the objects,
// the names on the nodes, the nameservers and the SOA, the cluster name
// naming none.
func TestTheRecordsAreUnderTheConfiguredZone(t *testing.T) {
	m := dnsManager(t)
	m.clusterConfig.DNSZone = "prod1.example.com"
	m.clusterConfig.DNS = []string{"10.29.0.11"}
	update(m, &msgbus.InstanceStatusUpdated{
		Path: naming.Path{Name: "web", Namespace: "ns1", Kind: naming.KindSvc},
		Node: "node1",
		Value: instance.Status{
			Avail: status.Up,
			Resources: instance.ResourceStatuses{
				"ip#1": resource.Status{Status: status.Up, Info: map[string]any{resource.IPAddrInfoKey: "10.100.0.7"}},
			},
		},
	})
	require.NotEmpty(t, m.nameIndex["web.ns1.svc.prod1.example.com."])
	require.NotEmpty(t, m.nameIndex["web.ns1.svc.node1.node.prod1.example.com."])
	for name := range m.nameIndex {
		require.NotContains(t, name, "cluster1", name)
	}
	soa := ""
	for _, record := range m.zoneApex(m.dnsZone() + ".") {
		if record.Type == "SOA" {
			soa = record.Content
		}
	}
	require.Equal(t, "ns1.prod1.example.com. hostmaster.prod1.example.com. 1 60 5 3600 5", soa)
	names := make([]string, 0)
	for _, record := range m.clusterRecordZone() {
		names = append(names, record.Name)
	}
	require.Contains(t, names, "ns1.prod1.example.com.")
}
