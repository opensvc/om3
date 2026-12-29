//go:build linux

package ressynclv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// A sync run takes a read-only thin snapshot of the source volume, in its
// volume group:
//
//	<vg>/<lv>_osync_<rid>_<UTC time of the run>.<random id>
//
// and sends it to the peers, each receiving it in a snapshot of the same run in
// the volume group of its copy. The peer then replaces its destination volume by
// a writable snapshot of what it received.
//
// A peer is sent the blocks the run has and the newest run the two hold in
// common has not, its base, on a snapshot of its own copy of the base. Each peer
// has its own base: a peer that missed runs is sent the larger delta at the next
// one, while the others go on from theirs.
//
// The runs are recognized by their time and a random id, the clocks of two nodes
// being able to give the same time, which their copies keep: a volume has this name on a peer only once it is received whole, so the
// runs of a name have the same data. So a failover, which makes a peer the
// source, is read as any other run: the new source sends the old one the runs it
// took since, from the newest run they hold in common, the last one it received.
// And so is the failback.
//
// The writes a peer took after the newest run it holds in common with the
// source, as the old source taking writes after its last sync before a failover,
// are lost when the source syncs it: the destination volume of the peer is
// replaced by the run it is sent. A peer with its destination volume open is
// refused, as it runs the service.
//
// The source keeps the base of each peer, so a peer that misses runs holds the
// space its base holds in the thin pool of the source. A peer lagging for longer
// than max_lag_age has its base released, and is not sent anything until an
// administrator asks a full copy for it: the full copy replaces the destination
// volume of the peer, which is not a decision to take alone.

type (
	// run is the read-only snapshot a sync run took, or its copy.
	run struct {
		// Name is the UTC time of the run on the node that took it, and a
		// random id: its identity, on every node.
		Name string

		// ThinID is the device id of the snapshot in its thin pool. The
		// ids of a pool grow, which orders the runs of a node.
		ThinID int64
	}

	// peerState is what the source remembers of a peer.
	peerState struct {
		// Base is the name of the run the peer was last sent, which the
		// source keeps for the next incremental send.
		Base string `json:"base,omitempty"`

		// Candidates are the names of the runs the peer may hold in common
		// with a new source, the ones it received when another node was
		// the source: kept by the source until a send to the peer
		// succeeds, the base found among them.
		Candidates []string `json:"candidates,omitempty"`

		// FailedAt is when a sync of the peer, the send or the install,
		// first failed since the last one that succeeded. The peer is lagging since.
		FailedAt time.Time `json:"failed_at,omitzero"`

		// StrandedAt is when the source found it could send the peer no
		// increment, for StrandedReason. It takes a full copy asked by an
		// administrator to sync the peer again.
		StrandedAt     time.Time `json:"stranded_at,omitzero"`
		StrandedReason string    `json:"stranded_reason,omitempty"`
	}

	peerStates map[string]peerState

	// syncState is what the source remembers of its peers, in the var dir
	// of the resource.
	syncState struct {
		// LastRun is the name of the run the last sync of this node took.
		// The peers are what this node knew as the source: when the newest
		// run it holds is another one, another node was the source since,
		// and sent it this one, so what it knew of the peers is stale.
		LastRun string     `json:"last_run,omitempty"`
		Peers   peerStates `json:"peer,omitempty"`
	}

	// lvOps are the lvm operations a sync is made of. A nodename names the
	// peer to run them on, "" the local node. A location names the volume
	// the runs are of.
	lvOps interface {
		// listRuns lists the runs of the volume, oldest first.
		listRuns(ctx context.Context, nodename string, l location) ([]run, error)

		// checkPeer returns an error when the volume of nodename can not
		// be a copy, its volume group being the one of the source.
		checkPeer(ctx context.Context, nodename string, src, dst location) error

		// takeRun takes the run of the name of the volume. An error comes
		// with the name of a run that may exist, for the caller to delete.
		takeRun(ctx context.Context, l location, name string) (run, error)

		// send makes of the run r of src the same run of dst on nodename,
		// from the run base both hold when it is not nil.
		send(ctx context.Context, nodename string, src location, r run, base *run, dst location) error

		// installHead replaces the volume of nodename by a writable
		// snapshot of its run r.
		installHead(ctx context.Context, nodename string, l location, r run) error

		// deleteRuns deletes the runs of the volume but the ones named in
		// keep, and what a sync cut left of one.
		deleteRuns(ctx context.Context, nodename string, l location, keep []string) error

		// release releases what the operations hold on this node.
		release()
	}
)

