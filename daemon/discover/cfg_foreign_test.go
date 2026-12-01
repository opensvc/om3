package discover

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/file"
	"github.com/opensvc/om3/v3/util/pubsub"
)

// newForeignTestManager is a manager on the node n2, of a cluster n1 n2 n3.
func newForeignTestManager(t *testing.T) *Manager {
	t.Helper()
	m := newRetryTestManager(t)
	m.retainForeignConfigFor = make(map[naming.Path][]string)
	m.instanceConfigFor = make(map[naming.Path]*msgbus.InstanceConfigFor)
	m.disableRecover = make(map[naming.Path]time.Time)
	m.foreignPending = make(map[naming.Path]int)
	return m
}

func shortForeignRecheckDelay(t *testing.T) {
	prev := foreignRecheckDelay
	foreignRecheckDelay = func(int) time.Duration { return time.Millisecond }
	t.Cleanup(func() { foreignRecheckDelay = prev })
}

// installTestConfig makes the config file of p, modified at updatedAt, as a
// fetch installs it.
func installTestConfig(t *testing.T, p naming.Path, updatedAt time.Time) string {
	t.Helper()
	cfgFile := p.ConfigFile()
	require.NoError(t, os.MkdirAll(filepath.Dir(cfgFile), 0o755))
	require.NoError(t, os.WriteFile(cfgFile, []byte("[DEFAULT]\nnodes = {clusternodes}\n"), 0o644))
	require.NoError(t, os.Chtimes(cfgFile, updatedAt, updatedAt))
	require.NoError(t, os.MkdirAll(rawconfig.Paths.Backup, 0o755))
	return cfgFile
}

// setPeerConfig sets the config of p a peer publishes, unset at the end of
// the test.
func setPeerConfig(t *testing.T, p naming.Path, node string, updatedAt time.Time, scope ...string) instance.Config {
	t.Helper()
	cfg := instance.Config{Path: p, UpdatedAt: updatedAt, Scope: scope}
	instance.ConfigData.Set(p, node, &cfg)
	t.Cleanup(func() { instance.ConfigData.Unset(p, node) })
	return cfg
}

// A peer publishing the config of an object without this node in its scope,
// as one evaluating "{clusternodes}" before it learned this node joined, does
// not make it foreign while another peer, as recent, has this node in it: the
// config just fetched is kept.
func TestForeignKeptWhileAnotherPeerHasTheNodeInScope(t *testing.T) {
	testhelper.Setup(t)
	p := naming.Path{Namespace: "root", Kind: naming.KindSvc, Name: "s1"}
	updatedAt := time.Now().Add(-time.Hour).Truncate(time.Second)
	cfgFile := installTestConfig(t, p, updatedAt)
	m := newForeignTestManager(t)

	setPeerConfig(t, p, "n1", updatedAt, "n1", "n2", "n3")
	stale := setPeerConfig(t, p, "n3", updatedAt, "n1", "n3")
	m.onRemoteConfigUpdated(p, "n3", stale)

	assert.FileExists(t, cfgFile, "the config is kept")
	assert.Empty(t, m.foreignPending, "nothing to check again")
}

