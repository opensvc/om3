package daemondata

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/agentinfo"
	"github.com/opensvc/om3/v3/core/event"

	"github.com/stretchr/testify/assert"

	"github.com/opensvc/om3/v3/core/clusterdump"
	"github.com/opensvc/om3/v3/core/hbtype"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/pool"
	"github.com/opensvc/om3/v3/core/tombstone"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/pubsub"
	"github.com/opensvc/om3/v3/util/version"
)

type nopPublisher struct{}

func (nopPublisher) Pub(pubsub.Messager, ...pubsub.Label) {}

// TestSetNextMsgType pins when a node sends full messages, and when it
// switches to patch ones.
func TestSetNextMsgType(t *testing.T) {
	newData := func(msgType string, gen uint64, peerGens map[string]uint64) *data {
		d := &data{
			localNode:     "n1",
			gen:           gen,
			hbMessageType: msgType,
			hbMsgType:     map[string]string{},
			hbGens:        map[string]node.Gen{"n1": {"n1": gen}},
			clusterNodes:  map[string]struct{}{"n1": {}},
			log:           plog.NewDefaultLogger(),
			publisher:     nopPublisher{},
		}
		for peer, g := range peerGens {
			d.clusterNodes[peer] = struct{}{}
			d.hbGens[peer] = node.Gen{"n1": g, peer: 1}
		}
		return d
	}
	for name, tc := range map[string]struct {
		msgType  string
		gen      uint64
		peerGens map[string]uint64
		want     string
	}{
		"init":                               {msgType: "undef", gen: 1, want: "ping"},
		"no peer message yet":                {msgType: "ping", gen: 1, want: "ping"},
		"first type after ping is full":      {msgType: "ping", gen: 1, peerGens: map[string]uint64{"n2": 1}, want: "full"},
		"a peer applied no gen of this node": {msgType: "patch", gen: 10, peerGens: map[string]uint64{"n2": 10, "n3": 0}, want: "full"},
		"stay in full for a peer needing it": {msgType: "full", gen: 10, peerGens: map[string]uint64{"n2": 10, "n3": 0}, want: "full"},
		"peers applied the current gen":      {msgType: "full", gen: 10, peerGens: map[string]uint64{"n2": 10, "n3": 10}, want: "patch"},
		"a peer applied an older gen":        {msgType: "full", gen: 36, peerGens: map[string]uint64{"n2": 35, "n3": 30}, want: "patch"},
		"stay in patch while peers catch up": {msgType: "patch", gen: 36, peerGens: map[string]uint64{"n2": 35, "n3": 30}, want: "patch"},
	} {
		t.Run(name, func(t *testing.T) {
			d := newData(tc.msgType, tc.gen, tc.peerGens)
			d.setNextMsgType()
			assert.Equal(t, tc.want, d.hbMessageType)
		})
	}
}

// A full message of the known run of a peer older than the data applied of
// it is dropped, nothing of it recorded: it would roll the peer data back. A
// peer telling no run, or a new run, the applied gen reset, is not.
func TestAStaleFullIsDropped(t *testing.T) {
	t0 := time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)
	d := &data{
		localNode:         "n1",
		hbGens:            map[string]node.Gen{"n1": {"n1": 5, "n2": 10}},
		hbPatchMsgUpdated: map[string]time.Time{},
		peerRuns:          map[string]peerRun{"n2": {id: "run1", updatedAt: t0}},
		peerRunCandidates: map[string]peerRunCandidate{},
		log:               plog.NewDefaultLogger(),
		publisher:         nopPublisher{},
	}
	full := func(run string, gen uint64) *hbtype.Msg {
		return &hbtype.Msg{Kind: "full", Nodename: "n2", RunID: run, UpdatedAt: t0, Gen: node.Gen{"n2": gen, "n1": 1}}
	}
	assert.True(t, d.isStaleFull(full("run1", 8)))
	assert.False(t, d.isStaleFull(full("run1", 10)), "the gen applied: skipped further, not stale")
	assert.False(t, d.isStaleFull(full("run1", 12)))
	assert.False(t, d.isStaleFull(full("", 8)), "a peer telling no run: a gen going back is its restart")

	d.onReceiveHbMsg(full("run1", 8))
	assert.Equal(t, uint64(10), d.hbGens["n1"]["n2"], "the applied gen is kept")
	assert.NotContains(t, d.hbGens, "n2", "the gens the stale message carries are not recorded")

	d.hbGens["n1"]["n2"] = 0
	assert.False(t, d.isStaleFull(full("run1", 8)), "the applied gen reset, as on a new run")
}