const (
	defaultMaxLagAge = 24 * time.Hour

	// runInfix is what the name of the volumes a sync makes has after the
	// name of the volume they are of.
	runInfix = "_osync_"

	// runTimeFormat is the format of the time in the name of a run: when it was
	// taken at.
	runTimeFormat = "20060102T150405.000000Z"
)

var errStranded = errors.New("stranded")

// runIDRegexp matches the random id in the name of a run.
var runIDRegexp = regexp.MustCompile(`^[0-9a-f]{8}$`)

// newRunID returns the random id of a new run.
func newRunID() string {
	return fmt.Sprintf("%08x", rand.Uint32())
}

// newRunName is the name of the run of the random id id taken at now.
func newRunName(now time.Time, id string) string {
	return now.UTC().Format(runTimeFormat) + "." + id
}

// isRunName reports whether s is a name newRunName makes.
func isRunName(s string) bool {
	i := strings.LastIndexByte(s, '.')
	if i < 0 || !runIDRegexp.MatchString(s[i+1:]) {
		return false
	}
	_, err := time.Parse(runTimeFormat, s[:i])
	return err == nil
}

// runPrefix is what the name of the volumes the syncs of this resource make of
// the volume lv starts with. lvm refuses some characters of a rid in a name: its
// '#' is written '.', and the others '+' and their code, so two rids have two
// prefixes.
func (t *T) runPrefix(lv string) string {
	var b strings.Builder
	group, index, hasIndex := strings.Cut(t.RID(), "#")
	write := func(s string) {
		for _, c := range []byte(s) {
			switch {
			case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_':
				b.WriteByte(c)
			default:
				fmt.Fprintf(&b, "+%02x", c)
			}
		}
	}
	write(group)
	if hasIndex {
		b.WriteByte('.')
		write(index)
	}
	return lv + runInfix + b.String() + "_"
}

func findRun(l []run, name string) (run, bool) {
	for _, r := range l {
		if r.Name == name {
			return r, true
		}
	}
	return run{}, false
}

// newestCommon is the newest run of local the peer holds too.
func newestCommon(local, peer []run) (run, bool) {
	for i := len(local) - 1; i >= 0; i-- {
		if _, ok := findRun(peer, local[i].Name); ok {
			return local[i], true
		}
	}
	return run{}, false
}

func (t *T) peerStatesFile() string {
	return filepath.Join(t.VarDir(), "peers.json")
}

func (t *T) loadSyncState() (syncState, error) {
	var state syncState
	b, err := os.ReadFile(t.peerStatesFile())
	if errors.Is(err, os.ErrNotExist) {
		return syncState{Peers: make(peerStates)}, nil
	} else if err != nil {
		return state, err
	}
	if err := json.Unmarshal(b, &state); err != nil {
		return state, fmt.Errorf("%s: %w", t.peerStatesFile(), err)
	}
	if state.Peers == nil {
		state.Peers = make(peerStates)
	}
	return state, nil
}

// validPeers is the peers of state, or none when they are stale: newest is
// the name of the newest run this node holds before the run, "" when it holds
// none.
func (state syncState) validPeers(newest string) peerStates {
	if newest == "" || newest != state.LastRun {
		return make(peerStates)
	}
	return state.Peers
}

