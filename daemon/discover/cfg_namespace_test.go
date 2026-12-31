package discover

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/clusternode"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/file"
	"github.com/opensvc/om3/v3/util/pubsub"
)

type nullPublisher struct{}

func (nullPublisher) Pub(pubsub.Messager, ...pubsub.Label) {}

// newNamespaceTestManager is a manager on the node localhost of a cluster
// n1 n2, both nodes here.
func newNamespaceTestManager(t *testing.T, localhost string) *Manager {
	t.Helper()
	testhelper.Setup(t)
	instance.InitData()
	node.InitData()
	prevNodes := clusternode.Get()
	clusternode.Set([]string{"n2", "n1"})
	prevGrace := namespaceConfigGrace
	namespaceConfigGrace = 0
	t.Cleanup(func() {
		rawconfig.Load(map[string]string{})
		instance.InitData()
		node.InitData()
		clusternode.Set(prevNodes)
		namespaceConfigGrace = prevGrace
	})
	for _, n := range []string{"n1", "n2"} {
		node.MonitorData.Set(n, &node.Monitor{State: node.MonitorStateIdle})
	}
	m := newRetryTestManager(t)
	m.localhost = localhost
	m.publisher = nullPublisher{}
	return m
}

func TestNamespaceConfigIsCreatedForTheObjectsOfANamespaceWithNone(t *testing.T) {
	foo, err := naming.ParsePath("test/svc/foo")
	require.NoError(t, err)
	nscfg := naming.NamespaceConfigPath("test")
	created := func() bool { return file.Exists(nscfg.ConfigFile()) }
	see := func(m *Manager) {
		instance.ConfigData.Set(foo, "n2", &instance.Config{Path: foo})
		m.checkNamespaceConfig(foo)
	}

	t.Run("by the first node of the cluster", func(t *testing.T) {
		m := newNamespaceTestManager(t, "n1")
		see(m)
		require.NotNil(t, m.missingNamespaceConfigsC)
		m.onMissingNamespaceConfigs()
		assert.True(t, created())
		assert.NotNil(t, m.missingNamespaceConfigsC, "looked at until the configuration is known")

		instance.ConfigData.Set(nscfg, "n1", &instance.Config{Path: nscfg})
		m.onMissingNamespaceConfigs()
		assert.Empty(t, m.missingNamespaceConfigs)
		assert.Nil(t, m.missingNamespaceConfigsC, "nothing wakes up with none missing")
	})

	t.Run("not by the others", func(t *testing.T) {
		m := newNamespaceTestManager(t, "n2")
		see(m)
		m.onMissingNamespaceConfigs()
		assert.False(t, created())
		assert.Contains(t, m.missingNamespaceConfigs, "test")
	})

	t.Run("not when a peer publishes one", func(t *testing.T) {
		m := newNamespaceTestManager(t, "n1")
		instance.ConfigData.Set(nscfg, "n2", &instance.Config{Path: nscfg})
		see(m)
		assert.Empty(t, m.missingNamespaceConfigs)
	})

	t.Run("not with a node away, and once it is back", func(t *testing.T) {
		for name, away := range map[string]func(){
			"down":      func() { node.MonitorData.Unset("n2") },
			"rejoining": func() { node.MonitorData.Set("n2", &node.Monitor{State: node.MonitorStateRejoin}) },
		} {
			t.Run(name, func(t *testing.T) {
				m := newNamespaceTestManager(t, "n1")
				away()
				see(m)
				m.onMissingNamespaceConfigs()
				assert.False(t, created())

				node.MonitorData.Set("n2", &node.Monitor{State: node.MonitorStateIdle})
				m.onMissingNamespaceConfigs()
				assert.True(t, created())
			})
		}
	})

	// The looks are a retry delay apart, longer than the grace: a node back
	// just before one has had no time to publish the configuration it holds.
	t.Run("not before the grace, which the return of a node starts again", func(t *testing.T) {
		const grace = 100 * time.Millisecond
		down := func() { node.MonitorData.Unset("n2") }
		back := func() { node.MonitorData.Set("n2", &node.Monitor{State: node.MonitorStateIdle}) }
		requireGrace := func(t *testing.T, m *Manager) {
			t.Helper()
			m.onMissingNamespaceConfigs()
			require.False(t, created(), "the first look since the return starts the grace")
			assert.WithinDuration(t, time.Now().Add(grace), m.missingNamespaceConfigsAt, grace/2, "looked at as it ends")
			time.Sleep(grace)
			m.onMissingNamespaceConfigs()
			assert.True(t, created())
		}

		t.Run("away for some looks", func(t *testing.T) {
			m := newNamespaceTestManager(t, "n1")
			namespaceConfigGrace = grace
			see(m)
			down()
			m.onMissingNamespaceConfigs()
			time.Sleep(2 * grace)
			back()
			requireGrace(t, m)
		})

		t.Run("away since before the namespace is seen", func(t *testing.T) {
			m := newNamespaceTestManager(t, "n1")
			namespaceConfigGrace = grace
			down()
			see(m)
			time.Sleep(2 * grace)
			back()
			requireGrace(t, m)
		})

		t.Run("away between two looks", func(t *testing.T) {
			m := newNamespaceTestManager(t, "n1")
			namespaceConfigGrace = grace
			see(m)
			down()
			m.restartNamespaceConfigGrace()
			time.Sleep(2 * grace)
			back()
			requireGrace(t, m)
		})
	})

	t.Run("without waiting for the retry of another", func(t *testing.T) {
		m := newNamespaceTestManager(t, "n1")
		m.armMissingNamespaceConfigs(namespaceConfigRetryDelay)
		see(m)
		assert.WithinDuration(t, time.Now(), m.missingNamespaceConfigsAt, time.Second)
	})

	t.Run("again after its delete, with objects left", func(t *testing.T) {
		m := newNamespaceTestManager(t, "n1")
		instance.ConfigData.Set(foo, "n2", &instance.Config{Path: foo})
		m.onInstanceConfigDeleted(&msgbus.InstanceConfigDeleted{Path: nscfg, Node: "n1"})
		m.onMissingNamespaceConfigs()
		assert.True(t, created())
	})

	t.Run("not with no object left, or only ones being deleted", func(t *testing.T) {
		m := newNamespaceTestManager(t, "n1")
		m.onInstanceConfigDeleted(&msgbus.InstanceConfigDeleted{Path: nscfg, Node: "n1"})
		m.onMissingNamespaceConfigs()
		assert.False(t, created())
		assert.Empty(t, m.missingNamespaceConfigs)

		see(m)
		instance.MonitorData.Set(foo, "n2", &instance.Monitor{GlobalExpect: instance.MonitorGlobalExpectPurged})
		m.onMissingNamespaceConfigs()
		assert.False(t, created())
		assert.Contains(t, m.missingNamespaceConfigs, "test")

		instance.MonitorData.Set(foo, "n2", &instance.Monitor{State: instance.MonitorStateDeleteFailure})
		m.onMissingNamespaceConfigs()
		assert.True(t, created(), "a deletion that failed leaves the object")
	})

	t.Run("not while the one it had is being deleted", func(t *testing.T) {
		m := newNamespaceTestManager(t, "n1")
		see(m)
		instance.MonitorData.Set(nscfg, "n2", &instance.Monitor{GlobalExpect: instance.MonitorGlobalExpectDeleted})
		m.onMissingNamespaceConfigs()
		assert.False(t, created())

		instance.MonitorData.Unset(nscfg, "n2")
		m.onMissingNamespaceConfigs()
		assert.True(t, created())
	})

	t.Run("once the last node holding one deletes it, or is dropped", func(t *testing.T) {
		m := newNamespaceTestManager(t, "n1")
		instance.ConfigData.Set(nscfg, "n2", &instance.Config{Path: nscfg})
		instance.ConfigData.Set(foo, "n1", &instance.Config{Path: foo})
		m.onInstanceConfigDeleted(&msgbus.InstanceConfigDeleted{Path: nscfg, Node: "n1"})
		assert.Empty(t, m.missingNamespaceConfigs, "n2 still holds it")

		node.MonitorData.Unset("n2")
		instance.ConfigData.Unset(nscfg, "n2")
		m.onInstanceConfigDeleted(&msgbus.InstanceConfigDeleted{Path: nscfg, Node: "n2"})
		m.onMissingNamespaceConfigs()
		assert.False(t, created(), "n2 may come back with it")

		node.MonitorData.Set("n2", &node.Monitor{State: node.MonitorStateIdle})
		m.onMissingNamespaceConfigs()
		assert.True(t, created())
	})
}

