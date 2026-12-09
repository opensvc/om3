package nmon

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/daemon/catrust"
)

// caTrustIssueDelay is how long after it bootstrapped its ca a node not yet
// agreeing with every cluster node on one says it as an issue: the nodes of
// a cluster upgraded together agree in seconds, the ones upgraded one after
// the other as the last one is.
const caTrustIssueDelay = time.Hour

// caTrustIssue returns which cluster nodes do not say the ca of this node,
// once caTrustIssueDelay passed since it bootstrapped it, and "" before, or
// when its ca is established. A marker unreadable is an issue at once.
func (t *Manager) caTrustIssue(now time.Time) string {
	marker, err := catrust.ReadMarker()
	if err != nil {
		// the listener says the ca of this node new, a marker there
		// but unreadable: with no time to wait from, say it at once
		return fmt.Sprintf("%s: this node says its ca new until every cluster node says the same", err)
	}
	if marker == nil || now.Sub(marker.Since) < caTrustIssueDelay {
		return ""
	}
	local := node.TrustData.GetByNode(t.localhost)
	if local == nil {
		return ""
	}
	var others []string
	for _, n := range cluster.ConfigData.Get().Nodes {
		if n == t.localhost {
			continue
		}
		peer := node.TrustData.GetByNode(n)
		switch {
		case peer == nil:
			others = append(others, n+" (says nothing)")
		case peer.CAFingerprint != local.CAFingerprint:
			others = append(others, fmt.Sprintf("%s (%s)", n, peer.State))
		}
	}
	if len(others) == 0 {
		return ""
	}
	slices.Sort(others)
	return fmt.Sprintf("%s bootstrapped at %s is not yet the ca of every cluster node: the peers refuse each other's certificate and token until they share one, not agreeing: %s",
		naming.SecCa, marker.Since.Local().Format(time.RFC3339), strings.Join(others, ", "))
}

// onNodeTrustUpdated checks the ca trust issue again when a node says
// another trust, and arms the check of the end of caTrustIssueDelay.
func (t *Manager) onNodeTrustUpdated() {
	t.armCATrustTimer()
	t.checkCert()
	t.refreshNodeIssues()
}

// armCATrustTimer arms the timer of the end of caTrustIssueDelay since this
// node bootstrapped its ca, once.
func (t *Manager) armCATrustTimer() {
	if t.caTrustTimer != nil {
		return
	}
	marker, err := catrust.ReadMarker()
	if err != nil || marker == nil {
		return
	}
	t.caTrustTimer = time.NewTimer(max(time.Until(marker.Since.Add(caTrustIssueDelay)), 0) + time.Second)
}

// caTrustTimerC returns the channel of the ca trust timer, nil when it is
// not armed: a receive from it blocks.
func (t *Manager) caTrustTimerC() <-chan time.Time {
	if t.caTrustTimer == nil {
		return nil
	}
	return t.caTrustTimer.C
}
