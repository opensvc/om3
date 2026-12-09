package catrust

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/opensvc/om3/v3/core/node"
)

var t0 = time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

func trustNew(fp string, notBefore time.Time) node.Trust {
	return node.Trust{State: node.TrustNew, CAFingerprint: fp, CANotBefore: notBefore}
}

func TestDecide(t *testing.T) {
	nodes := []string{"n1", "n2", "n3"}
	ca1 := trustNew("ca1", t0.Add(-8*time.Second))
	ca2 := trustNew("ca2", t0.Add(-7*time.Second))
	ca3 := trustNew("ca3", t0.Add(-5*time.Second))
	cases := map[string]struct {
		local     string
		trust     node.Trust
		peers     map[string]node.Trust
		nodes     []string
		want      Decision
		wantIssue bool
	}{
		"established does nothing": {
			local: "n2", trust: node.Trust{State: node.TrustEstablished, CAFingerprint: "ca2"},
			peers: map[string]node.Trust{"n1": ca1}, nodes: nodes,
			want: Decision{Action: ActionNone},
		},
		"parallel: the earliest ca wins": {
			local: "n2", trust: ca2,
			peers: map[string]node.Trust{"n1": ca1, "n3": ca3}, nodes: nodes,
			want: Decision{Action: ActionAdopt, Source: "n1", CAFingerprint: "ca1"},
		},
		"parallel: the winner waits": {
			local: "n1", trust: ca1,
			peers: map[string]node.Trust{"n2": ca2, "n3": ca3}, nodes: nodes,
			want: Decision{Action: ActionWait},
		},
		"rolling: first node alone waits for its peers of v2": {
			local: "n1", trust: ca1,
			peers: map[string]node.Trust{}, nodes: nodes,
			want: Decision{Action: ActionWait},
		},
		"rolling: a later node adopts the ca of the first": {
			local: "n3", trust: ca3,
			peers: map[string]node.Trust{"n1": ca1, "n2": {State: node.TrustNew, CAFingerprint: "ca1", CANotBefore: ca1.CANotBefore}}, nodes: nodes,
			want: Decision{Action: ActionAdopt, Source: "n1", CAFingerprint: "ca1"},
		},
		"same not before: the lowest node name wins": {
			local: "n2", trust: trustNew("ca2", t0),
			peers: map[string]node.Trust{"n1": trustNew("ca1", t0)}, nodes: nodes,
			want: Decision{Action: ActionAdopt, Source: "n1", CAFingerprint: "ca1"},
		},
		"pending and silent peers are no candidates": {
			local: "n2", trust: ca2,
			peers: map[string]node.Trust{"n1": {State: node.TrustPending}}, nodes: nodes,
			want: Decision{Action: ActionWait},
		},
		"a peer out of the cluster is no candidate": {
			local: "n2", trust: ca2,
			peers: map[string]node.Trust{"n9": ca1}, nodes: nodes,
			want: Decision{Action: ActionWait},
		},
		"every node says the ca: established": {
			local: "n2", trust: trustNew("ca1", ca1.CANotBefore),
			peers: map[string]node.Trust{"n1": ca1, "n3": {State: node.TrustNew, CAFingerprint: "ca1"}}, nodes: nodes,
			want: Decision{Action: ActionEstablish},
		},
		"a node not heard yet: not established": {
			local: "n2", trust: trustNew("ca1", ca1.CANotBefore),
			peers: map[string]node.Trust{"n1": ca1}, nodes: nodes,
			want: Decision{Action: ActionWait},
		},
		"a peer of an established other ca: wait with an issue": {
			local: "n2", trust: ca2,
			peers: map[string]node.Trust{"n1": {State: node.TrustEstablished, CAFingerprint: "ca0"}}, nodes: nodes,
			want: Decision{Action: ActionWait}, wantIssue: true,
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			got := Decide(c.local, c.trust, c.peers, c.nodes)
			assert.Equal(t, c.wantIssue, got.Issue != "", "issue: %q", got.Issue)
			got.Issue = ""
			assert.Equal(t, c.want, got)
		})
	}
}

// The nodes converge whatever the order they hear each other in: each
// adopting the winner of the cas it knows, the cas said only ever fewer.
func TestDecideConverges(t *testing.T) {
	nodes := []string{"n1", "n2", "n3"}
	trust := map[string]node.Trust{
		"n1": trustNew("ca1", t0.Add(3*time.Second)),
		"n2": trustNew("ca2", t0.Add(1*time.Second)),
		"n3": trustNew("ca3", t0.Add(2*time.Second)),
	}
	// n1 first hears n3 only.
	d := Decide("n1", trust["n1"], map[string]node.Trust{"n3": trust["n3"]}, nodes)
	assert.Equal(t, Decision{Action: ActionAdopt, Source: "n3", CAFingerprint: "ca3"}, d)
	trust["n1"] = trust["n3"]
	for range 3 {
		for _, n := range nodes {
			peers := map[string]node.Trust{}
			for _, p := range nodes {
				if p != n {
					peers[p] = trust[p]
				}
			}
			if d := Decide(n, trust[n], peers, nodes); d.Action == ActionAdopt {
				trust[n] = trust[d.Source]
			}
		}
	}
	for _, n := range nodes {
		assert.Equal(t, "ca2", trust[n].CAFingerprint, n)
	}
	for _, n := range nodes {
		peers := map[string]node.Trust{}
		for _, p := range nodes {
			if p != n {
				peers[p] = trust[p]
			}
		}
		assert.Equal(t, ActionEstablish, Decide(n, trust[n], peers, nodes).Action, n)
	}
}