// A config judged foreign is removed, then checked again: once a peer
// publishes it with this node in its scope, it is fetched again. Nothing did
// before but a new publication of the config, which a peer having this node
// in the scope already did never makes.
func TestForeignRemovedIsFetchedAgain(t *testing.T) {
	testhelper.Setup(t)
	shortForeignRecheckDelay(t)
	p := naming.Path{Namespace: "root", Kind: naming.KindSvc, Name: "s1"}
	updatedAt := time.Now().Add(-time.Hour).Truncate(time.Second)
	cfgFile := installTestConfig(t, p, updatedAt)
	m := newForeignTestManager(t)

	stale := setPeerConfig(t, p, "n1", updatedAt, "n1", "n3")
	m.onRemoteConfigUpdated(p, "n1", stale)
	assert.False(t, file.Exists(cfgFile), "the config judged foreign is removed")
	require.Contains(t, m.foreignPending, p, "and checked again")

	// Still foreign at the first check: checked again later.
	c := waitForeignRecheck(t, m)
	m.onForeignRecheck(c)
	require.Contains(t, m.foreignPending, p)
	assert.Empty(t, m.fetcherFrom)

	// A peer now has this node in the scope: the config is fetched.
	setPeerConfig(t, p, "n1", updatedAt, "n1", "n2", "n3")
	c = waitForeignRecheck(t, m)
	m.onForeignRecheck(c)
	assert.Equal(t, "n1", m.fetcherFrom[p.String()], "fetched again from the peer")
	assert.NotContains(t, m.foreignPending, p)
}

// A fetch cancelled because a peer published the config without this node in
// its scope is checked again too: the fetch ended without a retry.
func TestForeignCancelledFetchIsCheckedAgain(t *testing.T) {
	testhelper.Setup(t)
	shortForeignRecheckDelay(t)
	p := naming.Path{Namespace: "root", Kind: naming.KindSvc, Name: "s1"}
	updatedAt := time.Now().Add(-time.Hour).Truncate(time.Second)
	m := newForeignTestManager(t)
	ctx := startTestFetcher(m, fetchArgs{path: p, peer: "n1", updatedAt: updatedAt, scope: []string{"n1", "n2"}})

	stale := setPeerConfig(t, p, "n3", updatedAt, "n1", "n3")
	m.onRemoteConfigUpdated(p, "n3", stale)
	assert.Error(t, ctx.Err(), "the fetch is cancelled")
	require.Contains(t, m.foreignPending, p, "and checked again")
}

// An object never fetched, whose peers do not have this node in the scope, is
// not checked again: nothing was lost.
func TestForeignNeverFetchedIsNotCheckedAgain(t *testing.T) {
	testhelper.Setup(t)
	p := naming.Path{Namespace: "root", Kind: naming.KindSvc, Name: "s1"}
	m := newForeignTestManager(t)
	cfg := setPeerConfig(t, p, "n1", time.Now(), "n1", "n3")
	m.onRemoteConfigUpdated(p, "n1", cfg)
	assert.Empty(t, m.foreignPending)
}

// The check fetches nothing when the most recent version the peers publish
// has not this node in the scope, as one removing it from the nodes of the
// object, an older one having it.
func TestForeignRecheckFollowsTheMostRecentVersion(t *testing.T) {
	testhelper.Setup(t)
	shortForeignRecheckDelay(t)
	p := naming.Path{Namespace: "root", Kind: naming.KindSvc, Name: "s1"}
	updatedAt := time.Now().Add(-time.Hour).Truncate(time.Second)
	m := newForeignTestManager(t)
	setPeerConfig(t, p, "n1", updatedAt, "n1", "n2", "n3")
	setPeerConfig(t, p, "n3", updatedAt.Add(time.Minute), "n1", "n3")

	m.scheduleForeignRecheck(p, 0)
	m.onForeignRecheck(waitForeignRecheck(t, m))
	assert.Empty(t, m.fetcherFrom, "the most recent version is not for this node")

	_, _, ok := m.inScopePeer(p)
	assert.False(t, ok)
}

// The checks of a config judged foreign end after foreignRecheckMax.
func TestForeignRecheckGivesUp(t *testing.T) {
	testhelper.Setup(t)
	shortForeignRecheckDelay(t)
	p := naming.Path{Namespace: "root", Kind: naming.KindSvc, Name: "s1"}
	m := newForeignTestManager(t)
	m.scheduleForeignRecheck(p, 0)
	for i := 0; i < foreignRecheckMax; i++ {
		m.onForeignRecheck(waitForeignRecheck(t, m))
	}
	assert.NotContains(t, m.foreignPending, p, "given up")
	select {
	case i := <-m.cfgCmdC:
		t.Fatalf("checked again after giving up: %#v", i)
	case <-time.After(50 * time.Millisecond):
	}
}

