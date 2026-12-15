package dns

import (
	"fmt"
	"maps"
	"math/rand"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/pubsub"
)

type countPublisher struct{ n int }

func (t *countPublisher) Pub(_ pubsub.Messager, _ ...pubsub.Label) { t.n++ }

// A status changing nothing of what the records of the instance are made
// from, as its time or a resource holding no address, stages nothing: the
// records of the instances of the object are the maps staged before.
func TestAStatusChangingNoRecordInputStagesNothing(t *testing.T) {
	m := dnsManager(t)
	pub := &countPublisher{}
	m.publisher = pub
	reportUp(m, webPath, "node1", "10.100.0.7")
	reportUp(m, webPath, "node2", "10.100.0.8")
	before1 := fmt.Sprintf("%p", m.state[m.stateKey(webPath, "node1")])
	before2 := fmt.Sprintf("%p", m.state[m.stateKey(webPath, "node2")])
	published := pub.n
	require.NotZero(t, published)

	update(m, &msgbus.InstanceStatusUpdated{
		Path: webPath,
		Node: "node1",
		Value: instance.Status{
			Avail:   status.Up,
			Overall: status.Warn,
			Resources: instance.ResourceStatuses{
				"ip#1": resource.Status{Status: status.Up, Label: "changed", Info: map[string]any{resource.IPAddrInfoKey: "10.100.0.7", "other": 1}},
				"fs#1": resource.Status{Status: status.Down},
			},
		},
	})
	require.Equal(t, published, pub.n)
	require.Equal(t, before1, fmt.Sprintf("%p", m.state[m.stateKey(webPath, "node1")]))
	require.Equal(t, before2, fmt.Sprintf("%p", m.state[m.stateKey(webPath, "node2")]))

	// An address changing is followed, on the peer too: the address the
	// instances share is the object's, staged by one of them.
	reportUp(m, webPath, "node1", "10.100.0.8")
	require.Equal(t, []string{"10.100.0.8"}, aRecords(m, webName))
	require.Greater(t, pub.n, published)
}

// The instance of a node going away, kept as an orphan, no longer counts in
// what its peers answer with: the next status of a peer, unchanged, stages
// the address they shared as the peer's.
func TestAPeerOfAnOrphanIsStagedAgainOnItsNextStatus(t *testing.T) {
	m := dnsManager(t)
	reportUp(m, webPath, "node1", "10.100.0.7")
	reportUp(m, webPath, "node2", "10.100.0.7")
	key2 := m.stateKey(webPath, "node2")
	hasObjectName := func() bool {
		for _, record := range m.state[key2] {
			if record.Name == webName {
				return true
			}
		}
		return false
	}
	require.False(t, hasObjectName(), "node1 stages the shared address")
	orphanOnMaintenance(t, m, webPath)
	reportUp(m, webPath, "node2", "10.100.0.7")
	require.True(t, hasObjectName())
	require.Contains(t, m.orphans, m.stateKey(webPath, "node1"))

	// The orphan reported again is staged, whatever it reports.
	node.MonitorData.Set("node1", &node.Monitor{State: node.MonitorStateIdle})
	reportUp(m, webPath, "node1", "10.100.0.7")
	require.NotContains(t, m.orphans, m.stateKey(webPath, "node1"))
	require.False(t, hasObjectName(), "node1 stages the shared address again")
}

// Whatever the statuses and the deletions handled, the records are the ones
// a manager handling the statuses held, once each, stages.
func TestTheRecordsAreTheOnesOfTheStatusesHeld(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	m := dnsManager(t)
	paths := []naming.Path{
		{Name: "a", Namespace: "ns1", Kind: naming.KindSvc},
		{Name: "b", Namespace: "ns1", Kind: naming.KindSvc},
	}
	nodes := []string{"node1", "node2", "node3"}
	avails := []status.T{status.Up, status.Down, status.Warn, status.StandbyUp}
	rstatuses := []status.T{status.Up, status.Down, status.StandbyUp, status.Warn}
	addr := func() string { return fmt.Sprintf("10.100.0.%d", 1+rnd.Intn(3)) }
	held := make(map[stateKey]*msgbus.InstanceStatusUpdated)
	for i := 0; i < 3000; i++ {
		p := paths[rnd.Intn(len(paths))]
		nodename := nodes[rnd.Intn(len(nodes))]
		key := m.stateKey(p, nodename)
		if rnd.Intn(8) == 0 {
			delete(held, key)
			deleteStatus(m, &msgbus.InstanceStatusDeleted{Path: p, Node: nodename})
		} else {
			resources := instance.ResourceStatuses{"fs#1": resource.Status{Status: status.Up}}
			if rnd.Intn(6) > 0 {
				info := map[string]any{resource.IPAddrInfoKey: addr()}
				if rnd.Intn(3) == 0 {
					info[hostnameInfoKey] = "h" + fmt.Sprint(rnd.Intn(2))
				}
				if rnd.Intn(3) == 0 {
					info[exposeInfoKey] = []any{fmt.Sprintf("%d/tcp", 80+rnd.Intn(2))}
				}
				resources["ip#1"] = resource.Status{Status: rstatuses[rnd.Intn(len(rstatuses))], IsStandby: rnd.Intn(2) == 0, Info: info}
			}
			if rnd.Intn(4) == 0 {
				resources["container#1"] = resource.Status{Status: status.Up, Info: map[string]any{resource.IPAddrsInfoKey: []any{addr(), addr()}}}
			}
			c := &msgbus.InstanceStatusUpdated{Path: p, Node: nodename, Value: instance.Status{Avail: avails[rnd.Intn(len(avails))], Resources: resources}}
			held[key] = c
			update(m, c)
			if rnd.Intn(2) == 0 {
				// The same status, posted again.
				update(m, c)
			}
		}

		ref := &Manager{
			state:         make(map[stateKey]map[recordKey]Record),
			nameIndex:     make(map[string][]Record),
			orphans:       make(map[stateKey]orphan),
			dirtyZones:    make(map[string]struct{}),
			publisher:     nopPublisher{},
			log:           m.log,
			clusterConfig: m.clusterConfig,
		}
		// Twice, so that every instance is staged knowing every peer.
		for range 2 {
			for _, c := range held {
				ref.onInstanceStatusUpdated(c)
			}
		}
		require.Truef(t, maps.EqualFunc(ref.state, m.state, func(a, b map[recordKey]Record) bool { return maps.Equal(a, b) }), "step %d: %v != %v", i, m.state, ref.state)
		requireIndexInSync(t, m)
	}
}
