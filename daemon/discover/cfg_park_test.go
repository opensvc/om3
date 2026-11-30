package discover

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/daemon/remoteconfig"
	"github.com/opensvc/om3/v3/testhelper"
)

func shortProbeInterval(t *testing.T) {
	prev := peerProbeInterval
	peerProbeInterval = 10 * time.Millisecond
	t.Cleanup(func() { peerProbeInterval = prev })
}

// A peer not served, refusing the token, or failing, is the peer's fault; a
// peer having no such object is the object's, as a configuration the node
// can not read.
func TestIsPeerFault(t *testing.T) {
	p := naming.Path{Namespace: "root", Kind: naming.KindSvc, Name: "s1"}
	assert.True(t, isPeerFault(errors.New("dial tcp: connection refused")))
	assert.True(t, isPeerFault(fmt.Errorf("x: %w", remoteconfig.StatusError{Path: p, Code: 401})))
	assert.True(t, isPeerFault(remoteconfig.StatusError{Path: p, Code: 503}))
	assert.False(t, isPeerFault(remoteconfig.StatusError{Path: p, Code: 404}))
}

// The last attempt failing on the peer parks the fetch, and the peer is
// probed; a fetch from a peer parked already is parked at once, with no
// retry. The last attempt failing on the object waits for its next change.
func TestFetchFailedIsParked(t *testing.T) {
	shortRetryDelay(t)
	shortProbeInterval(t)
	p1 := naming.Path{Namespace: "root", Kind: naming.KindSvc, Name: "s1"}
	p2 := naming.Path{Namespace: "root", Kind: naming.KindSvc, Name: "s2"}
	m := newRetryTestManager(t)

	a := fetchArgs{path: p1, peer: "n1", updatedAt: time.Now(), scope: []string{"n1", "n2"}, attempt: fetchRetryMax}
	ctx := startTestFetcher(m, a)
	m.onFetchFailed(&fetchFailed{fetchArgs: a, ctx: ctx, err: errors.New("x509: certificate is valid for vip, not n1"), retry: true, peerFault: true})
	require.Contains(t, m.parkedPeer["n1"], p1.String())
	assert.Zero(t, m.parkedPeer["n1"][p1.String()].attempt)
	select {
	case i := <-m.cfgCmdC:
		probe, ok := i.(*peerProbe)
		require.True(t, ok, "%#v", i)
		assert.Equal(t, "n1", probe.peer)
	case <-time.After(time.Second):
		t.Fatal("no probe")
	}

	b := fetchArgs{path: p2, peer: "n1", updatedAt: time.Now(), scope: []string{"n1", "n2"}}
	ctx = startTestFetcher(m, b)
	m.onFetchFailed(&fetchFailed{fetchArgs: b, ctx: ctx, err: errors.New("refused"), retry: true, peerFault: true})
	assert.Contains(t, m.parkedPeer["n1"], p2.String(), "parked at once")

	c := fetchArgs{path: p2, peer: "n3", updatedAt: time.Now(), scope: []string{"n3", "n2"}, attempt: fetchRetryMax}
	ctx = startTestFetcher(m, c)
	m.onFetchFailed(&fetchFailed{fetchArgs: c, ctx: ctx, err: errors.New("can't eval nodes"), retry: true})
	assert.Contains(t, m.parkedObject, p2.String())
	assert.NotContains(t, m.parkedPeer, "n3")
}

// A probe of a peer whose parked fetches are all done forgets the peer; an
// event about a peer probes it at once, and a fetch succeeding from it
// fetches the parked ones again, from a peer announcing them.
func TestParkedFetchesAreFetchedAgain(t *testing.T) {
	testhelper.Setup(t)
	shortProbeInterval(t)
	p := naming.Path{Namespace: "root", Kind: naming.KindSvc, Name: "s1"}
	q := naming.Path{Namespace: "root", Kind: naming.KindSvc, Name: "s2"}
	m := newRetryTestManager(t)
	m.parkedPeer["n1"] = map[string]fetchArgs{p.String(): {path: p, peer: "n1", updatedAt: time.Now(), scope: []string{"n1"}}}
	m.onPeerProbe(&peerProbe{peer: "n1"})
	assert.NotContains(t, m.parkedPeer, "n1", "out of scope: nothing left to fetch")

	m.parkedPeer["n1"] = map[string]fetchArgs{q.String(): {path: q, peer: "n1", updatedAt: time.Now(), scope: []string{"n1", "n2"}}}
	m.probeNow("n1")
	select {
	case i := <-m.cfgCmdC:
		assert.Equal(t, &peerProbe{peer: "n1"}, i)
	case <-time.After(time.Second):
		t.Fatal("no probe on the event")
	}
	m.probeNow("n9")
	assert.NotContains(t, m.probeTimer, "n9", "no fetch parked from n9")

	m.onFetched(p, "n1")
	assert.NotContains(t, m.parkedPeer, "n1")
	assert.Equal(t, []naming.Path{q}, m.replay)
	m.drainReplay()
	assert.Empty(t, m.replay, "no peer announces it: dropped")
}

