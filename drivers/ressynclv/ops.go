//go:build linux

package ressynclv

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/opensvc/fcntllock"
	"github.com/opensvc/flock"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/drivers/ressync"
	"github.com/opensvc/om3/v3/util/blkdiscard"
	"github.com/opensvc/om3/v3/util/hostname"
	ulock "github.com/opensvc/om3/v3/util/lock"
	"github.com/opensvc/om3/v3/util/lvm2"
)

type (
	// execOps runs the lvm commands of a sync, on the local node or over
	// ssh.
	execOps struct {
		t *T

		// mu serializes what the peers synced at once share on this node:
		// the activation of the runs, and the metadata of the thin pool.
		mu sync.Mutex

		// active are the runs activated, to read them, until the release.
		active []location

		// changes are the extents read of the thin pool, by run and base.
		changes map[string][]lvm2.ThinExtent
	}

	// volume is what lvm reports of a volume of a volume group.
	volume struct {
		name     string
		vgUUID   string
		attr     string
		segType  string
		pool     string
		size     int64
		extent   int64
		thinID   int64
		tags     []string
		hasThin  bool
		chunk    int64
		discards string
		isZeroed bool
	}

	volumes map[string]volume

	// blockWriter is the device of the peer the run is received in.
	blockWriter interface {
		io.WriterAt
		io.Closer
	}
)

const (
	// The names, after the prefix of the runs, of the volumes a sync makes
	// that are no run yet, or no more: a sync cut may leave them, which the
	// next one deletes.
	stagedRunName  = "new"
	stagedHeadName = "head"
	oldHeadName    = "old"

	// transferSize is the size of the reads of the source.
	transferSize = 4 * 1024 * 1024

	// thinMetadataTimeout is how long a sync waits for the other syncs of the
	// node to read the metadata of the same thin pool.
	thinMetadataTimeout = 5 * time.Minute
)

// isLocal reports whether nodename names the local node, "" included.
func (t *T) isLocal(nodename string) bool {
	return nodename == "" || nodename == hostname.Hostname()
}

// where names nodename in the logs and the errors.
func (t *T) where(nodename string) string {
	if t.isLocal(nodename) {
		return "localhost"
	}
	return nodename
}

// shQuote quotes s for a posix shell.
func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func shJoin(args ...string) string {
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = shQuote(arg)
	}
	return strings.Join(quoted, " ")
}

// run runs the shell script on nodename, over the connection of the sync to it,
// and returns its stdout.
func (t *T) run(ctx context.Context, nodename, script string) ([]byte, error) {
	return t.runInput(ctx, nodename, script, nil)
}

