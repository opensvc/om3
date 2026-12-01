package discover

import (
	"sort"
	"time"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/util/file"
)

type (
	// foreignRecheck asks the manager to check again whether the config of
	// path, judged foreign, is for this node after all: a peer may have put
	// it in the scope since, as one evaluating "{clusternodes}" once it
	// learned the node joined.
	foreignRecheck struct {
		path naming.Path

		// attempt is the number of the checks done before.
		attempt int
	}
)

// foreignRecheckMax is the number of the checks of a config judged foreign,
// the delays between them doubling from two seconds: two minutes in all.
const foreignRecheckMax = 6

// foreignRecheckDelay is the delay before the check, a variable for the tests.
var foreignRecheckDelay = func(attempt int) time.Duration {
	return 2 * time.Second << attempt
}

// inScopeElsewhere returns a peer other than except publishing the config of
// p, as recent as updatedAt or more, with this node in its scope.
//
// The scope of a config is evaluated by each node, as "{clusternodes}" with
// the cluster nodes it knows, and its update time is the one of the file: a
// node learning a change of the cluster nodes publishes a new scope for the
// same update time, and the peers do not learn it at once. A peer not having
// this node in the scope of a config is not enough to call it foreign while
// another, as recent, has.
func (t *Manager) inScopeElsewhere(p naming.Path, except string, updatedAt time.Time) (string, bool) {
	nodes := make([]string, 0)
	for node, cfg := range instance.ConfigData.GetByPath(p) {
		if node == t.localhost || node == except || cfg == nil {
			continue
		}
		if cfg.UpdatedAt.Before(updatedAt) || !inList(t.localhost, cfg.Scope) {
			continue
		}
		nodes = append(nodes, node)
	}
	if len(nodes) == 0 {
		return "", false
	}
	sort.Strings(nodes)
	return nodes[0], true
}

// inScopePeer returns the peer to fetch the config of p from when the most
// recent version the peers publish has this node in its scope, with that
// version. A more recent version without this node in its scope, as one
// removing it from the nodes of the object, says the config is foreign.
func (t *Manager) inScopePeer(p naming.Path) (string, instance.Config, bool) {
	var newest time.Time
	configs := instance.ConfigData.GetByPath(p)
	for node, cfg := range configs {
		if node == t.localhost || cfg == nil {
			continue
		}
		if cfg.UpdatedAt.After(newest) {
			newest = cfg.UpdatedAt
		}
	}
	nodes := make([]string, 0)
	for node, cfg := range configs {
		if node == t.localhost || cfg == nil {
			continue
		}
		if cfg.UpdatedAt.Equal(newest) && inList(t.localhost, cfg.Scope) {
			nodes = append(nodes, node)
		}
	}
	if len(nodes) == 0 {
		return "", instance.Config{}, false
	}
	sort.Strings(nodes)
	return nodes[0], *configs[nodes[0]], true
}

// scheduleForeignRecheck checks again, after the delay of the attempt,
// whether the config of p judged foreign is for this node after all.
//
// A config judged foreign is removed, or its fetch cancelled, and nothing
// fetched it again but a peer publishing it again: a peer publishing the
// scope having this node in it before the one judged foreign came, as with
// the peers of a node joining, never did, and the node was left without it.
func (t *Manager) scheduleForeignRecheck(p naming.Path, attempt int) {
	if attempt >= foreignRecheckMax {
		delete(t.foreignPending, p)
		return
	}
	t.foreignPending[p] = attempt
	time.AfterFunc(foreignRecheckDelay(attempt), func() {
		select {
		case t.cfgCmdC <- &foreignRecheck{path: p, attempt: attempt}:
		case <-t.ctx.Done():
		}
	})
}

// onForeignRecheck fetches the config judged foreign when a peer publishes
// its most recent version with this node in the scope, or checks again later.
func (t *Manager) onForeignRecheck(c *foreignRecheck) {
	p := c.path
	if attempt, ok := t.foreignPending[p]; !ok || attempt != c.attempt {
		// Settled, or checked again by a more recent judgement.
		return
	}
	s := p.String()
	switch {
	case file.Exists(p.ConfigFile()):
		delete(t.foreignPending, p)
		return
	case t.fetcherFrom[s] != "":
		// A fetch runs: its failure is retried.
		delete(t.foreignPending, p)
		return
	}
	if _, ok := t.disableRecover[p]; ok {
		// The icfg of the file removed as foreign is not done, and
		// its end recovers nothing: fetched now, the config landed
		// before that end, and its new icfg was started over the old
		// one, or lost. Checked again once it is done.
		//
		// Waiting for that end is not a check of the peers: the last
		// attempt is kept rather than the check dropped, for an icfg
		// ending late still to have the config fetched.
		t.scheduleForeignRecheck(p, min(c.attempt+1, foreignRecheckMax-1))
		return
	}
	if _, ok := t.cfgMTime[s]; ok {
		// An icfg of the config runs, or is ending on its file
		// removed: the config is not foreign, it is here or was, and
		// the recovery fetches it again once the icfg is done. Fetched
		// now, it landed before the icfg ended, with the update time
		// of the file removed, and was taken for unchanged: the node
		// kept the file and no instance.
		delete(t.foreignPending, p)
		return
	}
	peer, cfg, ok := t.inScopePeer(p)
	if !ok {
		t.scheduleForeignRecheck(p, c.attempt+1)
		return
	}
	delete(t.foreignPending, p)
	// As a fetch of the config announced by a peer: an instance the daemon
	// would start on its own lands stopped.
	needStoppedFlag := !p.Exists() && cfg.ActorConfig != nil && daemonStartsOnItsOwn(cfg.ActorConfig.Orchestrate) && len(cfg.Scope) > 1
	t.objectLogger(p).Infof("cfg: %s is not foreign: node %s has this node in its scope (%v), fetch it", s, peer, cfg.Scope)
	t.fetchConfigFromRemote(fetchArgs{path: p, peer: peer, updatedAt: cfg.UpdatedAt, needStoppedFlag: needStoppedFlag, scope: cfg.Scope})
}
