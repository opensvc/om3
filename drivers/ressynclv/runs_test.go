//go:build linux

package ressynclv

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
)

type (
	fakeVolume struct {
		volume

		// content is what the volume holds, a snapshot holding what its
		// origin held when it was taken.
		content string
	}

	// fakeCluster holds the volumes of a volume group per node. An increment
	// is applied on the copy of the base: made on a base of other data, it
	// makes a corrupted copy.
	fakeCluster struct {
		t *T

		// nodes are the volumes of each node by name, the local node being
		// "".
		nodes map[string]map[string]*fakeVolume

		// shared are the nodes the volume group of the local node is the
		// one of.
		shared map[string]bool

		// failTake has takeRun fail once the snapshot is made.
		failTake bool

		// used are the nodes the destination volume is in use on.
		used map[string]bool

		// down are the nodes the operations fail on.
		down map[string]bool

		id    int64
		sends []string

		// peers are the peers of the configuration, the ones a sync keeps
		// the base of, those of the sync when nil.
		peers []string

		// state is the state the local node saved, which the var dir of a
		// resource would hold. It moves with the local node on a failover.
		state  syncState
		states map[string]syncState
	}
)

// testRunID is the random id of the runs of the tests.
const testRunID = "0a0a0a0a"

func newFakeCluster(t *T) *fakeCluster {
	c := &fakeCluster{
		t:     t,
		nodes: map[string]map[string]*fakeVolume{},
		used:  map[string]bool{},
		down:  map[string]bool{},
	}
	t.ops = c
	return c
}

func (c *fakeCluster) node(nodename string) map[string]*fakeVolume {
	m, ok := c.nodes[nodename]
	if !ok {
		m = map[string]*fakeVolume{}
		c.nodes[nodename] = m
	}
	return m
}

func (c *fakeCluster) newVolume(content string, readOnly bool) *fakeVolume {
	c.id++
	attr := "Vwi---tz--"
	if readOnly {
		attr = "Vri---tz-k"
	}
	return &fakeVolume{volume: volume{attr: attr, segType: "thin", pool: "tp", hasThin: true, thinID: c.id}, content: content}
}

// write sets what the volume of nodename holds.
func (c *fakeCluster) write(nodename, content string) {
	m := c.node(nodename)
	if h, ok := m[c.t.src.lv]; ok {
		h.content = content
		return
	}
	m[c.t.src.lv] = c.newVolume(content, false)
}

func (c *fakeCluster) head(nodename string) string {
	if h, ok := c.node(nodename)[c.t.dst.lv]; ok {
		return h.content
	}
	return ""
}

func (c *fakeCluster) volumes(nodename string) volumes {
	m := make(volumes)
	for name, v := range c.node(nodename) {
		v.name = name
		m[name] = v.volume
	}
	return m
}

func (c *fakeCluster) listRuns(_ context.Context, nodename string, l location) ([]run, error) {
	if c.down[nodename] {
		return nil, fmt.Errorf("%s is down", nodename)
	}
	return runsOf(c.volumes(nodename), c.t.runPrefix(l.lv)), nil
}

func (c *fakeCluster) checkPeer(_ context.Context, nodename string, _, dst location) error {
	if c.shared[nodename] {
		return fmt.Errorf("volume group %s is shared", dst.vg)
	}
	return nil
}

func (c *fakeCluster) takeRun(ctx context.Context, l location, name string) (run, error) {
	m := c.node("")
	head, ok := m[l.lv]
	if !ok {
		return run{}, fmt.Errorf("no volume %s", l)
	}
	v := c.newVolume(head.content, true)
	m[c.t.runPrefix(l.lv)+name] = v
	if c.failTake {
		return run{Name: name}, errors.New("snapshot not listed")
	}
	return run{Name: name, ThinID: v.thinID}, nil
}

func (c *fakeCluster) send(_ context.Context, nodename string, src location, r run, base *run, dst location) error {
	if c.down[nodename] {
		return fmt.Errorf("%s is down", nodename)
	}
	content := c.node("")[c.t.runPrefix(src.lv)+r.Name].content
	var baseName string
	if base != nil {
		baseName = base.Name
		from, ok := c.node("")[c.t.runPrefix(src.lv)+base.Name]
		if !ok {
			return fmt.Errorf("no base %s", base.Name)
		}
		to, ok := c.node(nodename)[c.t.runPrefix(dst.lv)+base.Name]
		if !ok {
			return fmt.Errorf("%s has no base %s", nodename, base.Name)
		}
		if from.content != to.content {
			content = "corrupted"
		}
	}
	c.sends = append(c.sends, fmt.Sprintf("%s %s base=%s", nodename, r.Name, baseName))
	c.node(nodename)[c.t.runPrefix(dst.lv)+r.Name] = c.newVolume(content, true)
	return nil
}