// TestAcceptPeerRun pins the detection of a peer restart by its daemon run id:
// it asks the peer a full message even when the gen of the new run does not
// go back below the one applied, as when the first messages of the new run
// were missed.
func TestAcceptPeerRun(t *testing.T) {
	t0 := time.Date(2026, 10, 4, 10, 0, 0, 0, time.UTC)
	newData := func() *data {
		return &data{
			localNode:          "n1",
			hbGens:             map[string]node.Gen{"n1": {"n1": 5, "n2": 5}},
			hbPatchMsgUpdated:  map[string]time.Time{"n2": t0},
			previousRemoteInfo: map[string]remoteInfo{"n2": {}},
			peerRuns:           map[string]peerRun{},
			peerRunCandidates:  map[string]peerRunCandidate{},
			log:                plog.NewDefaultLogger(),
		}
	}
	msg := func(run string, at time.Time, gen uint64) *hbtype.Msg {
		return &hbtype.Msg{Kind: "patch", Nodename: "n2", RunID: run, UpdatedAt: at, Gen: node.Gen{"n2": gen}}
	}

	t.Run("first run seen, then later messages of it", func(t *testing.T) {
		d := newData()
		assert.True(t, d.acceptPeerRun(msg("run1", t0, 5)))
		assert.True(t, d.acceptPeerRun(msg("run1", t0.Add(time.Second), 6)))
		assert.Equal(t, uint64(5), d.hbGens["n1"]["n2"], "the applied gen is kept")
		assert.Equal(t, t0.Add(time.Second), d.peerRuns["n2"].updatedAt)
	})

	t.Run("a new run asks a full message, even with a gen above the one applied", func(t *testing.T) {
		d := newData()
		d.acceptPeerRun(msg("run1", t0, 5))
		assert.True(t, d.acceptPeerRun(msg("run2", t0.Add(5*time.Second), 10)))
		assert.Equal(t, uint64(0), d.hbGens["n1"]["n2"], "the peer is asked a full message")
		assert.NotContains(t, d.hbPatchMsgUpdated, "n2")
		assert.NotContains(t, d.previousRemoteInfo, "n2")
		assert.Equal(t, "run2", d.peerRuns["n2"].id)
	})

	t.Run("a message of the previous run delivered late is dropped", func(t *testing.T) {
		d := newData()
		d.acceptPeerRun(msg("run1", t0, 5))
		d.acceptPeerRun(msg("run2", t0.Add(5*time.Second), 1))
		d.hbGens["n1"]["n2"] = 3 // the new run is being applied
		assert.False(t, d.acceptPeerRun(msg("run1", t0.Add(time.Second), 6)))
		assert.Equal(t, uint64(3), d.hbGens["n1"]["n2"], "the new run is not reset")
		assert.Equal(t, "run2", d.peerRuns["n2"].id)
	})

	t.Run("a run stamped before the known one is not applied alone", func(t *testing.T) {
		d := newData()
		d.acceptPeerRun(msg("run1", t0, 5))
		assert.False(t, d.acceptPeerRun(msg("run0", t0.Add(-time.Hour), 40)), "a very old message of another run is dropped")
		assert.Equal(t, uint64(5), d.hbGens["n1"]["n2"], "the known run is not reset")
		assert.Equal(t, "run1", d.peerRuns["n2"].id)
	})

	t.Run("a run stamped before the known one, confirmed, is a peer whose clock was stepped back", func(t *testing.T) {
		d := newData()
		d.acceptPeerRun(msg("run1", t0, 5))
		back := t0.Add(-time.Hour)
		assert.False(t, d.acceptPeerRun(msg("run2", back, 1)))
		assert.False(t, d.acceptPeerRun(msg("run2", back, 1)), "a copy of the same message does not count")
		assert.False(t, d.acceptPeerRun(msg("run2", back.Add(time.Second), 2)))
		assert.Equal(t, uint64(5), d.hbGens["n1"]["n2"], "not switched before the confirmation")
		assert.True(t, d.acceptPeerRun(msg("run2", back.Add(2*time.Second), 3)), "the third message confirms the run")
		assert.Equal(t, uint64(0), d.hbGens["n1"]["n2"], "the peer is asked a full message")
		assert.Equal(t, "run2", d.peerRuns["n2"].id)
		assert.NotContains(t, d.peerRunCandidates, "n2")
	})

	t.Run("a run candidate not seen again is forgotten", func(t *testing.T) {
		d := newData()
		d.acceptPeerRun(msg("run1", t0, 5))
		back := t0.Add(-time.Hour)
		d.acceptPeerRun(msg("run0", back, 1))
		d.acceptPeerRun(msg("run0", back.Add(time.Second), 2))
		c := d.peerRunCandidates["n2"]
		c.seenAt = time.Now().Add(-peerRunCandidateExpire - time.Second)
		d.peerRunCandidates["n2"] = c
		assert.False(t, d.acceptPeerRun(msg("run0", back.Add(2*time.Second), 3)), "the count started over")
		assert.Equal(t, 1, d.peerRunCandidates["n2"].count)
		assert.Equal(t, "run1", d.peerRuns["n2"].id)
	})

	t.Run("a message of the known run clears the candidate", func(t *testing.T) {
		d := newData()
		d.acceptPeerRun(msg("run1", t0, 5))
		d.acceptPeerRun(msg("run0", t0.Add(-time.Hour), 1))
		assert.True(t, d.acceptPeerRun(msg("run1", t0.Add(time.Second), 6)))
		assert.NotContains(t, d.peerRunCandidates, "n2")
	})

	t.Run("a peer not telling its run is left to the gen check", func(t *testing.T) {
		d := newData()
		assert.True(t, d.acceptPeerRun(msg("", t0, 5)))
		assert.Empty(t, d.peerRuns)
		assert.Equal(t, uint64(5), d.hbGens["n1"]["n2"])
	})
}