// runInput runs the script as run does, stdin on its stdin.
func (t *T) runInput(ctx context.Context, nodename, script string, stdin io.Reader) ([]byte, error) {
	var stdout, stderr bytes.Buffer
	var err error
	if t.isLocal(nodename) {
		cmd := exec.CommandContext(ctx, "/bin/sh", "-c", script)
		cmd.Stdin = stdin
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err = cmd.Run()
	} else {
		var session *ssh.Session
		if session, err = t.newSession(nodename); err != nil {
			return nil, err
		}
		defer session.Close()
		stop := context.AfterFunc(ctx, func() { _ = session.Close() })
		defer stop()
		session.Stdin = stdin
		session.Stdout = &stdout
		session.Stderr = &stderr
		err = session.Run("/bin/sh -c " + shQuote(script))
	}
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return nil, fmt.Errorf("%s: %w: %s", t.where(nodename), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

// anyActivation is the lvm configuration activating the volumes of vg whatever
// the volume_list of the node, which may accept the volume groups tagged with
// the node only: the one of a passive node is not.
func anyActivation(vg string) string {
	return fmt.Sprintf(`activation { volume_list=["%s"] }`, vg)
}

func (l location) sibling(lv string) location {
	return location{vg: l.vg, lv: lv}
}

func (l location) devPath() string {
	return lvm2.DMDevPath(l.vg, l.lv)
}

// list lists the volumes of vg on nodename.
func (o *execOps) list(ctx context.Context, nodename, vg string) (volumes, error) {
	args := lvm2.TextReportArgs("--units", "b", "--nosuffix", "-o", "vg_uuid,vg_extent_size,lv_name,lv_attr,lv_size,lv_tags,segtype,pool_lv,thin_id,chunk_size,discards,zero", vg)
	b, err := o.t.run(ctx, nodename, "LC_ALL=C lvs "+shJoin(args...))
	if err != nil {
		return nil, err
	}
	return parseVolumes(b)
}

func parseVolumes(b []byte) (volumes, error) {
	rows, err := lvm2.ParseTextReport(b)
	if err != nil {
		return nil, err
	}
	m := make(volumes)
	for _, row := range rows {
		v := volume{
			name:     row["lv_name"],
			vgUUID:   row["vg_uuid"],
			attr:     row["lv_attr"],
			segType:  row["segtype"],
			pool:     row["pool_lv"],
			discards: row["discards"],
			// As words, or as numbers where lvm.conf asks them.
			isZeroed: row["zero"] == "zero" || row["zero"] == "1",
		}
		if s := row["lv_tags"]; s != "" {
			v.tags = strings.Split(s, ",")
		}
		if v.size, err = strconv.ParseInt(row["lv_size"], 10, 64); err != nil {
			return nil, fmt.Errorf("size of the volume %s: %w", v.name, err)
		}
		if v.extent, err = strconv.ParseInt(row["vg_extent_size"], 10, 64); err != nil || v.extent <= 0 {
			return nil, fmt.Errorf("size of the extents of the volume group of %s: %q", v.name, row["vg_extent_size"])
		}
		if s := row["thin_id"]; s != "" {
			if v.thinID, err = strconv.ParseInt(s, 10, 64); err != nil {
				return nil, fmt.Errorf("thin id of the volume %s: %w", v.name, err)
			}
			v.hasThin = true
		}
		if s := row["chunk_size"]; s != "" {
			if v.chunk, err = strconv.ParseInt(s, 10, 64); err != nil {
				return nil, fmt.Errorf("chunk size of the volume %s: %w", v.name, err)
			}
		}
		m[v.name] = v
	}
	return m, nil
}

func (v volume) attrAt(i int) byte {
	if i < len(v.attr) {
		return v.attr[i]
	}
	return '-'
}

func (v volume) isThin() bool {
	return v.segType == "thin" && v.hasThin && v.pool != ""
}

// roundUp returns the size in the extents of the volume group, the smallest size
// of a volume holding size.
func (v volume) roundUp(size int64) int64 {
	return (size + v.extent - 1) / v.extent * v.extent
}

func (v volume) isReadOnly() bool {
	return v.attrAt(int(lvm2.LVAttrIndexPermissions)) == 'r'
}

func (v volume) isActive() bool {
	return v.attrAt(int(lvm2.LVAttrIndexState)) == 'a'
}

func (v volume) isOpen() bool {
	return v.attrAt(int(lvm2.LVAttrIndexDeviceOpen)) == 'o'
}

// vgUUID is the uuid of the volume group of the volumes, "" when it has none.
func (m volumes) vgUUID() string {
	for _, v := range m {
		return v.vgUUID
	}
	return ""
}

// thin returns the volume of the name, which has to be a thin one.
func (m volumes) thin(l location) (volume, error) {
	v, ok := m[l.lv]
	if !ok {
		return v, fmt.Errorf("no volume %s", l)
	}
	return v, v.checkThin(l)
}

// checkThin returns an error when the volume, the one of l, is not a thin one.
func (v volume) checkThin(l location) error {
	if v.isThin() {
		return nil
	}
	return fmt.Errorf("%s is a %s volume, not a thin one, the only ones whose changes lvm tells", l, v.segType)
}

// runsOf returns the runs, oldest first, among the volumes named with prefix. A
// volume being received, or named otherwise, is none.
func runsOf(m volumes, prefix string) []run {
	l := make([]run, 0)
	for _, v := range m {
		name, ok := strings.CutPrefix(v.name, prefix)
		if !ok || !v.isThin() || !v.isReadOnly() {
			continue
		}
		if !isRunName(name) {
			continue
		}
		l = append(l, run{Name: name, ThinID: v.thinID})
	}
	slices.SortFunc(l, func(a, b run) int {
		switch {
		case a.ThinID < b.ThinID:
			return -1
		case a.ThinID > b.ThinID:
			return 1
		}
		return 0
	})
	return l
}

func (o *execOps) listRuns(ctx context.Context, nodename string, l location) ([]run, error) {
	m, err := o.list(ctx, nodename, l.vg)
	if err != nil {
		return nil, err
	}
	return runsOf(m, o.t.runPrefix(l.lv)), nil
}

func (o *execOps) checkPeer(ctx context.Context, nodename string, src, dst location) error {
	if o.t.isLocal(nodename) {
		return nil
	}
	srcVolumes, err := o.list(ctx, "", src.vg)
	if err != nil {
		return err
	}
	dstVolumes, err := o.list(ctx, nodename, dst.vg)
	if err != nil {
		return err
	}
	return sharedGroupError(srcVolumes, dstVolumes, dst)
}

// sharedGroupError returns an error when the volume group of dst, on a peer, is
// the one of the source. Whatever the volume, the peer can not tell the ones in
// use on another node, and would replace them.
func sharedGroupError(srcVolumes, dstVolumes volumes, dst location) error {
	uuid := srcVolumes.vgUUID()
	if uuid == "" || uuid != dstVolumes.vgUUID() {
		return nil
	}
	return fmt.Errorf("the volume group %s is the one of the source, shared with this node, which needs no copy: a clone of its disks takes another uuid with vgchange -u", dst.vg)
}

// takeRun snapshots the volume. The activation of a snapshot is skipped, but
// where a sync asks it: a boot leaves the runs alone.
//
// lvm suspends the volume, which freezes the filesystem on it first, so the
// snapshot holds a clean one.
func (o *execOps) takeRun(ctx context.Context, l location, name string) (run, error) {
	m, err := o.list(ctx, "", l.vg)
	if err != nil {
		return run{}, err
	}
	head, err := m.thin(l)
	if err != nil {
		return run{}, err
	}
	if head.isActive() {
		if err := o.refuseExternalOrigin(ctx, l); err != nil {
			return run{}, err
		}
	}
	lv := o.t.runPrefix(l.lv) + name
	o.t.Log().Infof("snapshot %s in %s", l, lv)
	if _, err := o.t.run(ctx, "", shJoin("lvcreate", "--yes", "-s", "-ky", "-pr", "-n", lv, l.String())); err != nil {
		return run{Name: name}, err
	}
	if !head.isActive() {
		// The volume of a stopped source has no device to tell its origin,
		// its snapshot has one once activated.
		if err := o.refuseExternalOriginOfRun(ctx, l, l.sibling(lv)); err != nil {
			return run{Name: name}, err
		}
	}
	runs, err := o.listRuns(ctx, "", l)
	if err != nil {
		return run{Name: name}, err
	}
	if r, ok := findRun(runs, name); ok {
		return r, nil
	}
	return run{Name: name}, fmt.Errorf("the snapshot %s taken is not listed", lv)
}

// refuseExternalOrigin returns an error when the active volume l has an external
// origin, a volume out of the thin pool its blocks not written are read from: the
// thin pool tells them as holes, which they are not. The report of lvm does not
// say it of a snapshot of such a volume, which its device does.
func (o *execOps) refuseExternalOrigin(ctx context.Context, l location) error {
	b, err := o.t.run(ctx, "", shJoin("dmsetup", "table", lvm2.DMName(l.vg, l.lv)))
	if err != nil {
		return err
	}
	if hasExternalOrigin(string(b)) {
		return fmt.Errorf("%s has an external origin: its thin pool does not hold all its data", l)
	}
	return nil
}

// refuseExternalOriginOfRun is refuseExternalOrigin on the snapshot lv of l, not
// active yet, naming l in its error.
func (o *execOps) refuseExternalOriginOfRun(ctx context.Context, l, lv location) error {
	if err := o.activate(ctx, lv); err != nil {
		return err
	}
	if err := o.refuseExternalOrigin(ctx, lv); err != nil {
		return fmt.Errorf("snapshot of %s: %w", l, err)
	}
	return nil
}

// hasExternalOrigin reads the device table of a thin volume, of a line per
// segment:
//
//	<start> <length> thin <pool device> <device id> [<external origin device>]
func hasExternalOrigin(table string) bool {
	for line := range strings.Lines(table) {
		if fields := strings.Fields(line); len(fields) > 5 && fields[2] == "thin" {
			return true
		}
	}
	return false
}

// runExtents returns what a peer has to be sent of the run r, holding its base,
// or none when it is nil. from is the run, baseSize the size of the volume of the
// base, the smallest of the one of the source and of the peer.
//
// A volume reduced keeps its blocks past its end in its thin pool, which are back
// when it is extended: past the end of the base, the difference with it says
// nothing of what the peer has there, so all the run has there is sent.
func (o *execOps) runExtents(ctx context.Context, l location, from, pool volume, r run, base *run, baseSize int64) ([]lvm2.ThinExtent, error) {
	extents, err := o.extents(ctx, l, from.pool, r, base)
	if err != nil || base == nil || baseSize >= from.size {
		return extents, err
	}
	mapped, err := o.extents(ctx, l, from.pool, r, nil)
	if err != nil {
		return nil, err
	}
	if pool.chunk <= 0 {
		return nil, fmt.Errorf("no size of the blocks of the thin pool %s/%s", l.vg, from.pool)
	}
	return replaceTail(extents, mapped, baseSize-baseSize%pool.chunk, from.size), nil
}

// replaceTail returns the extents of changes before the offset limit, and past it
// the ones of mapped, sorted, up to size, with the holes between them.
func replaceTail(changes, mapped []lvm2.ThinExtent, limit, size int64) []lvm2.ThinExtent {
	l := make([]lvm2.ThinExtent, 0, len(changes))
	for _, x := range changes {
		if x.Offset < limit {
			x.Length = min(x.Length, limit-x.Offset)
			l = append(l, x)
		}
	}
	next := limit
	for _, x := range mapped {
		end := min(x.Offset+x.Length, size)
		begin := max(x.Offset, limit)
		if begin >= end {
			continue
		}
		if begin > next {
			l = append(l, lvm2.ThinExtent{Offset: next, Length: begin - next, IsHole: true})
		}
		l = append(l, lvm2.ThinExtent{Offset: begin, Length: end - begin})
		next = end
	}
	if next < size {
		l = append(l, lvm2.ThinExtent{Offset: next, Length: size - next, IsHole: true})
	}
	return l
}

// extents returns what the run r of l has that base has not, or its data when
// base is nil.
func (o *execOps) extents(ctx context.Context, l location, pool string, r run, base *run) ([]lvm2.ThinExtent, error) {
	key := r.Name
	if base != nil {
		key += " " + base.Name
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if extents, ok := o.changes[key]; ok {
		return extents, nil
	}
	var extents []lvm2.ThinExtent
	err := o.withThinMetadata(ctx, lvm2.NewThinPool(l.vg, pool, lvm2.WithLogger(o.t.Log())), func(p *lvm2.ThinPool) (err error) {
		if base == nil {
			extents, err = p.Mapped(ctx, r.ThinID)
		} else {
			extents, err = p.Changes(ctx, base.ThinID, r.ThinID)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if o.changes == nil {
		o.changes = make(map[string][]lvm2.ThinExtent)
	}
	o.changes[key] = extents
	return extents, nil
}

// withThinMetadata runs fn with the metadata of the pool reserved.
//
// A pool has one such reservation: the syncs of the node take it in turn. The
// mark kept while it is held tells the one a sync killed left, which is
// released, from the one of another program, which is not.
func (o *execOps) withThinMetadata(ctx context.Context, p *lvm2.ThinPool, fn func(*lvm2.ThinPool) error) (err error) {
	name := filepath.Join(rawconfig.Paths.Lock, "lvm2.thin."+lvm2.DMName(p.VGName, p.LVName))
	lock := flock.New(name, "", fcntllock.New)
	if err := lock.Lock(thinMetadataTimeout, "read the metadata of a thin pool"); err != nil {
		return ulock.Explain(lock, thinMetadataTimeout, err)
	}
	defer func() { _ = lock.UnLock() }()

	mark := name + ".reserved"
	isReserved, err := p.IsMetadataReserved(ctx)
	if err != nil {
		return err
	}
	if isReserved {
		if _, err := os.Stat(mark); err != nil {
			return fmt.Errorf("the metadata of the thin pool %s/%s is reserved by another program", p.VGName, p.LVName)
		}
		o.t.Log().Infof("release the metadata of the thin pool %s/%s a former sync left reserved", p.VGName, p.LVName)
		if err := p.ReleaseMetadata(ctx); err != nil {
			return err
		}
	}
	if err := os.WriteFile(mark, nil, 0600); err != nil {
		return err
	}
	if err := p.ReserveMetadata(ctx); err != nil {
		return errors.Join(err, os.Remove(mark))
	}
	defer func() {
		if e := p.ReleaseMetadata(context.WithoutCancel(ctx)); e != nil {
			err = errors.Join(err, e)
			return
		}
		err = errors.Join(err, os.Remove(mark))
	}()
	return fn(p)
}

// activate activates the run of this node at l until the release, for the sends
// to the peers to read it.
func (o *execOps) activate(ctx context.Context, l location) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if slices.Contains(o.active, l) {
		return nil
	}
	if _, err := o.t.run(ctx, "", activateLine(l)); err != nil {
		return err
	}
	o.active = append(o.active, l)
	return nil
}

func activateLine(l location) string {
	return shJoin("lvchange", "-ay", "-K", "--config", anyActivation(l.vg), l.String())
}

func (o *execOps) release() {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, l := range o.active {
		if _, err := o.t.run(context.Background(), "", shJoin("lvchange", "-an", l.String())); err != nil {
			o.t.Log().Warnf("deactivate the run %s: %s", l, err)
		}
	}
	o.active = nil
	o.changes = nil
}

func (o *execOps) send(ctx context.Context, nodename string, src location, r run, base *run, dst location) error {
	srcVolumes, err := o.list(ctx, "", src.vg)
	if err != nil {
		return err
	}
	srcRun := src.sibling(o.t.runPrefix(src.lv) + r.Name)
	from, err := srcVolumes.thin(srcRun)
	if err != nil {
		return err
	}
	dstVolumes, err := o.list(ctx, nodename, dst.vg)
	if err != nil {
		return err
	}
	prefix := o.t.runPrefix(dst.lv)
	pool, err := receivingPool(srcVolumes, dstVolumes, dst, prefix, from)
	if err != nil {
		return err
	}
	if err := o.activate(ctx, srcRun); err != nil {
		return err
	}
	var srcBaseSize, dstBaseSize int64
	if base != nil {
		srcBaseSize = srcVolumes[o.t.runPrefix(src.lv)+base.Name].size
		dstBaseSize = dstVolumes[prefix+base.Name].size
	}
	extents, err := o.runExtents(ctx, src, from, srcVolumes[from.pool], r, base, min(srcBaseSize, dstBaseSize))
	if err != nil {
		return err
	}
	plan := planTransfer(extents, from.size, pool)
	if size := pool.roundUp(from.size); base != nil && (srcBaseSize != from.size || dstBaseSize != size) {
		// Larger extents on the peer make its copy larger: a base of
		// another size may have data there, the source has none.
		plan.add(planTransfer([]lvm2.ThinExtent{{Offset: from.size, Length: size - from.size, IsHole: true}}, size, pool))
	}

	staged := dst.sibling(prefix + stagedRunName)
	received := dst.sibling(prefix + r.Name)
	if _, err := o.t.run(ctx, nodename, stageScript(dstVolumes, dst, prefix, pool, base, from.size)); err != nil {
		return err
	}
	if err := o.discard(ctx, nodename, staged, plan.discards); err != nil {
		return err
	}
	if err := o.write(ctx, nodename, srcRun, staged, plan); err != nil {
		return err
	}
	// The run has its name once its data is on the disks of the peer.
	script := strings.Join([]string{
		"set -e",
		shJoin("dd", "if=/dev/null", "of="+staged.devPath(), "conv=notrunc,fsync", "status=none"),
		shJoin("lvchange", "-an", staged.String()),
		shJoin("lvchange", "-pr", staged.String()),
		shJoin("lvrename", dst.vg, staged.lv, received.lv),
	}, "\n")
	_, err = o.t.run(ctx, nodename, script)
	return err
}

// receivingPool returns the thin pool of dst, once checked that a copy of the
// volume from can be received there.
func receivingPool(srcVolumes, dstVolumes volumes, dst location, prefix string, from volume) (volume, error) {
	head, err := dstVolumes.thin(dst)
	if err != nil {
		// A sync cut as it replaced the volume left none, but its runs.
		_, exists := dstVolumes[dst.lv]
		runs := runsOf(dstVolumes, prefix)
		if exists || len(runs) == 0 {
			return volume{}, fmt.Errorf("%w: provision the thin volume of the copy first", err)
		}
		head = dstVolumes[prefix+runs[len(runs)-1].Name]
	} else if head.isOpen() {
		// Refused before the transfer: each one would leave a run there.
		return volume{}, inUseError(dst)
	}
	pool, ok := dstVolumes[head.pool]
	if !ok || pool.chunk <= 0 {
		return volume{}, fmt.Errorf("no thin pool %s/%s", dst.vg, head.pool)
	}
	srcPool := srcVolumes[from.pool]
	if !pool.isZeroed && (srcPool.chunk <= 0 || srcPool.chunk%pool.chunk != 0) {
		// The rest of a chunk the run writes a part of would read as what
		// the pool had there.
		return volume{}, fmt.Errorf("the thin pool %s/%s does not zero its new blocks, and they are larger than the ones sent: set its zero mode with lvchange -Zy", dst.vg, head.pool)
	}
	return pool, nil
}

// stageScript makes the volume a run is received in: a writable snapshot of the
// base the peer holds, or a new thin volume without one. It has the size of the
// run, in the extents of the volume group of the peer.
func stageScript(m volumes, dst location, prefix string, pool volume, base *run, size int64) string {
	size = pool.roundUp(size)
	staged := dst.sibling(prefix + stagedRunName)
	lines := []string{"set -e"}
	if _, ok := m[staged.lv]; ok {
		lines = append(lines, shJoin("lvremove", "-f", staged.String()))
	}
	if base != nil {
		lines = append(lines, shJoin("lvcreate", "--yes", "-s", "-ky", "-prw", "-n", staged.lv, dst.sibling(prefix+base.Name).String()))
		switch baseSize := m[prefix+base.Name].size; {
		case baseSize < size:
			lines = append(lines, shJoin("lvextend", "-L", fmt.Sprintf("%db", size), staged.String()))
		case baseSize > size:
			// The filesystem the base holds may be the one from before the
			// reduction, which lvm refuses to cut since 2.03.17, but told to
			// ignore it with an option it did not know before, exiting with
			// 3 then.
			lines = append(lines, shJoin("lvreduce", "-f", "--fs", "ignore", "-L", fmt.Sprintf("%db", size), staged.String())+
				" || { rc=$?; [ $rc -eq 3 ] || exit $rc; "+shJoin("lvreduce", "-f", "-L", fmt.Sprintf("%db", size), staged.String())+"; }")
		}
	} else {
		lines = append(lines, shJoin("lvcreate", "--yes", "-ky", "-Wn", "-V", fmt.Sprintf("%db", size), "-n", staged.lv, "-T", dst.sibling(pool.name).String()))
	}
	return strings.Join(append(lines, activateLine(staged)), "\n")
}

// transfer is how the extents of a run are made on a peer.
type transfer struct {
	// discards are the extents with no data any more the pool of the peer
	// unmaps, which then read as zeroes.
	discards []lvm2.ThinExtent

	// writes are the extents to write, the holes among them with zeroes.
	writes []lvm2.ThinExtent
}

func (p *transfer) add(other transfer) {
	p.discards = append(p.discards, other.discards...)
	p.writes = append(p.writes, other.writes...)
}

// dataSize is the size of the data the source sends.
func (p transfer) dataSize() int64 {
	var n int64
	for _, x := range p.writes {
		if !x.IsHole {
			n += x.Length
		}
	}
	return n
}

// planTransfer cuts the extents at the size of the volume, whose last block may
// go past it, and parts the holes the pool of the peer discards, its own blocks
// whole, from the ones it would keep the data of.
func planTransfer(extents []lvm2.ThinExtent, size int64, pool volume) transfer {
	var p transfer
	for _, x := range extents {
		if x.Offset >= size {
			continue
		}
		x.Length = min(x.Length, size-x.Offset)
		isDiscarded := x.IsHole && pool.discards != "ignore" && x.Offset%pool.chunk == 0 && x.Length%pool.chunk == 0
		if isDiscarded {
			p.discards = append(p.discards, x)
		} else {
			p.writes = append(p.writes, x)
		}
	}
	return p
}

// discard unmaps the extents of the staged volume of nodename.
func (o *execOps) discard(ctx context.Context, nodename string, staged location, l []lvm2.ThinExtent) error {
	if len(l) == 0 {
		return nil
	}
	extents := make([]blkdiscard.Extent, len(l))
	for i, x := range l {
		extents[i] = blkdiscard.Extent{Offset: x.Offset, Length: x.Length}
	}
	if o.t.isLocal(nodename) {
		return blkdiscard.Discard(ctx, staged.devPath(), extents)
	}
	var stdin bytes.Buffer
	if err := blkdiscard.Write(&stdin, extents); err != nil {
		return err
	}
	_, err := o.t.runInput(ctx, nodename, shJoin("om", "node", "discard", staged.devPath()), &stdin)
	return err
}

// openWriter opens the device of the staged volume of nodename, over sftp on a
// peer, whose server writes at any offset.
func (o *execOps) openWriter(nodename string, staged location) (blockWriter, func(), error) {
	if o.t.isLocal(nodename) {
		f, err := os.OpenFile(staged.devPath(), os.O_WRONLY, 0)
		if err != nil {
			return nil, nil, err
		}
		return f, func() {}, nil
	}
	conn, err := o.t.sshClient(nodename)
	if err != nil {
		return nil, nil, err
	}
	client, err := sftp.NewClient(conn, sftp.UseConcurrentWrites(true))
	if err != nil {
		return nil, nil, fmt.Errorf("%s: sftp: %w", nodename, err)
	}
	f, err := client.OpenFile(staged.devPath(), os.O_WRONLY)
	if err != nil {
		_ = client.Close()
		return nil, nil, fmt.Errorf("%s: sftp: open %s: %w", nodename, staged.devPath(), err)
	}
	return f, func() { _ = client.Close() }, nil
}

func (o *execOps) write(ctx context.Context, nodename string, srcRun, staged location, plan transfer) (err error) {
	src, err := os.Open(srcRun.devPath())
	if err != nil {
		return err
	}
	defer src.Close()
	dst, closeClient, err := o.openWriter(nodename, staged)
	if err != nil {
		return err
	}
	defer closeClient()
	// A peer that answers no more holds a write until its connection closes.
	stop := context.AfterFunc(ctx, closeClient)
	defer stop()

	o.t.Log().Infof("%s: send %d bytes in %d extents of %s, discard %d extents", o.t.where(nodename), plan.dataSize(), len(plan.writes), srcRun, len(plan.discards))
	stats := ressync.NewStats(o.t.where(nodename))
	n, err := copyExtents(ctx, dst, src, plan.writes)
	stats.SentBytes = uint64(n)
	stats.Close()
	o.t.Log().
		Attr("speed_bps", stats.SpeedBPS()).
		Attr("duration", stats.Duration()).
		Attr("sent_b", stats.SentBytes).
		Attr("received_b", stats.ReceivedBytes).
		Infof("sync stat: %s: copied %dB in %s (%.2fB/s)", stats.Endpoint, stats.SentBytes, stats.Duration(), stats.SpeedBPS())
	if e := dst.Close(); err == nil && e != nil {
		err = e
	}
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// copyExtents writes the extents of src to dst, and zeroes for the holes. It
// returns the size of the data written.
func copyExtents(ctx context.Context, dst io.WriterAt, src io.ReaderAt, extents []lvm2.ThinExtent) (int64, error) {
	var n int64
	buf := make([]byte, transferSize)
	zeroes := make([]byte, 0)
	for _, x := range extents {
		for done := int64(0); done < x.Length; {
			if err := ctx.Err(); err != nil {
				return n, err
			}
			size := min(int64(transferSize), x.Length-done)
			b := buf[:size]
			if x.IsHole {
				if len(zeroes) == 0 {
					zeroes = make([]byte, transferSize)
				}
				b = zeroes[:size]
			} else if m, err := src.ReadAt(b, x.Offset+done); int64(m) != size {
				// A read reaching the end of the device may say so.
				return n, fmt.Errorf("read %d bytes at %d: %w", size, x.Offset+done, errors.Join(io.ErrUnexpectedEOF, err))
			}
			if _, err := dst.WriteAt(b, x.Offset+done); err != nil {
				return n, fmt.Errorf("write %d bytes at %d: %w", size, x.Offset+done, err)
			}
			done += size
			if !x.IsHole {
				n += size
			}
		}
	}
	return n, nil
}

func (o *execOps) installHead(ctx context.Context, nodename string, l location, r run) error {
	m, err := o.list(ctx, nodename, l.vg)
	if err != nil {
		return err
	}
	script, err := installScript(m, l, o.t.runPrefix(l.lv), r)
	if err != nil {
		return err
	}
	o.t.Log().Infof("%s: replace %s by the run %s", o.t.where(nodename), l, r.Name)
	_, err = o.t.run(ctx, nodename, script)
	return err
}

func inUseError(l location) error {
	return fmt.Errorf("volume %s is in use: the service runs there, and its data is not replaced", l)
}

// installScript replaces the volume l by a writable snapshot of the run r, with
// its tags. The volume is renamed, and removed last, so the time it does not
// exist is the one between two renames.
//
// lvm refuses to deactivate a volume in use, so one opened since it was listed
// is not replaced either.
//
// An install cut between its two renames left the volume under its old name: it
// is given back its name first, to be replaced as any other, its tags read and
// nothing removed before the copy is made.
func installScript(m volumes, l location, prefix string, r run) (string, error) {
	staged := l.sibling(prefix + stagedHeadName)
	old := l.sibling(prefix + oldHeadName)
	lines := []string{"set -e"}
	head, exists := m[l.lv]
	_, isOldLeft := m[old.lv]
	if !exists && isOldLeft {
		lines = append(lines, shJoin("lvrename", l.vg, old.lv, l.lv))
		head, exists, isOldLeft = m[old.lv], true, false
	}
	if exists {
		if err := head.checkThin(l); err != nil {
			return "", err
		}
		if head.isOpen() {
			return "", inUseError(l)
		}
	}
	for _, left := range []location{staged, old} {
		if _, ok := m[left.lv]; ok && (left != old || isOldLeft) {
			lines = append(lines, shJoin("lvremove", "-f", left.String()))
		}
	}
	create := []string{"lvcreate", "--yes", "-s", "-kn", "-an", "-prw", "-n", staged.lv}
	for _, tag := range head.tags {
		create = append(create, "--addtag", tag)
	}
	lines = append(lines,
		shJoin(append(create, l.sibling(prefix+r.Name).String())...),
		// The activation of the copy is left to om, by the lvm knowing how.
		shJoin("lvchange", "--setautoactivation", "n", staged.String())+" 2>/dev/null || true",
	)
	if !exists {
		return strings.Join(append(lines, shJoin("lvrename", l.vg, staged.lv, l.lv)), "\n"), nil
	}
	lines = append(lines,
		shJoin("lvchange", "-an", l.String()),
		shJoin("lvrename", l.vg, l.lv, old.lv),
		"if ! "+shJoin("lvrename", l.vg, staged.lv, l.lv)+"; then "+shJoin("lvrename", l.vg, old.lv, l.lv)+"; exit 1; fi",
	)
	if head.isActive() {
		lines = append(lines, shJoin("lvchange", "-ay", l.String()))
	}
	return strings.Join(append(lines, shJoin("lvremove", "-f", old.String())), "\n"), nil
}

func (o *execOps) deleteRuns(ctx context.Context, nodename string, l location, keep []string) error {
	if o.t.isLocal(nodename) {
		// An unprovision may find no volume group, never made on this node or
		// already removed: it has no run either.
		vg := lvm2.NewVG(l.vg, lvm2.WithLogger(o.t.Log()))
		if exists, err := vg.Exists(ctx); err != nil {
			return err
		} else if !exists {
			o.t.Log().Infof("volume group %s does not exist: no run to delete", l.vg)
			return nil
		}
	}
	m, err := o.list(ctx, nodename, l.vg)
	if err != nil {
		return err
	}
	names := deletedVolumes(m, o.t.runPrefix(l.lv), keep)
	if len(names) == 0 {
		return nil
	}
	o.t.Log().Infof("%s: delete %s", o.t.where(nodename), strings.Join(names, " "))
	args := []string{"lvremove", "-f"}
	for _, name := range names {
		args = append(args, l.sibling(name).String())
	}
	if _, err := o.t.run(ctx, nodename, shJoin(args...)); err != nil {
		return err
	}
	if o.t.isLocal(nodename) {
		o.mu.Lock()
		defer o.mu.Unlock()
		o.active = slices.DeleteFunc(o.active, func(other location) bool {
			return other.vg == l.vg && slices.Contains(names, other.lv)
		})
	}
	return nil
}

// deletedVolumes returns the names of the volumes the syncs made, but the runs
// to keep: the runs, and what a sync cut left. A volume of another name is not
// theirs.
func deletedVolumes(m volumes, prefix string, keep []string) []string {
	l := make([]string, 0)
	for name := range m {
		s, ok := strings.CutPrefix(name, prefix)
		if !ok || slices.Contains(keep, s) {
			continue
		}
		if !isRunName(s) && s != stagedRunName && s != stagedHeadName && s != oldHeadName {
			continue
		}
		l = append(l, name)
	}
	slices.Sort(l)
	return l
}