func (c *fakeCluster) installHead(_ context.Context, nodename string, l location, r run) error {
	if c.used[nodename] {
		return fmt.Errorf("volume %s is in use", l)
	}
	m := c.node(nodename)
	v, ok := m[c.t.runPrefix(l.lv)+r.Name]
	if !ok {
		return fmt.Errorf("no run %s", r.Name)
	}
	m[l.lv] = c.newVolume(v.content, false)
	return nil
}

func (c *fakeCluster) deleteRuns(_ context.Context, nodename string, l location, keep []string) error {
	for _, name := range deletedVolumes(c.volumes(nodename), c.t.runPrefix(l.lv), keep) {
		delete(c.node(nodename), name)
	}
	return nil
}

func (c *fakeCluster) release() {}

// runNames are the names of the runs of nodename, oldest first.
func (c *fakeCluster) runNames(nodename string) []string {
	runs := runsOf(c.volumes(nodename), c.t.runPrefix(c.t.src.lv))
	l := make([]string, len(runs))
	for i, r := range runs {
		l[i] = r.Name
	}
	return l
}

// failover makes nodename the local node, and the local node a peer named
// formerLocal.
func (c *fakeCluster) failover(nodename, formerLocal string) {
	c.nodes[formerLocal], c.nodes[nodename], c.nodes[""] = c.nodes[""], nil, c.nodes[nodename]
	delete(c.nodes, nodename)
	if c.states == nil {
		c.states = map[string]syncState{}
	}
	c.states[formerLocal] = c.state
	c.state = c.states[nodename]
}

func newTestT(t *testing.T) *T {
	o := &T{Src: "vg1/data", Target: []string{"nodes"}}
	require.NoError(t, o.SetRID("sync#1"))
	p, err := naming.ParsePath("dev/svc/s1")
	require.NoError(t, err)
	o.Path = p
	require.NoError(t, o.parse())
	return o
}

// sync runs a sync of the local node to the peers, as lockedSync does once
// the instance is checked started, at the time now.
func (c *fakeCluster) sync(mode modeT, now time.Time, peers ...string) error {
	t := c.t
	ctx := context.Background()
	state := c.state
	if state.Peers == nil {
		state.Peers = make(peerStates)
	}
	previous, err := c.listRuns(ctx, "", t.src)
	if err != nil {
		return err
	}
	var newest string
	if len(previous) > 0 {
		newest = previous[len(previous)-1].Name
	}
	states := state.validPeers(newest)
	r, err := c.takeRun(ctx, t.src, newRunName(now, testRunID))
	if err != nil {
		return err
	}
	local := append(previous, r)
	cfgPeers := c.peers
	if cfgPeers == nil {
		cfgPeers = peers
	}
	t.seedReceivedBase(local, cfgPeers, states)
	var errs error
	synced := map[string]bool{}
	for _, nodename := range peers {
		st := states[nodename]
		err := t.syncPeer(ctx, mode, nodename, local, r, &st, now)
		errs = errors.Join(errs, err)
		synced[nodename] = err == nil
		states[nodename] = st
	}
	for _, nodename := range peers {
		if synced[nodename] {
			errs = errors.Join(errs, t.prunePeer(ctx, nodename, local, r, otherBases(states, nodename)))
		}
	}
	c.state = syncState{LastRun: r.Name, Peers: states}
	return errors.Join(errs, t.pruneLocal(ctx, local, cfgPeers, states))
}

func TestInitialThenIncremental(t *testing.T) {
	o := newTestT(t)
	c := newFakeCluster(o)
	now := time.Date(2026, 10, 9, 10, 0, 0, 0, time.UTC)

	c.write("", "v1")
	require.NoError(t, c.sync(modeIncr, now, "b"))
	assert.Equal(t, "v1", c.head("b"), "the peer holds the data")
	require.Len(t, c.sends, 1)
	assert.Contains(t, c.sends[0], "base=", "a peer with no run is sent the run whole")
	assert.True(t, strings.HasSuffix(c.sends[0], "base="))

	c.write("", "v2")
	require.NoError(t, c.sync(modeIncr, now.Add(time.Minute), "b"))
	assert.Equal(t, "v2", c.head("b"))
	require.Len(t, c.sends, 2)
	assert.NotContains(t, c.sends[1], "base= ", "the second run is sent from the first")
	assert.False(t, strings.HasSuffix(c.sends[1], "base="))

	assert.Equal(t, []string{newRunName(now.Add(time.Minute), testRunID)}, c.runNames(""), "the source keeps the newest run, the base of the peer")
	assert.Equal(t, []string{newRunName(now.Add(time.Minute), testRunID)}, c.runNames("b"), "the peer keeps the run it was sent")
}

