package discover

import (
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/tombstone"
	"github.com/opensvc/om3/v3/daemon/remoteconfig"
	"github.com/opensvc/om3/v3/util/file"
)

// The fetches of the configurations announced by the peers are never given
// up, as v2 compared the configurations of every peer at each pass: a node
// that gave up stayed without the configuration, or with a former one,
// until it changed again.
//
// A fetch failing on the object, a configuration the node can not read or
// whose nodes it can not evaluate, or one the peer no longer has, waits for
// the next change of the object, or of the cluster configuration, which the
// nodes evaluate with: fetched again sooner, it would fail the same way.
//
// A fetch failing on the peer, which the node can not reach, which refuses
// its token, or whose certificate it refuses, is parked with the other
// fetches from that peer once its short retries are spent. A single fetch
// probes the peer, at once on an event saying it may serve again, as a
// heartbeat hearing it again, its listener changing, its certificate or the
// cluster authorities renewed, and every peerProbeInterval otherwise: some
// causes say nothing, as a firewall opened. A fetch succeeding from the peer
// fetches the parked ones again, node.max_parallel at a time, from the peer
// announcing the most recent configuration of each.

type (
	// peerProbe asks the manager to probe a peer whose fetches are parked.
	peerProbe struct {
		peer string
	}
)

// peerProbeInterval is the delay between two probes of a peer whose fetches
// are parked, when no event says it may serve again. A variable for the
// tests.
var peerProbeInterval = time.Minute

// isPeerFault says whether the fetch failed on the peer rather than on the
// object: anything but the configuration of the object read, or the peer
// saying it has no such object.
func isPeerFault(err error) bool {
	var statusErr remoteconfig.StatusError
	if errors.As(err, &statusErr) {
		return statusErr.Code != http.StatusNotFound
	}
	return true
}

// stillToFetch says whether the configuration of a is still to fetch: no
// node announced a more recent one, handled as it was announced, the node is
// in its scope, and no configuration as recent is installed.
func (t *Manager) stillToFetch(a fetchArgs) bool {
	if tombstone.Data.Kills(a.path.String(), a.updatedAt) {
		// Deleted or purged since: nothing to fetch, nor a probe of
		// the peer.
		return false
	}
	for _, cfg := range instance.ConfigData.GetByPath(a.path) {
		if cfg.UpdatedAt.After(a.updatedAt) {
			return false
		}
	}
	if !inList(t.localhost, a.scope) {
		return false
	}
	if !a.updatedAt.After(file.ModTime(a.path.ConfigFile())) {
		return false
	}
	if mtime, ok := t.cfgMTime[a.path.String()]; ok && !a.updatedAt.After(mtime) {
		return false
	}
	return true
}

// retryPeer returns the peer a fetch of a is tried again from: another peer
// announcing the same version, whose fetches are not parked, when one does,
// else the peer of a.
func (t *Manager) retryPeer(a fetchArgs) string {
	for n, cfg := range instance.ConfigData.GetByPath(a.path) {
		if n == t.localhost || n == a.peer || !cfg.UpdatedAt.Equal(a.updatedAt) {
			continue
		}
		if _, parked := t.parkedPeer[n]; parked {
			continue
		}
		return n
	}
	return a.peer
}

// parkPeerFetches parks the fetch of a on its peer and on every other peer
// its attempts failed on, as the retries go from one peer announcing the
// version to another: parked on the last one only, the fetch would wait
// for it while the one first failing serves again. The first of them
// serving fetches it, which forgets it on the others.
func (t *Manager) parkPeerFetches(a fetchArgs, err error) {
	peers := a.failedOn
	if !slices.Contains(peers, a.peer) {
		peers = append(slices.Clone(peers), a.peer)
	}
	a.failedOn = nil
	for _, peer := range peers {
		a.peer = peer
		t.parkPeerFetch(a, err)
	}
}

// parkPeerFetch parks the fetch of a until its peer serves again, and
// starts probing the peer when it is the first fetch parked from it.
func (t *Manager) parkPeerFetch(a fetchArgs, err error) {
	s := a.path.String()
	parked, ok := t.parkedPeer[a.peer]
	if !ok {
		parked = make(map[string]fetchArgs)
		t.parkedPeer[a.peer] = parked
		t.log.Warnf("cfg: node %s does not serve the configurations: %s: fetch them again when it is back, trying every %s", a.peer, err, peerProbeInterval)
		t.scheduleProbe(a.peer, peerProbeInterval)
	}
	a.attempt, a.probe = 0, false
	parked[s] = a
	t.objectLogger(a.path).Infof("cfg: fetch %s from %s when the node serves again", a.path, a.peer)
}

// parkObjectFetch keeps the fetch of a until the next change of the object,
// or of the cluster configuration.
func (t *Manager) parkObjectFetch(a fetchArgs, err error) {
	a.attempt, a.probe = 0, false
	t.parkedObject[a.path.String()] = a
	t.objectLogger(a.path).Warnf("cfg: fetch %s again on its next change: %s", a.path, err)
}

// scheduleProbe probes the peer after delay, unless a probe is scheduled
// already: a delay of zero replaces it, an event saying the peer may serve
// again.
func (t *Manager) scheduleProbe(peer string, delay time.Duration) {
	if timer, ok := t.probeTimer[peer]; ok {
		if delay > 0 {
			return
		}
		timer.Stop()
	}
	t.probeTimer[peer] = time.AfterFunc(delay, func() {
		select {
		case t.cfgCmdC <- &peerProbe{peer: peer}:
		case <-t.ctx.Done():
		}
	})
}

