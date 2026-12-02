package discover

import (
	"context"
	"slices"
	"time"

	"github.com/opensvc/om3/v3/core/naming"
)

type (
	// fetchArgs is what a fetch of the configuration of an object from a
	// peer is started with, and started again with when it failed.
	fetchArgs struct {
		path            naming.Path
		peer            string
		updatedAt       time.Time
		needStoppedFlag bool
		scope           []string

		// attempt is the number of the attempts that failed before.
		attempt int

		// probe says the fetch probes a peer whose fetches are parked:
		// see cfg_park.go.
		probe bool

		// failedOn are the other peers the attempts before failed on,
		// which the fetch is parked on too: the peer serving again
		// first fetches it.
		failedOn []string
	}

	// fetchFailed is what a fetcher sends when it ends without a
	// configuration to install, for the manager to end it, and to fetch
	// again when retry is set.
	//
	// A fetcher ending silently stayed registered: every later fetch of the
	// object was refused as already in progress, until a peer wrote a more
	// recent configuration, or the daemon restarted.
	fetchFailed struct {
		fetchArgs
		ctx   context.Context
		err   error
		retry bool

		// peerFault says the fetch failed on the peer rather than on
		// the object: see isPeerFault.
		peerFault bool
	}

	// fetchRetry asks the manager to fetch again, once the delay of the
	// attempt passed.
	fetchRetry struct {
		fetchArgs
	}
)

// fetchRetryMax is the number of times a fetch is retried, the delays
// between the attempts doubling from one second.
const fetchRetryMax = 5

// fetchRetryDelay is the delay before the attempt, a variable for the tests.
var fetchRetryDelay = func(attempt int) time.Duration {
	return time.Second << (attempt - 1)
}

// onFetchFailed ends the fetcher that failed, unless another one replaced
// it, and retries it after a delay. Once the retries are spent, the fetch is
// parked, until its peer serves again or the object changes: see
// cfg_park.go. A fetch from a peer whose fetches are parked already, failing
// on the peer, is parked at once.
func (t *Manager) onFetchFailed(c *fetchFailed) {
	s := c.path.String()
	if t.fetcherCtx[s] != c.ctx {
		// Cancelled, or replaced by the fetch of a more recent
		// configuration, which is the one to follow.
		return
	}
	t.cancelFetcher(s)
	defer t.drainReplay()
	if !c.retry {
		if c.probe {
			// The peer answered: the other fetches parked on it
			// are fetched again.
			t.onFetched(c.path, c.peer)
		}
		return
	}
	if c.probe {
		t.onProbeFailed(c)
		return
	}
	log := t.objectLogger(c.path)
	if _, parked := t.parkedPeer[c.peer]; parked && c.peerFault {
		t.parkPeerFetches(c.fetchArgs, c.err)
		return
	}
	if c.attempt >= fetchRetryMax {
		if c.peerFault {
			t.parkPeerFetches(c.fetchArgs, c.err)
		} else {
			t.parkObjectFetch(c.fetchArgs, c.err)
		}
		return
	}
	args := c.fetchArgs
	args.attempt++
	if c.peerFault && !slices.Contains(args.failedOn, c.peer) {
		args.failedOn = append(slices.Clone(args.failedOn), c.peer)
	}
	delay := fetchRetryDelay(args.attempt)
	log.Infof("cfg: fetch %s from %s again in %s (attempt %d/%d): %s", c.path, c.peer, delay, args.attempt+1, fetchRetryMax+1, c.err)
	time.AfterFunc(delay, func() {
		select {
		case t.cfgCmdC <- &fetchRetry{fetchArgs: args}:
		case <-t.ctx.Done():
		}
	})
}

// onFetchRetry fetches again, unless the configuration is not to fetch
// anymore: another fetch runs, the node left the scope, a configuration as
// recent is installed, or a node announced a more recent one.
//
// A more recent configuration was handled as it was announced: fetched, or
// removed when it is not for this node. The retry, for the scope of the
// older one, would fetch from a peer not having the more recent one yet the
// configuration that removed this node, and install it again.
//
// The retry is from another peer announcing the same version when one does,
// rather than the one that failed.
func (t *Manager) onFetchRetry(c *fetchRetry) {
	s := c.path.String()
	if _, ok := t.fetcherFrom[s]; ok {
		return
	}
	if !t.stillToFetch(c.fetchArgs) {
		return
	}
	a := c.fetchArgs
	a.peer = t.retryPeer(a)
	t.objectLogger(a.path).Infof("cfg: fetch config %s from %s, attempt %d/%d", a.path, a.peer, a.attempt+1, fetchRetryMax+1)
	t.fetchConfigFromRemote(a)
}