// TestPubMsgFromNodePoolDiffForNode pins that a pool a peer no longer reports
// is removed, though the previous read of its data is forgotten, as on a new
// peer run.
func TestPubMsgFromNodePoolDiffForNode(t *testing.T) {
	pool.InitData()
	pool.StatusData.Set("gone", "n2", &pool.Status{})
	pool.StatusData.Set("kept", "n2", &pool.Status{})
	pool.StatusData.Set("gone", "n3", &pool.Status{})
	d := &data{
		localNode:          "n1",
		previousRemoteInfo: map[string]remoteInfo{},
		clusterData: &msgbus.ClusterData{Data: &clusterdump.Data{Cluster: clusterdump.Cluster{
			Node: map[string]node.Node{"n2": {Pool: map[string]pool.Status{"kept": {}, "new": {}}}},
		}}},
		log:       plog.NewDefaultLogger(),
		publisher: nopPublisher{},
	}
	d.pubMsgFromNodePoolDiffForNode("n2", &remoteInfo{})
	assert.Nil(t, pool.StatusData.Get("gone", "n2"), "pool no longer reported")
	assert.NotNil(t, pool.StatusData.Get("kept", "n2"), "pool still reported")
	assert.NotNil(t, pool.StatusData.Get("new", "n2"), "pool newly reported")
	assert.NotNil(t, pool.StatusData.Get("gone", "n3"), "pool of another peer")
}

