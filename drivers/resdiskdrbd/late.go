//go:build linux

package resdiskdrbd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/opensvc/om3/v3/core/actioncontext"
	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/drbd"
	"github.com/opensvc/om3/v3/util/file"
	"github.com/opensvc/om3/v3/util/hostname"
)

type (
	// lateRecord says the replica of this node misses writes, kept in the
	// var dir of the resource until a resync brings them: once the node
	// that wrote them is lost, nothing else tells.
	//
	// drbd does not tell it either. A secondary cut from its primary reads
	// its own disk UpToDate while the primary keeps writing, and is
	// promoted without a word.
	lateRecord struct {
		// Since is when this node found its replica late, by its clock.
		Since time.Time `json:"since"`

		// Sources are the nodes that said they wrote data this node did
		// not receive. It is empty when the local disk said it is not up
		// to date.
		Sources []string `json:"sources,omitempty"`
	}

	// peerSayings is what the instances of the other nodes there say of the
	// replica of this node.
	peerSayings struct {
		// late are the nodes saying it misses writes they have.
		late []string

		// silent are the nodes that do not say, whatever the status of
		// their resource: its drbd is down or not read, it is disabled,
		// or their agent does not tell. They may have writes this
		// replica misses.
		silent []string
	}
)

// errLateRecord says the late record is there and not readable.
var errLateRecord = errors.New("the late record does not say if this replica misses writes")

// latePeersTimeout bounds the question asked to the daemon: a status is not
// held by a daemon that does not answer.
const latePeersTimeout = 5 * time.Second