// TestFailoverAndFailbackWithWritesInBetween is the case the driver is
// written for: each node takes writes while it is the source, and each
// sync after a failover is incremental, from the last run the two hold.
func TestFailoverAndFailbackWithWritesInBetween(t *testing.T) {
	o := newTestT(t)
	c := newFakeCluster(o)
	now := time.Date(2026, 10, 9, 10, 0, 0, 0, time.UTC)

	c.write("", "a1")
	require.NoError(t, c.sync(modeIncr, now, "b"))
	c.write("", "a2")
	require.NoError(t, c.sync(modeIncr, now.Add(time.Minute), "b"))
	assert.Equal(t, "a2", c.head("b"))

	// Failover to b, which takes writes, and syncs a.
	c.failover("b", "a")
	assert.Equal(t, "a2", c.head(""), "b starts on the data it was sent")
	c.write("", "b1")
	sends := len(c.sends)
	require.NoError(t, c.sync(modeIncr, now.Add(2*time.Minute), "a"))
	assert.Equal(t, "b1", c.head("a"), "the old source holds the writes of the new one")
	require.Len(t, c.sends, sends+1)
	assert.False(t, strings.HasSuffix(c.sends[sends], "base="), "the failover sync is incremental")

	// Failback to a, which takes writes, and syncs b.
	c.failover("a", "b")
	assert.Equal(t, "b1", c.head(""))
	c.write("", "a3")
	sends = len(c.sends)
	require.NoError(t, c.sync(modeIncr, now.Add(3*time.Minute), "b"))
	assert.Equal(t, "a3", c.head("b"))
	require.Len(t, c.sends, sends+1)
	assert.False(t, strings.HasSuffix(c.sends[sends], "base="), "the failback sync is incremental")
}

// A switch of an object of 3 nodes, its final sync to the destination alone,
// keeps on the destination the run that is the base of the third node: the
// destination, source then, sends the third node the delta from it, rather
// than strand it. The same when its first send to the third node fails: the
// runs it received are kept as candidate bases.
func TestASwitchToOnePeerKeepsTheBaseOfTheOthers(t *testing.T) {
	for _, cFailsFirst := range []bool{false, true} {
		o := newTestT(t)
		c := newFakeCluster(o)
		now := time.Date(2026, 10, 9, 10, 0, 0, 0, time.UTC)
		c.peers = []string{"b", "c"}

		c.write("", "a1")
		require.NoError(t, c.sync(modeIncr, now, "b", "c"))
		runA := newRunName(now, testRunID)

		// The final sync of a switch to b: the run B to b alone.
		c.write("", "a2")
		require.NoError(t, c.sync(modeIncr, now.Add(time.Minute), "b"))
		assert.Equal(t, []string{runA, newRunName(now.Add(time.Minute), testRunID)}, c.runNames("b"), "b keeps A, the base of c")

		// b is the source now, knowing nothing of its peers.
		c.failover("b", "a")
		c.peers = []string{"a", "c"}
		c.write("", "b1")
		if cFailsFirst {
			c.down["c"] = true
			require.Error(t, c.sync(modeIncr, now.Add(2*time.Minute), "a", "c"))
			assert.Contains(t, c.runNames(""), runA, "A, a candidate base of c, is kept through the failed sync")
			c.down["c"] = false
		}
		sends := len(c.sends)
		require.NoError(t, c.sync(modeIncr, now.Add(3*time.Minute), "a", "c"), "c failed first: %v", cFailsFirst)
		assert.Equal(t, "b1", c.head("c"), "c holds the writes of the new source")
		for _, s := range c.sends[sends:] {
			assert.False(t, strings.HasSuffix(s, "base="), "incremental, not stranded: %s", s)
		}
		assert.Equal(t, []string{newRunName(now.Add(3*time.Minute), testRunID)}, c.runNames(""), "every peer synced: the candidates go")
		assert.Equal(t, []string{newRunName(now.Add(3*time.Minute), testRunID)}, c.runNames("c"))
	}
}