func waitForeignRecheck(t *testing.T, m *Manager) *foreignRecheck {
	t.Helper()
	select {
	case i := <-m.cfgCmdC:
		c, ok := i.(*foreignRecheck)
		require.True(t, ok, "%#v", i)
		return c
	case <-time.After(time.Second):
		t.Fatal("no check")
		return nil
	}
}

// A check of a config judged foreign, due after the config was installed and
// its file removed by hand, fetches nothing while the icfg of the file
// removed is not done: fetched then, the file landed before the icfg ended,
// with the update time of the one removed, and was taken for unchanged, the
// node keeping the file and no instance. The recovery fetches it again, once
// the icfg is done.
func TestForeignRecheckLeavesARemovedFileToTheRecovery(t *testing.T) {
	testhelper.Setup(t)
	shortForeignRecheckDelay(t)
	p := naming.Path{Namespace: "root", Kind: naming.KindSvc, Name: "s1"}
	updatedAt := time.Now().Add(-time.Hour).Truncate(time.Second)
	m := newForeignTestManager(t)
	setPeerConfig(t, p, "n1", updatedAt, "n1", "n2", "n3")

	// Judged foreign, then installed: its icfg runs.
	m.scheduleForeignRecheck(p, 0)
	m.cfgMTime[p.String()] = updatedAt

	// The file removed by hand, the icfg not done yet.
	m.onForeignRecheck(waitForeignRecheck(t, m))
	assert.Empty(t, m.fetcherFrom, "nothing fetched while the icfg runs")
	assert.NotContains(t, m.foreignPending, p, "the check is over")
}

// A config installed drops the check of it judged foreign before: due later,
// the check would act on a config that is not foreign anymore.
func TestForeignRecheckDroppedOnInstall(t *testing.T) {
	testhelper.Setup(t)
	p := naming.Path{Namespace: "root", Kind: naming.KindSvc, Name: "s1"}
	updatedAt := time.Now().Add(-time.Hour).Truncate(time.Second)
	m := newForeignTestManager(t)
	m.foreignPending[p] = 0
	bus := pubsub.NewBus(t.Name())
	bus.Start(m.ctx)
	m.publisher = bus

	src := filepath.Join(t.TempDir(), "s1.conf")
	require.NoError(t, os.WriteFile(src, []byte("[DEFAULT]\nnodes = {clusternodes}\n"), 0o644))
	require.NoError(t, os.Chtimes(src, updatedAt, updatedAt))
	require.NoError(t, os.MkdirAll(filepath.Dir(p.ConfigFile()), 0o755))
	errC := make(chan error, 1)
	m.onRemoteConfigFetched(&msgbus.RemoteFileConfig{Path: p, Node: "n1", File: src, UpdatedAt: updatedAt, Ctx: m.ctx, Err: errC})
	require.NoError(t, <-errC)
	require.FileExists(t, p.ConfigFile())
	assert.NotContains(t, m.foreignPending, p, "the check is dropped")
}

// configFor is the InstanceConfigFor of the foreign config of p node3 holds,
// out of its own scope as a publisher of one is, without this node either.
func configFor(p naming.Path, updatedAt time.Time) *msgbus.InstanceConfigFor {
	return &msgbus.InstanceConfigFor{Path: p, Node: "n3", Scope: []string{"n1"}, UpdatedAt: updatedAt}
}