// TestPubMsgFromNodeInstanceDiffForNode pins that an instance a peer no
// longer reports is removed, though the previous read of its data is
// forgotten, as on a new peer run.
func TestPubMsgFromNodeInstanceDiffForNode(t *testing.T) {
	instance.InitData()
	gone := naming.Path{Name: "gone", Namespace: "root", Kind: naming.KindSvc}
	kept := naming.Path{Name: "kept", Namespace: "root", Kind: naming.KindSvc}
	for _, p := range []naming.Path{gone, kept} {
		instance.ConfigData.Set(p, "n2", &instance.Config{})
		instance.StatusData.Set(p, "n2", &instance.Status{})
		instance.MonitorData.Set(p, "n2", &instance.Monitor{})
	}
	instance.StatusData.Set(gone, "n3", &instance.Status{})
	d := &data{
		localNode:          "n1",
		previousRemoteInfo: map[string]remoteInfo{},
		clusterData: &msgbus.ClusterData{Data: &clusterdump.Data{Cluster: clusterdump.Cluster{
			Node: map[string]node.Node{"n2": {Instance: map[string]instance.Instance{
				kept.String(): {Config: &instance.Config{}, Status: &instance.Status{}, Monitor: &instance.Monitor{}},
			}}},
		}}},
		log:       plog.NewDefaultLogger(),
		publisher: nopPublisher{},
	}
	d.pubMsgFromNodeInstanceDiffForNode("n2", d.refreshPreviousUpdated("n2"))
	assert.Nil(t, instance.ConfigData.GetByPathAndNode(gone, "n2"), "config no longer reported")
	assert.Nil(t, instance.StatusData.GetByPathAndNode(gone, "n2"), "status no longer reported")
	assert.Nil(t, instance.MonitorData.GetByPathAndNode(gone, "n2"), "monitor no longer reported")
	assert.NotNil(t, instance.ConfigData.GetByPathAndNode(kept, "n2"), "config still reported")
	assert.NotNil(t, instance.StatusData.GetByPathAndNode(kept, "n2"), "status still reported")
	assert.NotNil(t, instance.MonitorData.GetByPathAndNode(kept, "n2"), "monitor still reported")
	assert.NotNil(t, instance.StatusData.GetByPathAndNode(gone, "n3"), "instance of another peer")
}

type tombstonePubSpy struct {
	msgs []pubsub.Messager
}

func (p *tombstonePubSpy) Pub(m pubsub.Messager, _ ...pubsub.Label) {
	p.msgs = append(p.msgs, m)
}

// The records of a peer read from its full data are held, untrusted, and
// published as they come and go: one no longer reported removed, one held
// not published again, one new published.
func TestPubMsgFromNodeTombstoneDiffForNode(t *testing.T) {
	tombstone.InitData()
	t.Cleanup(tombstone.InitData)
	node.InitData()
	t.Cleanup(node.InitData)
	version := time.Date(2026, 11, 17, 15, 33, 47, 0, time.UTC)
	rec := func(id string) tombstone.Record {
		return tombstone.Record{OrchestrationID: id, Path: "system/sec/s1", Kind: tombstone.KindDeleted, Version: version}
	}
	tombstone.Data.Set("n2", rec("gone"), false)
	tombstone.Data.Set("n2", rec("same"), false)
	spy := &tombstonePubSpy{}
	d := &data{
		localNode:          "n1",
		previousRemoteInfo: map[string]remoteInfo{},
		clusterData: &msgbus.ClusterData{Data: &clusterdump.Data{Cluster: clusterdump.Cluster{
			Node: map[string]node.Node{"n2": {
				Monitor: node.Monitor{State: node.MonitorStateIdle},
				Tombstone: map[string]tombstone.Record{
					"same": rec("same"),
					"new":  rec("new"),
				},
			}},
		}}},
		log:       plog.NewDefaultLogger(),
		publisher: spy,
	}
	d.pubMsgFromNodeTombstoneDiffForNode("n2")
	kinds := map[string]int{}
	for _, m := range spy.msgs {
		switch v := m.(type) {
		case *msgbus.NodeTombstoneUpdated:
			kinds["updated "+v.ID]++
		case *msgbus.NodeTombstoneDeleted:
			kinds["deleted "+v.ID]++
		}
	}
	assert.Equal(t, map[string]int{"updated new": 1, "deleted gone": 1}, kinds)
	_, ok := tombstone.Data.Get("n2", "gone")
	assert.False(t, ok)
	for _, k := range tombstone.Data.KilledBy("system/sec/s1", version) {
		assert.False(t, k.Trusted, "read from a full data")
	}

	spy.msgs = nil
	d.pubMsgFromNodeTombstoneDiffForNode("n2")
	assert.Empty(t, spy.msgs, "a second identical full publishes nothing")

	assert.False(t, d.localUp(), "no node monitor of the local node")
	node.MonitorData.Set("n1", &node.Monitor{State: node.MonitorStateIdle})
	assert.True(t, d.localUp())
}