// TestAFailedSendKeepsTheBaseOfThePeer pins that a peer missing runs is sent
// the larger delta from the base the source kept for it.
func TestAFailedSendKeepsTheBaseOfThePeer(t *testing.T) {
	o := newTestT(t)
	c := newFakeCluster(o)
	now := time.Date(2026, 10, 9, 10, 0, 0, 0, time.UTC)

	c.write("", "v1")
	require.NoError(t, c.sync(modeIncr, now, "b", "c"))
	c.down["c"] = true
	c.write("", "v2")
	require.Error(t, c.sync(modeIncr, now.Add(time.Minute), "b", "c"))
	assert.Len(t, c.runNames(""), 2, "the base of c is kept")
	c.down["c"] = false
	c.write("", "v3")
	require.NoError(t, c.sync(modeIncr, now.Add(2*time.Minute), "b", "c"))
	assert.Equal(t, "v3", c.head("c"))
	assert.Equal(t, "v3", c.head("b"))
	assert.Len(t, c.runNames(""), 1)
}

// TestAPeerLaggingTooLongIsStranded pins that a peer missing runs for longer
// than max_lag_age has its base released, and is sent nothing until a full
// copy is asked.
func TestAPeerLaggingTooLongIsStranded(t *testing.T) {
	o := newTestT(t)
	maxLag := time.Hour
	o.MaxLagAge = &maxLag
	c := newFakeCluster(o)
	now := time.Date(2026, 10, 9, 10, 0, 0, 0, time.UTC)

	c.write("", "v1")
	require.NoError(t, c.sync(modeIncr, now, "b"))
	c.down["b"] = true
	require.Error(t, c.sync(modeIncr, now.Add(time.Minute), "b"))
	c.down["b"] = false
	err := c.sync(modeIncr, now.Add(2*time.Hour), "b")
	require.ErrorIs(t, err, errStranded)
	assert.Contains(t, err.Error(), "instance full")
	assert.Len(t, c.runNames(""), 1, "the base of the stranded peer is released")

	require.NoError(t, c.sync(modeFull, now.Add(3*time.Hour), "b"))
	c.write("", "v4")
	require.NoError(t, c.sync(modeIncr, now.Add(4*time.Hour), "b"))
	assert.Equal(t, "v4", c.head("b"), "synced again after the full copy")
}

// TestAPeerWithNoRunInCommonIsStranded pins that a peer holding runs, none of
// which the source holds, is not replaced without an administrator asking.
func TestAPeerWithNoRunInCommonIsStranded(t *testing.T) {
	o := newTestT(t)
	c := newFakeCluster(o)
	now := time.Date(2026, 10, 9, 10, 0, 0, 0, time.UTC)

	c.node("b")[o.runPrefix("data")+"20200101T000000.000000Z.0a0a0a0a"] = c.newVolume("old", true)
	c.write("", "v1")
	err := c.sync(modeIncr, now, "b")
	require.ErrorIs(t, err, errStranded)
	assert.Empty(t, c.head("b"), "the peer is not replaced")
}

// TestAPeerInUseIsNotReplaced pins that the data of a peer running the
// service is not replaced.
func TestAPeerInUseIsNotReplaced(t *testing.T) {
	o := newTestT(t)
	c := newFakeCluster(o)
	now := time.Date(2026, 10, 9, 10, 0, 0, 0, time.UTC)

	c.write("", "v1")
	c.write("b", "b's own")
	c.used["b"] = true
	err := c.sync(modeIncr, now, "b")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "in use")
	assert.Equal(t, "b's own", c.head("b"))
}

// TestARunReceivedButNotInstalledIsInstalled pins that a sync stopping
// between the receive and the install is completed by the next one.
func TestARunReceivedButNotInstalledIsInstalled(t *testing.T) {
	o := newTestT(t)
	c := newFakeCluster(o)
	now := time.Date(2026, 10, 9, 10, 0, 0, 0, time.UTC)

	c.write("", "v1")
	c.used["b"] = true
	require.Error(t, c.sync(modeIncr, now, "b"))
	c.used["b"] = false
	c.write("", "v2")
	require.NoError(t, c.sync(modeIncr, now.Add(time.Minute), "b"))
	assert.Equal(t, "v2", c.head("b"))
}