// A peer's foreign config without this node in its scope does not remove the
// config, nor disable its recovery, while another peer publishes a version as
// recent with this node in its scope.
func TestForeignConfigForKeptWhileAnotherPeerHasTheNodeInScope(t *testing.T) {
	for _, tracked := range []bool{false, true} {
		t.Run(map[bool]string{false: "icfg not started", true: "icfg running"}[tracked], func(t *testing.T) {
			testhelper.Setup(t)
			p := naming.Path{Namespace: "root", Kind: naming.KindSvc, Name: "s1"}
			updatedAt := time.Now().Add(-time.Hour).Truncate(time.Second)
			cfgFile := installTestConfig(t, p, updatedAt)
			m := newForeignTestManager(t)
			if tracked {
				m.cfgMTime[p.String()] = updatedAt
			}
			setPeerConfig(t, p, "n1", updatedAt, "n1", "n2")

			m.onInstanceConfigFor(configFor(p, updatedAt))
			assert.FileExists(t, cfgFile, "the config is kept")
			assert.Empty(t, m.disableRecover, "and its recovery")
			assert.Empty(t, m.foreignPending)
		})
	}
}

// A more recent version without this node in its scope removes the config,
// its icfg not recovering it.
func TestForeignConfigForRemovedForAMoreRecentVersion(t *testing.T) {
	testhelper.Setup(t)
	p := naming.Path{Namespace: "root", Kind: naming.KindSvc, Name: "s1"}
	updatedAt := time.Now().Add(-time.Hour).Truncate(time.Second)
	cfgFile := installTestConfig(t, p, updatedAt)
	m := newForeignTestManager(t)
	m.cfgMTime[p.String()] = updatedAt
	setPeerConfig(t, p, "n1", updatedAt, "n1", "n2")

	newer := updatedAt.Add(time.Minute)
	m.onInstanceConfigFor(configFor(p, newer))
	assert.NoFileExists(t, cfgFile, "the config is removed")
	assert.Equal(t, newer, m.disableRecover[p], "not recovered")
	assert.Empty(t, m.foreignPending, "nor checked again")
}

// With no peer having this node in the scope, the config is removed, as before.
func TestForeignConfigForRemovedWithoutAPeerHavingTheNodeInScope(t *testing.T) {
	testhelper.Setup(t)
	p := naming.Path{Namespace: "root", Kind: naming.KindSvc, Name: "s1"}
	updatedAt := time.Now().Add(-time.Hour).Truncate(time.Second)
	cfgFile := installTestConfig(t, p, updatedAt)
	m := newForeignTestManager(t)
	setPeerConfig(t, p, "n1", updatedAt, "n1")

	m.onInstanceConfigFor(configFor(p, updatedAt))
	assert.NoFileExists(t, cfgFile)
}

// A fetch of an older version cancelled by the foreign config of a peer is
// checked again when another peer has this node in the scope: the config is
// not here, and nothing else fetches it.
func TestForeignConfigForKeptChecksAgainACancelledFetch(t *testing.T) {
	testhelper.Setup(t)
	p := naming.Path{Namespace: "root", Kind: naming.KindSvc, Name: "s1"}
	updatedAt := time.Now().Add(-time.Hour).Truncate(time.Second)
	m := newForeignTestManager(t)
	ctx := startTestFetcher(m, fetchArgs{path: p, peer: "n2", updatedAt: updatedAt, scope: []string{"n1", "n2"}})
	newer := updatedAt.Add(time.Minute)
	setPeerConfig(t, p, "n1", newer, "n1", "n2")

	m.onInstanceConfigFor(configFor(p, newer))
	assert.Error(t, ctx.Err(), "the fetch of the older version is cancelled")
	assert.Contains(t, m.foreignPending, p, "and the config checked again")
}

// removeAsForeign installs the config of p at updatedAt, its icfg running,
// and has a stale peer remove it as foreign, as on a node joining.
func removeAsForeign(t *testing.T, m *Manager, p naming.Path, updatedAt time.Time) string {
	t.Helper()
	cfgFile := installTestConfig(t, p, updatedAt)
	m.cfgMTime[p.String()] = updatedAt
	stale := setPeerConfig(t, p, "n3", updatedAt, "n1", "n3")
	m.onRemoteConfigUpdated(p, "n3", stale)
	require.NoFileExists(t, cfgFile, "removed as foreign")
	require.Contains(t, m.disableRecover, p, "its icfg not to recover it")
	return cfgFile
}