// A probe fetch failing on the object, not to be retried, says the peer
// serves: the other fetches parked on it are fetched again. A probe leaves
// the peer probed again, whatever its fetch becomes.
func TestAProbeEndsTheParking(t *testing.T) {
	testhelper.Setup(t)
	p := naming.Path{Namespace: "root", Kind: naming.KindSvc, Name: "s1"}
	q := naming.Path{Namespace: "root", Kind: naming.KindSvc, Name: "s2"}
	m := newRetryTestManager(t)
	a := fetchArgs{path: p, peer: "n1", updatedAt: time.Now(), scope: []string{"n1", "n2"}, probe: true}
	m.parkedPeer["n1"] = map[string]fetchArgs{
		p.String(): a,
		q.String(): {path: q, peer: "n1", updatedAt: time.Now(), scope: []string{"n1", "n2"}},
	}
	ctx := startTestFetcher(m, a)
	m.onFetchFailed(&fetchFailed{fetchArgs: a, ctx: ctx, err: errors.New("invalid scope")})
	assert.NotContains(t, m.parkedPeer, "n1", "the peer answered")
	assert.NotContains(t, m.parkedObject, p.String())

	m.parkedPeer["n1"] = map[string]fetchArgs{q.String(): {path: q, peer: "n1", updatedAt: time.Now(), scope: []string{"n1", "n2"}}}
	m.onPeerProbe(&peerProbe{peer: "n1"})
	assert.Contains(t, m.probeTimer, "n1", "probed again")
	m.dropParkedPeer("n1")
}

// A retry is from another peer announcing the same version, whose fetches
// are not parked, rather than the one that failed.
func TestRetryPeer(t *testing.T) {
	p := naming.Path{Namespace: "root", Kind: naming.KindSvc, Name: "s1"}
	updatedAt := time.Now()
	m := newRetryTestManager(t)
	a := fetchArgs{path: p, peer: "n1", updatedAt: updatedAt}
	assert.Equal(t, "n1", m.retryPeer(a), "no other peer")
	instance.ConfigData.Set(p, "n3", &instance.Config{Path: p, UpdatedAt: updatedAt})
	t.Cleanup(func() { instance.ConfigData.Unset(p, "n3") })
	assert.Equal(t, "n3", m.retryPeer(a))
	m.parkedPeer["n3"] = map[string]fetchArgs{}
	assert.Equal(t, "n1", m.retryPeer(a), "n3 parked")
}

// The retries of a fetch go from one peer announcing the version to
// another: the fetch failing on all of them is parked on each, so the first
// of them serving again fetches it, and its fetch forgets it on the others.
func TestAFetchIsParkedOnEveryPeerItFailedOn(t *testing.T) {
	shortRetryDelay(t)
	p := naming.Path{Namespace: "root", Kind: naming.KindSvc, Name: "s1"}
	updatedAt := time.Now()
	m := newRetryTestManager(t)
	for _, n := range []string{"n1", "n3"} {
		instance.ConfigData.Set(p, n, &instance.Config{Path: p, UpdatedAt: updatedAt})
	}
	t.Cleanup(func() {
		instance.ConfigData.Unset(p, "n1")
		instance.ConfigData.Unset(p, "n3")
	})
	a := fetchArgs{path: p, peer: "n1", updatedAt: updatedAt, scope: []string{"n1", "n2", "n3"}}
	for range fetchRetryMax + 1 {
		ctx := startTestFetcher(m, a)
		m.onFetchFailed(&fetchFailed{fetchArgs: a, ctx: ctx, err: errors.New("refused"), retry: true, peerFault: true})
		if len(m.parkedPeer) > 0 {
			break
		}
		select {
		case i := <-m.cfgCmdC:
			retry, ok := i.(*fetchRetry)
			require.True(t, ok, "%#v", i)
			a = retry.fetchArgs
			a.peer = m.retryPeer(a)
		case <-time.After(time.Second):
			t.Fatal("no retry")
		}
	}
	assert.Contains(t, m.parkedPeer["n1"], p.String())
	assert.Contains(t, m.parkedPeer["n3"], p.String())
	assert.Empty(t, m.parkedPeer["n1"][p.String()].failedOn)

	m.probeNow("n1")
	assert.Contains(t, m.probeTimer, "n1", "the first peer probed")
	m.onFetched(p, "n1")
	for peer, parked := range m.parkedPeer {
		assert.NotContains(t, parked, p.String(), peer)
	}
	m.dropParkedPeer("n1")
	m.dropParkedPeer("n3")
}