// A record heard in a patch is trusted when both nodes are up: one a peer
// publishes as it starts or rejoins, loaded maybe of a delete it did not
// complete, is not, and is not trusted when heard again once the peer is up.
// A full data of a peer starting or rejoining, which may not have loaded its
// records yet, removes none of the records held for it.
func TestTombstoneTrustNeedsBothNodesUp(t *testing.T) {
	tombstone.InitData()
	t.Cleanup(tombstone.InitData)
	node.InitData()
	t.Cleanup(node.InitData)
	version := time.Date(2026, 11, 17, 15, 33, 47, 0, time.UTC)
	rec := func(id string) tombstone.Record {
		return tombstone.Record{OrchestrationID: id, Path: "system/sec/s1", Kind: tombstone.KindDeleted, Version: version}
	}
	d := &data{
		localNode:          "n1",
		previousRemoteInfo: map[string]remoteInfo{},
		clusterData: &msgbus.ClusterData{Data: &clusterdump.Data{Cluster: clusterdump.Cluster{
			Node: map[string]node.Node{"n2": {}},
		}}},
		log:       plog.NewDefaultLogger(),
		publisher: &tombstonePubSpy{},
	}
	hear := func(id string) {
		ev := event.ToEvent(&msgbus.NodeTombstoneUpdated{Node: "n2", ID: id, Path: "system/sec/s1", Value: rec(id)}, 1)
		require.NoError(t, d.setCacheAndPublish(*ev))
	}
	trusted := func(id string) bool {
		for _, k := range tombstone.Data.KilledBy("system/sec/s1", version) {
			if k.Record.OrchestrationID == id {
				return k.Trusted
			}
		}
		t.Fatalf("record %s not held", id)
		return false
	}
	node.MonitorData.Set("n1", &node.Monitor{State: node.MonitorStateIdle})
	node.MonitorData.Set("n2", &node.Monitor{State: node.MonitorStateRejoin})
	hear("loaded")
	assert.False(t, trusted("loaded"), "published as the peer rejoins")

	node.MonitorData.Set("n2", &node.Monitor{State: node.MonitorStateIdle})
	hear("live")
	assert.True(t, trusted("live"), "both nodes up")
	hear("loaded")
	assert.False(t, trusted("loaded"), "heard again: not trusted anew")

	// A full data of the peer rejoining, with no record yet: none removed.
	d.clusterData.Cluster.Node["n2"] = node.Node{Monitor: node.Monitor{State: node.MonitorStateRejoin}}
	d.pubMsgFromNodeTombstoneDiffForNode("n2")
	assert.Len(t, tombstone.Data.GetByNode("n2"), 2)

	d.clusterData.Cluster.Node["n2"] = node.Node{Monitor: node.Monitor{State: node.MonitorStateIdle}}
	d.pubMsgFromNodeTombstoneDiffForNode("n2")
	assert.Empty(t, tombstone.Data.GetByNode("n2"), "the peer up no longer publishes them")
}

