package catrust

import (
	"fmt"
	"slices"

	"github.com/opensvc/om3/v3/core/node"
)

type (
	// Action is what a node of a new ca does next.
	Action int

	// Decision is what Decide says a node does next.
	Decision struct {
		Action Action

		// Source is the node to fetch the ca from, for ActionAdopt.
		Source string

		// CAFingerprint is the fingerprint of the ca to adopt, for
		// ActionAdopt: the ca fetched must be this one.
		CAFingerprint string

		// Issue says why the nodes can not agree, for ActionWait.
		Issue string
	}
)

const (
	// ActionNone is for a node whose ca is established: nothing to do.
	ActionNone Action = iota

	// ActionWait is for a node whose ca won among the ones known, not yet
	// said by every cluster node.
	ActionWait

	// ActionAdopt is for a node whose ca lost: it fetches the one of
	// Source.
	ActionAdopt

	// ActionEstablish is for a node whose ca every cluster node says: it
	// removes its marker and says its trust established.
	ActionEstablish
)

func (t Action) String() string {
	switch t {
	case ActionNone:
		return "none"
	case ActionWait:
		return "wait"
	case ActionAdopt:
		return "adopt"
	case ActionEstablish:
		return "establish"
	default:
		return fmt.Sprintf("action(%d)", int(t))
	}
}

// Decide says what the local node does next, from its trust, the trust its
// peers say, and the cluster nodes.
//
// Only a node of a new ca acts. Its ca is established once every cluster
// node says it. Else the new ca of the earliest not before wins, then the
// one of the lowest node name: the nodes known are enough, as a node heard
// later with an earlier ca wins then, and the nodes of the former winner
// adopt it in turn, the cas said only ever fewer. A peer saying nothing, an
// agent before it, or pending, its listener not yet started, is not a
// candidate.
//
// A peer saying an established ca of another fingerprint is a node whose
// cluster agreed on a ca before this node bootstrapped its own, as a node
// reinstalled: that ca is not served to this node, so the decision is to
// wait, with an issue.
func Decide(localNode string, local node.Trust, peers map[string]node.Trust, clusterNodes []string) Decision {
	if local.State != node.TrustNew {
		return Decision{Action: ActionNone}
	}
	agreed := true
	for _, n := range clusterNodes {
		if n == localNode {
			continue
		}
		p, ok := peers[n]
		if !ok || !p.State.IsDefinitive() || p.CAFingerprint != local.CAFingerprint {
			agreed = false
			break
		}
	}
	if agreed {
		return Decision{Action: ActionEstablish}
	}

	names := make([]string, 0, len(peers))
	for n := range peers {
		if slices.Contains(clusterNodes, n) && n != localNode {
			names = append(names, n)
		}
	}
	slices.Sort(names)

	for _, n := range names {
		p := peers[n]
		if p.State == node.TrustEstablished && p.CAFingerprint != local.CAFingerprint {
			return Decision{
				Action: ActionWait,
				Issue:  fmt.Sprintf("peer %s says an established ca %s, this node a new one %s", n, short(p.CAFingerprint), short(local.CAFingerprint)),
			}
		}
	}

	winnerNode, winner := localNode, local
	for _, n := range names {
		p := peers[n]
		if p.State != node.TrustNew || p.CAFingerprint == "" {
			continue
		}
		if wins(n, p, winnerNode, winner) {
			winnerNode, winner = n, p
		}
	}
	if winner.CAFingerprint == local.CAFingerprint {
		return Decision{Action: ActionWait}
	}
	// Any node holding the winning ca serves it: the lowest name.
	for _, n := range names {
		p := peers[n]
		if p.State == node.TrustNew && p.CAFingerprint == winner.CAFingerprint {
			return Decision{Action: ActionAdopt, Source: n, CAFingerprint: winner.CAFingerprint}
		}
	}
	return Decision{Action: ActionAdopt, Source: winnerNode, CAFingerprint: winner.CAFingerprint}
}

// wins tells the ca of node a, of trust ta, wins over the one of node b.
func wins(a string, ta node.Trust, b string, tb node.Trust) bool {
	switch {
	case ta.CANotBefore.Before(tb.CANotBefore):
		return true
	case tb.CANotBefore.Before(ta.CANotBefore):
		return false
	default:
		return a < b
	}
}

func short(fp string) string {
	if len(fp) > 12 {
		return fp[:12]
	}
	return fp
}