// A node may go away and come back between two looks, leaving the cluster or
// not: the events say so, no look does.
func TestNamespaceConfigGraceStartsAgainWithTheNodeEvents(t *testing.T) {
	const grace = time.Second
	foo, err := naming.ParsePath("test/svc/foo")
	require.NoError(t, err)
	cluster.ConfigData.Set(&cluster.Config{Nodes: cluster.Nodes{"n1", "n2"}})
	configFile := func() string { return naming.NamespaceConfigPath("test").ConfigFile() }

	set := func(bus *pubsub.Bus, state node.MonitorState) {
		mon := node.Monitor{State: state}
		node.MonitorData.Set("n2", &mon)
		bus.Pub(&msgbus.NodeMonitorUpdated{Node: "n2", Value: mon}, pubsub.Label{"node", "n2"})
	}
	for name, c := range map[string]struct {
		episode  func(bus *pubsub.Bus)
		restarts bool
	}{
		"rejoining":   {func(bus *pubsub.Bus) { set(bus, node.MonitorStateRejoin) }, true},
		"shutting":    {func(bus *pubsub.Bus) { set(bus, node.MonitorStateShutdownProgress) }, true},
		"maintenance": {func(bus *pubsub.Bus) { set(bus, node.MonitorStateMaintenance) }, true},
		"gone": {func(bus *pubsub.Bus) {
			node.MonitorData.Unset("n2")
			bus.Pub(&msgbus.NodeMonitorDeleted{Node: "n2"}, pubsub.Label{"node", "n2"})
		}, true},
		"here all along": {func(bus *pubsub.Bus) { set(bus, node.MonitorStateFreezeProgress) }, false},
	} {
		t.Run(name, func(t *testing.T) {
			m := newNamespaceTestManager(t, "n1")
			namespaceConfigGrace = grace
			ctx, cancel := context.WithCancel(context.Background())
			bus := pubsub.NewBus(t.Name())
			bus.Start(ctx)
			m.ctx = pubsub.ContextWithBus(ctx, bus)
			m.subQS = pubsub.WithQueueSize(100)
			m.drainDuration = time.Millisecond
			m.scanSettleTimeout = time.Hour
			m.objectList = newObjectList(m.ctx, filepath.Join(t.TempDir(), "list.objects"))
			m.nodeList = newObjectList(m.ctx, filepath.Join(t.TempDir(), "list.nodes"))

			instance.ConfigData.Set(foo, "n2", &instance.Config{Path: foo})
			m.checkNamespaceConfig(foo)
			seenAt := time.Now()

			started, stopped := make(chan bool, 1), make(chan struct{})
			go func() {
				defer close(stopped)
				m.cfg(started)
			}()
			defer func() {
				cancel()
				<-stopped
			}()
			<-started

			time.Sleep(grace / 2)
			c.episode(bus)
			set(bus, node.MonitorStateIdle)
			backAt := time.Now()

			require.Eventually(t, func() bool { return file.Exists(configFile()) }, 10*grace, grace/50)
			createdAt := time.Now()
			if c.restarts {
				assert.GreaterOrEqual(t, createdAt.Sub(backAt), grace, "a whole grace since the node is back")
			} else {
				assert.Less(t, createdAt.Sub(seenAt), grace+grace/2, "the grace runs on")
			}
		})
	}
}