func (t *T) saveSyncState(state syncState) error {
	b, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	p := t.peerStatesFile()
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// received says the peer holds the run of the name, not installed yet: what the
// peer was lagging since stands. One stranded no longer is, as a full copy was
// asked for it: it is lagging from now on.
func (st *peerState) received(name string) {
	if !st.StrandedAt.IsZero() {
		*st = peerState{}
	}
	st.Base = name
	st.Candidates = nil
}

func (st *peerState) succeeded(name string) {
	*st = peerState{Base: name}
}

func (st *peerState) failed(now time.Time) {
	if st.FailedAt.IsZero() {
		st.FailedAt = now
	}
}

func (st *peerState) strand(now time.Time, reason string) {
	st.Base = ""
	st.Candidates = nil
	st.StrandedAt = now
	st.StrandedReason = reason
}

// fullCommand is the command an administrator runs to sync nodename again.
func (t *T) fullCommand(nodename string) string {
	return fmt.Sprintf("om %s instance full --rid %s --target %s", t.Path, t.RID(), nodename)
}

func (t *T) strandedError(nodename string, st peerState) error {
	return fmt.Errorf("%s: %w: %s: run '%s'", nodename, errStranded, st.StrandedReason, t.fullCommand(nodename))
}

func (t *T) maxLagAge() time.Duration {
	if t.MaxLagAge != nil {
		return *t.MaxLagAge
	}
	return defaultMaxLagAge
}

// lagExcess says why a lagging peer can not keep its base any longer, or ""
// when it can.
func (t *T) lagExcess(now time.Time, st peerState) string {
	if st.FailedAt.IsZero() || st.Base == "" {
		return ""
	}
	if lag := now.Sub(st.FailedAt); lag > t.maxLagAge() {
		return fmt.Sprintf("lagging for %s, more than max_lag_age %s", lag.Round(time.Second), t.maxLagAge())
	}
	return ""
}

// syncPeer sends r, the run this sync took, to nodename, and updates its
// state. local are the runs of this node, r included.
func (t *T) syncPeer(ctx context.Context, mode modeT, nodename string, local []run, r run, st *peerState, now time.Time) error {
	// Before its runs are read: the ones of a shared volume group are those
	// of the source, whose volume an install would replace, in use there.
	if err := t.ops.checkPeer(ctx, nodename, t.src, t.dst); err != nil {
		st.failed(now)
		return fmt.Errorf("%s: %w", nodename, err)
	}
	if mode == modeFull {
		return t.syncPeerFull(ctx, nodename, r, st, now)
	}
	if !st.StrandedAt.IsZero() {
		return t.strandedError(nodename, *st)
	}
	if reason := t.lagExcess(now, *st); reason != "" {
		st.strand(now, reason)
		return t.strandedError(nodename, *st)
	}
	peer, err := t.ops.listRuns(ctx, nodename, t.dst)
	if err != nil {
		st.failed(now)
		return fmt.Errorf("%s: list runs: %w", nodename, err)
	}
	if len(peer) == 0 {
		// Never synced: the initial copy is sent without asking.
		t.Log().Infof("%s holds no run of %s: send full", nodename, t.RID())
		return t.syncPeerFull(ctx, nodename, r, st, now)
	}
	if _, ok := findRun(peer, r.Name); ok {
		// Sent by a sync that stopped before it installed the copy or
		// saved the state.
		return t.installPeer(ctx, nodename, r, st, now)
	}
	base, ok := newestCommon(local[:len(local)-1], peer)
	if !ok {
		st.strand(now, "no run in common with the source")
		return t.strandedError(nodename, *st)
	}
	if err := t.ops.send(ctx, nodename, t.src, r, &base, t.dst); err != nil {
		st.failed(now)
		return fmt.Errorf("%s: send the run %s from %s: %w", nodename, r.Name, base.Name, err)
	}
	return t.installPeer(ctx, nodename, r, st, now)
}

// syncPeerFull sends r to nodename whole.
func (t *T) syncPeerFull(ctx context.Context, nodename string, r run, st *peerState, now time.Time) error {
	if err := t.ops.send(ctx, nodename, t.src, r, nil, t.dst); err != nil {
		st.failed(now)
		return fmt.Errorf("%s: send the run %s whole: %w", nodename, r.Name, err)
	}
	return t.installPeer(ctx, nodename, r, st, now)
}

// installPeer replaces the destination volume of nodename by the run it
// received. Its other runs are deleted by prunePeer, once every peer is
// synced.
//
// A failure to install leaves the peer with the run, which is its base from the
// receive on: the source keeps it, and the next sync sends the next run from it.
// The peer is lagging, as one the send failed to.
func (t *T) installPeer(ctx context.Context, nodename string, r run, st *peerState, now time.Time) error {
	st.received(r.Name)
	if err := t.ops.installHead(ctx, nodename, t.dst, r); err != nil {
		st.failed(now)
		return fmt.Errorf("%s: install %s: %w", nodename, t.dst, err)
	}
	st.succeeded(r.Name)
	return nil
}

// prunePeer deletes the runs of nodename but r, which the peer was just sent,
// and the runs of local that are the base, or a candidate base, of another
// peer, as the sync leaves them: the peer needs them the day a switch makes it
// the source, a peer having no run in common with it stranded. A peer synced
// keeps r alone once every peer is up to date, the bases of the others having
// moved to r too.
func (t *T) prunePeer(ctx context.Context, nodename string, local []run, r run, keep map[string]bool) error {
	names := []string{r.Name}
	for _, l := range local {
		if keep[l.Name] && !slices.Contains(names, l.Name) {
			names = append(names, l.Name)
		}
	}
	if err := t.ops.deleteRuns(ctx, nodename, t.dst, names); err != nil {
		return fmt.Errorf("%s: delete older runs: %w", nodename, err)
	}
	return nil
}

// otherBases returns the names of the runs that are the base, or a
// candidate base, of a peer other than nodename.
func otherBases(states peerStates, nodename string) map[string]bool {
	m := make(map[string]bool)
	for peer, st := range states {
		if peer == nodename {
			continue
		}
		if st.Base != "" {
			m[st.Base] = true
		}
		for _, name := range st.Candidates {
			m[name] = true
		}
	}
	return m
}

// seedReceivedBase gives the peers with no state yet the runs this node held
// before the run r took, received when another node was the source: that node,
// the former source, holds the newest of them, a switch having moved the
// object, and the other peers of the former source one of them, which it kept
// on this node as their base. All of them are kept as candidates, until a send
// to the peer succeeds: kept the newest only, a first send failing deleted the
// base of a third node, stranded. local is the runs of this node, r the newest.
func (t *T) seedReceivedBase(local []run, peers []string, states peerStates) {
	if len(local) < 2 {
		return
	}
	previous := local[:len(local)-1]
	candidates := make([]string, 0, len(previous))
	for _, l := range previous {
		candidates = append(candidates, l.Name)
	}
	for _, nodename := range peers {
		if _, ok := states[nodename]; !ok {
			states[nodename] = peerState{Base: previous[len(previous)-1].Name, Candidates: candidates}
		}
	}
}

// pruneLocal deletes the runs of the source no peer needs: the newest is
// kept, for the peers up to date, and the base of each peer.
func (t *T) pruneLocal(ctx context.Context, local []run, peers []string, states peerStates) error {
	if len(local) == 0 {
		return nil
	}
	keep := []string{local[len(local)-1].Name}
	for _, nodename := range peers {
		st := states[nodename]
		for _, name := range append([]string{st.Base}, st.Candidates...) {
			if _, ok := findRun(local, name); ok && !slices.Contains(keep, name) {
				keep = append(keep, name)
			}
		}
	}
	return t.ops.deleteRuns(ctx, "", t.src, keep)
}