// probeNow probes the peers at once, the ones whose fetches are parked.
func (t *Manager) probeNow(peers ...string) {
	for _, peer := range peers {
		if peer == t.localhost {
			continue
		}
		if _, ok := t.parkedPeer[peer]; ok {
			t.scheduleProbe(peer, 0)
		}
	}
}

// probeAllNow probes at once every peer whose fetches are parked, as when the
// cluster authorities the node verifies the peers with change.
func (t *Manager) probeAllNow() {
	for peer := range t.parkedPeer {
		t.scheduleProbe(peer, 0)
	}
}

// onPeerProbe fetches one of the parked fetches of the peer, the fetches not
// to fetch anymore dropped.
func (t *Manager) onPeerProbe(c *peerProbe) {
	delete(t.probeTimer, c.peer)
	parked, ok := t.parkedPeer[c.peer]
	if !ok {
		return
	}
	busy := false
	for s, a := range parked {
		if !t.stillToFetch(a) {
			delete(parked, s)
			continue
		}
		if _, ok := t.fetcherFrom[s]; ok {
			busy = true
			continue
		}
		if cfg := instance.ConfigData.GetByPathAndNode(a.path, c.peer); cfg != nil && cfg.UpdatedAt.After(a.updatedAt) {
			a.updatedAt, a.scope = cfg.UpdatedAt, cfg.Scope
		}
		a.probe = true
		t.objectLogger(a.path).Infof("cfg: probe node %s, fetching %s", c.peer, a.path)
		t.fetchConfigFromRemote(a)
		// The probe ends the parking by its fetch, fetched or failed. A
		// fetch not started, or ending neither way, as a configuration
		// dropped once fetched, would leave the parked fetches with no
		// probe: the peer is probed again all the same.
		t.scheduleProbe(c.peer, peerProbeInterval)
		return
	}
	if len(parked) == 0 {
		delete(t.parkedPeer, c.peer)
		t.log.Infof("cfg: node %s: no configuration left to fetch from it", c.peer)
		return
	}
	if busy {
		t.scheduleProbe(c.peer, peerProbeInterval)
	}
}

// onProbeFailed handles the failure of the probe of a: the peer still not
// serving is probed again later, and a probe failing on the object leaves
// the object to its next change, and probes the peer with another fetch.
func (t *Manager) onProbeFailed(c *fetchFailed) {
	if c.peerFault {
		t.objectLogger(c.path).Infof("cfg: node %s still does not serve %s: %s: try again in %s", c.peer, c.path, c.err, peerProbeInterval)
		t.scheduleProbe(c.peer, peerProbeInterval)
		return
	}
	if parked, ok := t.parkedPeer[c.peer]; ok {
		delete(parked, c.path.String())
	}
	t.parkObjectFetch(c.fetchArgs, c.err)
	t.scheduleProbe(c.peer, 0)
}

// onFetched forgets the parked fetches of p, installed, and fetches again the
// ones parked from peer, which serves again.
func (t *Manager) onFetched(p naming.Path, peer string) {
	s := p.String()
	delete(t.parkedObject, s)
	for _, parked := range t.parkedPeer {
		delete(parked, s)
	}
	parked, ok := t.parkedPeer[peer]
	if !ok {
		return
	}
	delete(t.parkedPeer, peer)
	if timer, ok := t.probeTimer[peer]; ok {
		timer.Stop()
		delete(t.probeTimer, peer)
	}
	if len(parked) > 0 {
		t.log.Infof("cfg: node %s serves the configurations again: fetch the %d other parked", peer, len(parked))
	} else {
		t.log.Infof("cfg: node %s serves the configurations again", peer)
	}
	for _, a := range parked {
		t.replay = append(t.replay, a.path)
	}
}

// replayParkedObjects fetches again the fetches waiting for a change, as the
// cluster configuration the nodes of an object evaluate with.
func (t *Manager) replayParkedObjects() {
	for s, a := range t.parkedObject {
		delete(t.parkedObject, s)
		t.replay = append(t.replay, a.path)
	}
}

// dropParkedPeer forgets the fetches parked from a node leaving the cluster.
func (t *Manager) dropParkedPeer(peer string) {
	delete(t.parkedPeer, peer)
	if timer, ok := t.probeTimer[peer]; ok {
		timer.Stop()
		delete(t.probeTimer, peer)
	}
}

// drainReplay fetches the configurations to fetch again, so that no more than
// node.max_parallel fetches run, each from the peer announcing its most
// recent configuration, a peer whose fetches are parked last, and through
// the checks of an announce.
func (t *Manager) drainReplay() {
	limit := nodeMaxParallel(t.localhost)
	for len(t.replay) > 0 && len(t.fetcherFrom) < limit {
		p := t.replay[0]
		t.replay = t.replay[1:]
		if _, ok := t.fetcherFrom[p.String()]; ok {
			continue
		}
		peer, cfg := t.mostRecentReachablePeerConfig(p)
		if cfg == nil {
			continue
		}
		t.onRemoteConfigUpdated(p, peer, *cfg)
	}
}

// mostRecentReachablePeerConfig is mostRecentPeerConfig, a peer whose
// fetches are parked taken only when no other one announces as recent.
func (t *Manager) mostRecentReachablePeerConfig(p naming.Path) (string, *instance.Config) {
	peer, cfg := t.mostRecentPeerConfig(p)
	if cfg == nil {
		return peer, cfg
	}
	if _, parked := t.parkedPeer[peer]; !parked {
		return peer, cfg
	}
	for n, c := range instance.ConfigData.GetByPath(p) {
		if n == t.localhost || !c.UpdatedAt.Equal(cfg.UpdatedAt) || !t.inScope(c) {
			continue
		}
		if _, parked := t.parkedPeer[n]; !parked {
			return n, c
		}
	}
	return peer, cfg
}