// TestAFailedInstallKeepsTheRunReceivedAsTheBase pins that the run a peer
// received, but could not install, stays on the source: a sync failing before the
// peer is back would delete the only run the two hold in common.
func TestAFailedInstallKeepsTheRunReceivedAsTheBase(t *testing.T) {
	o := newTestT(t)
	maxLag := time.Hour
	o.MaxLagAge = &maxLag
	c := newFakeCluster(o)
	now := time.Date(2026, 10, 9, 10, 0, 0, 0, time.UTC)

	c.write("", "v1")
	c.used["b"] = true
	require.Error(t, c.sync(modeIncr, now, "b"))
	st := c.state.Peers["b"]
	assert.Equal(t, newRunName(now, testRunID), st.Base)
	assert.Equal(t, now, st.FailedAt, "the peer is lagging")

	c.down["b"] = true
	c.write("", "v2")
	require.Error(t, c.sync(modeIncr, now.Add(time.Minute), "b"))
	assert.Contains(t, c.runNames(""), newRunName(now, testRunID), "the base of b is kept")
	assert.Equal(t, now, c.state.Peers["b"].FailedAt, "lagging since the first failure")

	c.down["b"], c.used["b"] = false, false
	require.NoError(t, c.sync(modeIncr, now.Add(2*time.Minute), "b"))
	assert.Equal(t, "v2", c.head("b"))
	assert.False(t, strings.HasSuffix(c.sends[len(c.sends)-1], "base="), "incremental")
	assert.Zero(t, c.state.Peers["b"].FailedAt)

	c.used["b"] = true
	require.Error(t, c.sync(modeIncr, now.Add(3*time.Minute), "b"))
	require.ErrorIs(t, c.sync(modeIncr, now.Add(2*time.Hour), "b"), errStranded, "max_lag_age counts the failed installs")
}

// A peer whose volume group is the one of the source lists the run the source
// just took: taken for one received and not installed, the volume of the source,
// in use, would be replaced.
func TestAPeerSharingTheVolumeGroupIsLeftAlone(t *testing.T) {
	c := newFakeCluster(newTestT(t))
	c.write("", "v1")
	c.shared = map[string]bool{"b": true}
	c.nodes["b"] = c.node("")
	head := c.node("")["data"]
	for _, mode := range []modeT{modeIncr, modeFull} {
		require.ErrorContains(t, c.sync(mode, time.Now(), "b"), "is shared")
		require.Same(t, head, c.node("")["data"])
		require.Empty(t, c.sends)
	}
}

func TestRunNames(t *testing.T) {
	now := time.Now()
	a, b := newRunName(now, newRunID()), newRunName(now, newRunID())
	assert.True(t, isRunName(a) && isRunName(b))
	assert.NotEqual(t, a, b, "two runs of the same time")
	for _, s := range []string{"", ".", "new", "20260102T150405.000000Z", "20260102T150405.000000Z.", "20260102T150405.000000Z.0A0a0a0a", "x.0a0a0a0a", a + ".0a0a0a0a"} {
		assert.False(t, isRunName(s), s)
	}
}

func TestTwoResourceIDsHaveTwoPrefixes(t *testing.T) {
	seen := map[string]string{}
	for _, rid := range []string{"sync#1", "sync#a_b", "sync#a.b", "sync#a-b", "sync#ab", "sync#a#b", "sync#a+2eb", "sync"} {
		o := &T{}
		if err := o.SetRID(rid); err != nil {
			continue
		}
		prefix := o.runPrefix("data")
		assert.Regexp(t, `^[a-zA-Z0-9+_.-]+$`, prefix, rid)
		assert.Empty(t, seen[prefix], "%s has the prefix %s too", rid, prefix)
		seen[prefix] = rid
	}
	assert.GreaterOrEqual(t, len(seen), 5)
	assert.Equal(t, "sync#1", seen["data_osync_sync.1_"])
}

// TestAFullCopyNotInstalledUnstrandsThePeer pins that a peer stranded, which
// received the full copy asked for it but could not install it, is sent the next
// run from it.
func TestAFullCopyNotInstalledUnstrandsThePeer(t *testing.T) {
	o := newTestT(t)
	maxLag := time.Hour
	o.MaxLagAge = &maxLag
	c := newFakeCluster(o)
	now := time.Date(2026, 10, 9, 10, 0, 0, 0, time.UTC)

	c.write("", "v1")
	require.NoError(t, c.sync(modeIncr, now, "b"))
	c.down["b"] = true
	require.Error(t, c.sync(modeIncr, now.Add(time.Minute), "b"))
	c.down["b"] = false
	require.ErrorIs(t, c.sync(modeIncr, now.Add(2*time.Hour), "b"), errStranded)

	c.used["b"] = true
	require.Error(t, c.sync(modeFull, now.Add(3*time.Hour), "b"))
	c.used["b"] = false
	c.write("", "v2")
	require.NoError(t, c.sync(modeIncr, now.Add(4*time.Hour), "b"))
	assert.Equal(t, "v2", c.head("b"))
	assert.False(t, strings.HasSuffix(c.sends[len(c.sends)-1], "base="), "incremental")
}