// askPeers returns what the other instances of p say, of the resource rid, of
// the replica of localhost, as the daemon of this node knows the instances. It
// is replaced by the tests.
var askPeers = func(ctx context.Context, p naming.Path, rid, localhost string) (peerSayings, error) {
	c, err := client.New()
	if err != nil {
		return peerSayings{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, latePeersTimeout)
	defer cancel()
	selector := p.String()
	resp, err := c.GetInstancesWithResponse(ctx, &api.GetInstancesParams{Path: &selector})
	if err != nil {
		return peerSayings{}, err
	}
	if resp.JSON200 == nil {
		return peerSayings{}, fmt.Errorf("get the instances of %s: %s", p, resp.Status())
	}
	return newPeerSayings(resp.JSON200.Items, p, rid, localhost), nil
}

func newPeerSayings(items api.InstanceItems, p naming.Path, rid, localhost string) peerSayings {
	var t peerSayings
	for _, item := range items {
		if item.Meta.Node == localhost || item.Meta.Object != p.String() {
			continue
		}
		var l []string
		if item.Data.Status != nil {
			l = item.Data.Status.Resources[rid].LatePeers
		}
		// A node says only with the list it read: its status tells
		// nothing, a state to add to a list of them each time.
		switch {
		case l == nil:
			t.silent = append(t.silent, item.Meta.Node)
		case slices.Contains(l, localhost):
			t.late = append(t.late, item.Meta.Node)
		}
	}
	slices.Sort(t.late)
	slices.Sort(t.silent)
	return t
}

// latePeers returns the peers whose replica misses writes this node has: all
// those not in sync with a primary, which writes on, and for a secondary,
// those missing writes it has. A peer counted out of sync and not known to miss
// some is late too: left out, it would be told it is not, and with no list, the
// others known late would not be told. It is nil, not read, with a role that
// does not tell which.
func latePeers(st drbd.Status) []string {
	if st.Role != "Primary" && st.Role != "Secondary" {
		return nil
	}
	l := make([]string, 0)
	for _, c := range st.Connections {
		if c.IsInSync() {
			continue
		}
		if st.Role == "Primary" || c.MissesWrites() != drbd.AheadNo {
			l = append(l, c.Name)
		}
	}
	return l
}

func (t *T) lateFile() string {
	return filepath.Join(t.VarDir(), "late")
}

func (t *T) loadLate() (*lateRecord, error) {
	b, err := os.ReadFile(t.lateFile())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var rec lateRecord
	if err := json.Unmarshal(b, &rec); err != nil {
		return nil, fmt.Errorf("%s: %w", t.lateFile(), err)
	}
	return &rec, nil
}

func (t *T) saveLate(rec *lateRecord) error {
	if rec == nil {
		if err := os.Remove(t.lateFile()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(t.VarDir(), 0o755); err != nil {
		return err
	}
	// Renamed into place, as a status may read it meanwhile, and synced, as
	// a power loss would leave it empty.
	tmp := t.lateFile() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	if err := file.Sync(tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, t.lateFile()); err != nil {
		return err
	}
	return file.Sync(t.VarDir())
}

// evalLate keeps the record of the lateness of the replica of this node, and
// has the status say when it breaches the recovery point objective. st is nil
// when the drbd resource is down on this node.
func (t *T) evalLate(ctx context.Context, st *drbd.Status) {
	t.lateSources = nil
	t.late = nil
	prev, err := t.loadLate()
	if err != nil {
		t.StatusLog().Error("late record: %s", err)
	}
	isSure := true
	if st == nil || (st.Role != "Primary" && !st.IsInSync()) {
		says, err := askPeers(ctx, t.Path, t.RID(), hostname.Hostname())
		if err != nil {
			// With no daemon to ask, the record tells.
			t.Log().Debugf("drbd %s: ask which peers find this replica late: %s", t.Res, err)
		}
		t.lateSources = notInSync(st, says.late)
		isSure = err == nil && len(says.silent) == 0
	}
	rec := nextLate(prev, st, t.lateSources, t.isAlone(), time.Now())
	// A record not readable is made again from what is seen now, once the
	// peers all say: removed before, a start would find no record, and
	// promote a replica it does not know late.
	if (err == nil && !rec.equal(prev)) || (err != nil && isSure) {
		if err := t.saveLate(rec); err != nil {
			t.StatusLog().Error("late record: %s", err)
		}
	}
	if rec == nil {
		return
	}
	t.late = rec
	t.StatusLog().RPOBreachesAt(rec.Since.Add(t.maxDelay()))
}

// notInSync returns the nodes of l this node is not in sync with: a peer back
// in sync says so a moment later than drbd does here.
func notInSync(st *drbd.Status, l []string) []string {
	if st == nil {
		return l
	}
	return slices.DeleteFunc(slices.Clone(l), func(nodename string) bool {
		c := st.Connection(nodename)
		return c != nil && c.IsInSync()
	})
}

// nextLate returns the record to keep after prev, nil when the replica of this
// node holds the writes of its peers.
//
// A replica found late is so until it is in sync with each node that said so,
// as one of them may have writes the others miss, or with the primary, which
// has the data in use. Another secondary may miss them too. The node promoted
// is the one the data is replicated from, its replica no longer late.
//
// isAlone says the object has no other node: the ones that said it are removed,
// and so are the writes they had. The connections do not tell it: a down the
// kernel refused has deleted them all, and left the disk up to date.
func nextLate(prev *lateRecord, st *drbd.Status, sources []string, isAlone bool, now time.Time) *lateRecord {
	if st != nil && st.Role == "Primary" {
		return nil
	}
	var kept []string
	if prev != nil {
		kept = sourcesLeft(prev.Sources, st)
	}
	if len(sources) > 0 || (st != nil && !st.IsUpToDate()) {
		rec := &lateRecord{Since: now, Sources: union(kept, sources)}
		if prev != nil {
			rec.Since = prev.Since
		}
		return rec
	}
	if prev != nil && len(prev.Sources) > 0 && isAlone {
		return nil
	}
	if prev == nil || st == nil {
		return prev
	}
	if len(kept) > 0 {
		return &lateRecord{Since: prev.Since, Sources: kept}
	}
	if slices.ContainsFunc(st.Connections, drbd.StatusConnection.IsInSync) {
		// In sync with them all, or the local disk alone said it was
		// late, or the nodes that said it are no longer members.
		return nil
	}
	return prev
}

// isAlone says the object has no other node than this one.
func (t *T) isAlone() bool {
	return len(t.Nodes) == 1 && t.Nodes[0] == hostname.Hostname()
}

// sourcesLeft returns the nodes of l the replica of this node is still to be
// in sync with to hold their writes. A disk not up to date is in sync with
// nobody yet.
func sourcesLeft(l []string, st *drbd.Status) []string {
	if st == nil || !st.IsUpToDate() {
		return l
	}
	if slices.ContainsFunc(st.Connections, func(c drbd.StatusConnection) bool {
		return c.PeerRole == "Primary" && c.IsInSync()
	}) {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(l), func(nodename string) bool {
		c := st.Connection(nodename)
		return c == nil || c.IsInSync()
	})
}

// union returns the nodes of a and b, sorted.
func union(a, b []string) []string {
	l := slices.Concat(a, b)
	slices.Sort(l)
	return slices.Compact(l)
}

func (t *lateRecord) equal(o *lateRecord) bool {
	if t == nil || o == nil {
		return t == o
	}
	return t.Since.Equal(o.Since) && slices.Equal(t.Sources, o.Sources)
}

// maxDelay is how long the replica may be late before it breaches the recovery
// point objective.
func (t *T) maxDelay() time.Duration {
	if t.MaxDelay == nil {
		return 0
	}
	return *t.MaxDelay
}

// lateReason says why a start here would lose data a peer has, and "" when
// none says so.
func (t *T) lateReason(st drbd.Status) string {
	if t.late == nil || len(t.lateSources) == 0 {
		return ""
	}
	return fmt.Sprintf("drbd %s misses writes of %s since %s (peers: %s)",
		t.Res, strings.Join(t.lateSources, ","), t.late.Since.Local().Format(time.RFC3339), st.Peers())
}

// waitNotLate waits, before a promotion, for the writes this replica misses to
// be resynced from the peers there having them, and fails after
// waitConnectedTimeout with none of them connected: drbd reads the disk of a
// replica cut from its primary UpToDate, and promotes it without those writes,
// which leaves a split brain.
//
// The daemon knows the peers there. The writes of a node lost are lost: the
// start goes on, as it does when forced. A node there that does not say has its
// writes still: the record tells if this replica misses some, and one not
// readable is taken as naming all of them. It tells too with the daemon down,
// nothing saying then if the peers are there: only an operator starts, who can
// force. A daemon that fails to answer is asked again, as it may know a peer
// having the writes.
func (t *T) waitNotLate(ctx context.Context, dev DRBDDriver) error {
	begin := time.Now()
	waiting := false
	for {
		st, err := dev.Status(ctx)
		if err != nil {
			return err
		}
		if !st.IsUpToDate() {
			// The resync began: it has the time the start has left.
			if err := t.waitUpToDate(ctx, dev); err != nil {
				return err
			}
			continue
		}
		if st.IsInSync() && len(st.Connections) > 0 {
			// A drbd with no connection is in sync with nobody, as one
			// of a single node, or one whose peers were removed.
			return nil
		}
		if t.isAlone() {
			return nil
		}
		l, recErr, err := t.lateFrom(ctx)
		if errors.Is(err, errLateRecord) {
			// Asked again, it would say no more.
			reason := fmt.Sprintf("drbd %s: %s (peers: %s)", t.Res, err, st.Peers())
			if actioncontext.IsForce(ctx) {
				t.Log().Warnf("%s: promote without knowing, as forced", reason)
				return nil
			}
			return fmt.Errorf("%s: start with --force to promote without knowing", reason)
		}
		if err != nil {
			reason := fmt.Sprintf("drbd %s: the daemon did not say if a peer has writes this replica misses: %s (peers: %s)", t.Res, err, st.Peers())
			if actioncontext.IsForce(ctx) {
				t.Log().Warnf("%s: promote without knowing, as forced", reason)
				return nil
			}
			if time.Since(begin) >= waitConnectedTimeout {
				return fmt.Errorf("%s: start with --force to promote without knowing", reason)
			}
			select {
			case <-ctx.Done():
				return fmt.Errorf("%s: %w", reason, ctx.Err())
			case <-time.After(waitUpToDateInterval):
			}
			continue
		}
		sources, diverged := splitDiverged(st, notInSync(&st, l))
		if len(diverged) > 0 && !waiting {
			t.Log().Warnf("drbd %s: split brain, this node and %s each have writes the other misses", t.Res, strings.Join(diverged, ","))
		}
		if len(sources) == 0 {
			return nil
		}
		reason := fmt.Sprintf("drbd %s misses writes of %s (peers: %s)", t.Res, strings.Join(sources, ","), st.Peers())
		if recErr != nil {
			reason = fmt.Sprintf("drbd %s may miss writes of %s, the late record is not readable: %s (peers: %s)", t.Res, strings.Join(sources, ","), recErr, st.Peers())
		}
		if actioncontext.IsForce(ctx) {
			t.Log().Warnf("%s: promote without them, as forced", reason)
			return nil
		}
		if time.Since(begin) >= waitConnectedTimeout {
			return fmt.Errorf("%s, and is not connected to resync them: repair the replication link, start their drbd if it is down, or start with --force to lose them", reason)
		}
		if !waiting {
			t.Log().Infof("%s: wait for the resync before promoting", reason)
			waiting = true
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s: %w", reason, ctx.Err())
		case <-time.After(waitUpToDateInterval):
		}
	}
}

// lateFrom returns the nodes having writes this replica misses: the ones saying
// so, and of the ones that do not say, those the record names, or all of them
// when it is not readable, which recErr says. err is errLateRecord when it is
// not and the daemon is down, which leaves no node to wait for, or says the
// daemon runs and did not answer.
func (t *T) lateFrom(ctx context.Context) (l []string, recErr, err error) {
	says, err := askPeers(ctx, t.Path, t.RID(), hostname.Hostname())
	isDaemonDown := client.IsDaemonDown(err)
	if err != nil && !isDaemonDown {
		return nil, nil, err
	}
	if !isDaemonDown && len(says.silent) == 0 {
		return says.late, nil, nil
	}
	l = says.late
	rec, err := t.loadLate()
	if err != nil {
		if isDaemonDown {
			return nil, nil, fmt.Errorf("%w: %w", errLateRecord, err)
		}
		return append(l, says.silent...), err, nil
	}
	if rec != nil {
		for _, nodename := range rec.Sources {
			if isDaemonDown || slices.Contains(says.silent, nodename) {
				l = append(l, nodename)
			}
		}
	}
	return l, nil, nil
}

// splitDiverged returns the nodes of l whose writes this node misses without
// having writes they miss, and the others: a split brain, which refusing a
// start on this node would not prevent, where it may be the one last used.
func splitDiverged(st drbd.Status, l []string) (sources, diverged []string) {
	for _, nodename := range l {
		if c := st.Connection(nodename); c != nil && c.MissesWrites() == drbd.AheadYes {
			diverged = append(diverged, nodename)
		} else {
			sources = append(sources, nodename)
		}
	}
	return
}