// A config a peer reports with the update time held and another scope, as the
// scope of "{clusternodes}" it evaluated again once it learned a node joined,
// is held and published, though two full messages follow each other: the diff
// of the update times alone missed it, the node then holding the scope
// without the node joining.
func TestPubMsgFromNodeInstanceDiffForNodeScopeChanged(t *testing.T) {
	instance.InitData()
	p := naming.Path{Name: "s1", Namespace: "root", Kind: naming.KindSvc}
	same := naming.Path{Name: "s2", Namespace: "root", Kind: naming.KindSvc}
	t0 := time.Now().Add(-time.Hour)
	instance.ConfigData.Set(p, "n2", &instance.Config{Path: p, UpdatedAt: t0, Scope: []string{"n1", "n2"}})
	instance.ConfigData.Set(same, "n2", &instance.Config{Path: same, UpdatedAt: t0, Scope: []string{"n1", "n2"}})
	spy := &tombstonePubSpy{}
	d := &data{
		localNode:          "n1",
		previousRemoteInfo: map[string]remoteInfo{},
		clusterData: &msgbus.ClusterData{Data: &clusterdump.Data{Cluster: clusterdump.Cluster{
			Node: map[string]node.Node{"n2": {Instance: map[string]instance.Instance{
				p.String():    {Config: &instance.Config{Path: p, UpdatedAt: t0, Scope: []string{"n1", "n2", "n3"}}},
				same.String(): {Config: &instance.Config{Path: same, UpdatedAt: t0, Scope: []string{"n1", "n2"}}},
			}}},
		}}},
		log:       plog.NewDefaultLogger(),
		publisher: spy,
	}
	// The previous full message read: the same update times.
	d.previousRemoteInfo["n2"] = *d.refreshPreviousUpdated("n2")
	d.pubMsgFromNodeInstanceDiffForNode("n2", d.refreshPreviousUpdated("n2"))

	assert.Equal(t, []string{"n1", "n2", "n3"}, instance.ConfigData.GetByPathAndNode(p, "n2").Scope, "the new scope held")
	var published []string
	for _, m := range spy.msgs {
		if c, ok := m.(*msgbus.InstanceConfigUpdated); ok {
			published = append(published, c.Path.String())
		}
	}
	assert.Equal(t, []string{p.String()}, published, "only the config whose scope changed is published")
}

// The header of a message says the compat of this agent from the first
// message on, not the status value, which said a placeholder until the node
// monitor published its own, and the level of the format of its data.
func TestTheHeaderCompatIsTheAgentOne(t *testing.T) {
	nodeData := newNodeData("n1")
	assert.Equal(t, agentinfo.ConfigCompat, nodeData.Status.Compat, "the initial status")
	d := &data{
		localNode:        "n1",
		hbMessageType:    "undef",
		hbMsgType:        map[string]string{},
		hbMsgPatchLength: map[string]int{},
		hbGens:           map[string]node.Gen{"n1": {"n1": 0}},
		clusterNodes:     map[string]struct{}{"n1": {}},
		clusterData: msgbus.NewClusterData(&clusterdump.Data{Cluster: clusterdump.Cluster{
			Node: map[string]node.Node{"n1": nodeData},
		}}),
		eventQueue: make(eventQueue),
		log:        plog.NewDefaultLogger(),
		publisher:  nopPublisher{},
	}

	msg, err := d.getHbMessage()
	require.NoError(t, err)
	assert.Equal(t, "ping", msg.Kind)
	assert.Equal(t, agentinfo.ConfigCompat, msg.Compat)
	assert.Equal(t, agentinfo.DataCompat, msg.DataCompat)

	n := d.clusterData.Cluster.Node[d.localNode]
	n.Status.Compat = 0
	d.clusterData.Cluster.Node[d.localNode] = n
	msg, err = d.getHbMessage()
	require.NoError(t, err)
	assert.Equal(t, agentinfo.ConfigCompat, msg.Compat, "whatever the status says")
}

// The node status says the agent and api versions from the daemon start,
// before the node monitor publishes its own.
func TestTheInitialNodeStatusSaysTheVersions(t *testing.T) {
	status := newNodeData("n1").Status
	assert.Equal(t, version.Version(), status.Agent)
	assert.NotEmpty(t, status.APIVersion)
	assert.Equal(t, api.Version(), status.APIVersion)
}