// The check of a config removed as foreign waits for the end of the icfg of the
// file removed: fetched before, the config landed before that end, and got a
// second icfg, the end of the first one dropping its instance config.
func TestForeignRecheckWaitsTheIcfgOfTheRemovedFile(t *testing.T) {
	testhelper.Setup(t)
	shortForeignRecheckDelay(t)
	p := naming.Path{Namespace: "root", Kind: naming.KindSvc, Name: "s1"}
	updatedAt := time.Now().Add(-time.Hour).Truncate(time.Second)
	m := newForeignTestManager(t)
	cfgFile := removeAsForeign(t, m, p, updatedAt)
	setPeerConfig(t, p, "n1", updatedAt, "n1", "n2", "n3")

	m.onForeignRecheck(waitForeignRecheck(t, m))
	assert.Empty(t, m.fetcherFrom, "nothing fetched while the icfg of the file removed runs")
	assert.Equal(t, 1, m.foreignPending[p], "checked again")

	m.onInstanceConfigManagerDone(&msgbus.InstanceConfigManagerDone{Path: p, File: cfgFile})
	assert.Empty(t, m.disableRecover, "the icfg is done")

	m.onForeignRecheck(waitForeignRecheck(t, m))
	assert.Equal(t, "n1", m.fetcherFrom[p.String()], "fetched once the icfg is done")
}

// A peer publishing the config removed as foreign with this node in its scope,
// before the end of the icfg of the file removed, schedules the check of the
// foreign config instead of a fetch: fetched at once, the config landed before
// that end, and the first icfg never ended, keeping the recovery disabled.
func TestForeignRemovedWaitsTheIcfgEndOnAPeerUpdate(t *testing.T) {
	testhelper.Setup(t)
	p := naming.Path{Namespace: "root", Kind: naming.KindSvc, Name: "s1"}
	updatedAt := time.Now().Add(-time.Hour).Truncate(time.Second)
	m := newForeignTestManager(t)
	removeAsForeign(t, m, p, updatedAt)

	fresh := setPeerConfig(t, p, "n1", updatedAt, "n1", "n2", "n3")
	m.onRemoteConfigUpdated(p, "n1", fresh)
	assert.Empty(t, m.fetcherFrom, "not fetched before the end of the icfg")
	assert.Contains(t, m.foreignPending, p, "the check of the foreign config scheduled")
}

// The check of a config removed as foreign keeps waiting for the end of the
// icfg of the file removed past its last attempt: dropped, the config was not
// fetched when that icfg ended late, and stayed missing until a peer published
// it again.
func TestForeignRecheckKeepsWaitingALateIcfgEnd(t *testing.T) {
	testhelper.Setup(t)
	shortForeignRecheckDelay(t)
	p := naming.Path{Namespace: "root", Kind: naming.KindSvc, Name: "s1"}
	updatedAt := time.Now().Add(-time.Hour).Truncate(time.Second)
	m := newForeignTestManager(t)
	cfgFile := removeAsForeign(t, m, p, updatedAt)
	setPeerConfig(t, p, "n1", updatedAt, "n1", "n2", "n3")

	for i := 0; i < foreignRecheckMax+2; i++ {
		m.onForeignRecheck(waitForeignRecheck(t, m))
		require.Empty(t, m.fetcherFrom, "nothing fetched while the icfg runs")
		require.Contains(t, m.foreignPending, p, "still waiting at check %d", i+1)
	}

	m.onInstanceConfigManagerDone(&msgbus.InstanceConfigManagerDone{Path: p, File: cfgFile})
	m.onForeignRecheck(waitForeignRecheck(t, m))
	assert.Equal(t, "n1", m.fetcherFrom[p.String()], "fetched once the late icfg is done")
}
