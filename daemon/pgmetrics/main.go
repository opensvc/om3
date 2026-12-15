// Package pgmetrics provides Prometheus metrics for cgroup resource usage
// under the opensvc.slice hierarchy.
//
// It exposes cgroup metrics (CPU, memory, etc.) for the cgroups of the
// process groups: the opensvc slice itself, the slice of each namespace, and
// the slice of each object, told apart by the scope label.
package pgmetrics

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/util/metricsreg"
	"github.com/opensvc/om3/v3/util/pg"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/systemd"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"golang.org/x/sys/unix"
)

var (
	// CgroupRoot is the root path for opensvc cgroups. A var rather than
	// a const so the tests can point collect() at a tree they built.
	CgroupRoot = "/sys/fs/cgroup/opensvc.slice"

	// BlockRoot holds a directory per block device, named by its
	// major:minor, as io.stat names them. A var for the tests.
	BlockRoot = "/sys/dev/block"

	// HostCgroupRoot is the root of the cgroup hierarchy, which holds the
	// opensvc slice and the other top level slices. ProcRoot and
	// CPUOnlineFile are where the host totals are read. Vars for the
	// tests.
	HostCgroupRoot = "/sys/fs/cgroup"
	ProcRoot       = "/proc"
	CPUOnlineFile  = "/sys/devices/system/cpu/online"

	// isUnified says the node holds the unified cgroup hierarchy and
	// nothing else, the only one these metrics are read in.
	//
	// A node of the v1 hierarchy, or a hybrid one, keeps the groups om caps
	// in a directory per controller, /sys/fs/cgroup/memory/opensvc.slice
	// and its like, which nothing here reads: such a node is not
	// supported, and reports no pg series at all, where it said its
	// groups did not exist, opensvc_pg_cgroup_exists 0, and counted none,
	// while they existed and were capped. A var for the tests.
	isUnified = pg.IsUnified
)

// The scope label values: the cgroup a series is of.
const (
	// scopeOpensvc is the opensvc slice, which holds every group of the
	// node and the daemon: its namespace and path labels are empty.
	scopeOpensvc = "opensvc"

	// scopeNamespace is the slice of a namespace, which holds the groups
	// of its objects: its path label is empty. The objects of the root
	// namespace have no namespace slice, they are in the opensvc slice.
	scopeNamespace = "namespace"

	// scopeObject is the slice of an object.
	scopeObject = "object"

	// scopeHost is the whole node, which the opensvc slice is a share
	// of: its namespace and path labels are empty.
	scopeHost = "host"

	// scopeSlice is a top level slice other than the opensvc one, as
	// system.slice, user.slice, machine.slice or init.scope: its path label
	// is its name, its namespace label empty.
	scopeSlice = "slice"

	// scopeSubset is the slice of a subset of an object, named by the
	// subset label, and scopeResource the one of a resource, named by the
	// rid label, its subset label naming the subset it is in, if any.
	// They are reported for the objects a scrape asks for only.
	scopeSubset   = "subset"
	scopeResource = "resource"
)

// hasCgroup says the objects of kind k have a process group: the kinds with
// resources. The objects of the other kinds, the namespace configurations
// among them, whose group is the namespace slice, have none to report.
func hasCgroup(k naming.Kind) bool {
	return k == naming.KindSvc || k == naming.KindVol
}

// forgeNamespaceCgroupPath returns the cgroup path of the slice of the
// namespace ns, which is not the root one.
func forgeNamespaceCgroupPath(ns string) string {
	return filepath.Join(CgroupRoot, "opensvc-"+systemd.Escape("ns."+ns)+".slice")
}

// forgeCgroupPath creates the expected cgroup filesystem path from an object path
// This mimics the structure created by the pg system
func forgeCgroupPath(objPath naming.Path) string {
	var parts []string
	parts = append(parts, CgroupRoot)

	// Handle namespace
	if objPath.Namespace != "" && objPath.Namespace != naming.NsRoot {
		nsName := systemd.Escape("ns." + objPath.Namespace)
		parts = append(parts, "opensvc-"+nsName+".slice")
	}

	// Handle object kind and name
	objName := systemd.Escape(fmt.Sprintf("%s.%s", objPath.Kind, objPath.Name))
	if objPath.Namespace != "" && objPath.Namespace != naming.NsRoot {
		// For namespaced objects: opensvc-ns.<ns>-<kind>.<name>
		nsPrefix := systemd.Escape("ns." + objPath.Namespace)
		parts = append(parts, "opensvc-"+nsPrefix+"-"+objName+".slice")
	} else {
		// For root namespace objects: opensvc-<kind>.<name>
		parts = append(parts, "opensvc-"+objName+".slice")
	}

	return filepath.Join(parts...)
}

// Metrics for cgroup resource usage
// The metrics are emitted as const metrics by the collectors below,
// built during the walk that reads them, rather than held in vectors a
// timer keeps up to date.
//
// That is what lets the walk happen at scrape time. It also removes a
// class of bug rather than fixing it: a vector remembers every label
// combination it was ever given, so a cgroup that went away had to be
// deleted from each of them by hand, and forgetting to do that left a
// stopped object reporting the values of the last collection that found
// it, for as long as the daemon ran. Const metrics only exist for what
// the current walk found.
var (
	cgroupExistsDesc = prometheus.NewDesc("opensvc_pg_cgroup_exists",
		"Whether the cgroup exists (1) or not (0)", cgroupLabels, nil)
	cpuUsageDesc = prometheus.NewDesc("opensvc_pg_cgroup_cpu_usage_usec",
		"Total CPU usage in microseconds for the cgroup", cgroupLabels, nil)
	cpuUserUsageDesc = prometheus.NewDesc("opensvc_pg_cgroup_cpu_user_usage_usec",
		"Total user CPU usage in microseconds for the cgroup", cgroupLabels, nil)
	cpuSystemUsageDesc = prometheus.NewDesc("opensvc_pg_cgroup_cpu_system_usage_usec",
		"Total system CPU usage in microseconds for the cgroup", cgroupLabels, nil)
	memoryCurrentDesc = prometheus.NewDesc("opensvc_pg_cgroup_memory_current_bytes",
		"Current memory usage in bytes for the cgroup", cgroupLabels, nil)
	memoryMaxDesc = prometheus.NewDesc("opensvc_pg_cgroup_memory_max_bytes",
		"Memory max limit in bytes for the cgroup (+Inf = unlimited)", cgroupLabels, nil)
	cpuWeightDesc = prometheus.NewDesc("opensvc_pg_cgroup_cpu_weight",
		"CPU weight for the cgroup (cgroup v2, 1-10000, 100 by default)", cgroupLabels, nil)
	cpuQuotaDesc = prometheus.NewDesc("opensvc_pg_cgroup_cpu_quota",
		"CPU quota in microseconds per period for the cgroup (+Inf = not throttled)", cgroupLabels, nil)
	cpuPeriodDesc = prometheus.NewDesc("opensvc_pg_cgroup_cpu_period",
		"CPU period in microseconds for the cgroup", cgroupLabels, nil)
	cpuCpusDesc = prometheus.NewDesc("opensvc_pg_cgroup_cpu_cpus",
		"CPUs the cgroup runs on (count), online CPUs for the host scope", cgroupLabels, nil)
	blkioWeightDesc = prometheus.NewDesc("opensvc_pg_cgroup_blkio_weight",
		"Block IO default weight for the cgroup", cgroupLabels, nil)
	memoryStatDesc = prometheus.NewDesc("opensvc_pg_cgroup_memory_stat_bytes",
		"Memory statistics in bytes for the cgroup", cgroupStatLabels, nil)
	memoryStatPagesDesc = prometheus.NewDesc("opensvc_pg_cgroup_memory_stat_pages",
		"Page-based memory statistics for the cgroup", cgroupStatLabels, nil)
	cpuStatDesc = prometheus.NewDesc("opensvc_pg_cgroup_cpu_stat",
		"CPU statistics for the cgroup", cgroupStatLabels, nil)
	ioReadBytesDesc = prometheus.NewDesc("opensvc_pg_cgroup_io_read_bytes",
		"Bytes read by the cgroup, over the block devices no other device is stacked on (cgroup v2)", cgroupLabels, nil)
	ioWriteBytesDesc = prometheus.NewDesc("opensvc_pg_cgroup_io_write_bytes",
		"Bytes written by the cgroup, over the block devices no other device is stacked on (cgroup v2)", cgroupLabels, nil)
	ioReadIOsDesc = prometheus.NewDesc("opensvc_pg_cgroup_io_read_ios",
		"Read operations of the cgroup, over the block devices no other device is stacked on (cgroup v2)", cgroupLabels, nil)
	ioWriteIOsDesc = prometheus.NewDesc("opensvc_pg_cgroup_io_write_ios",
		"Write operations of the cgroup, over the block devices no other device is stacked on (cgroup v2)", cgroupLabels, nil)
	tasksDesc = prometheus.NewDesc("opensvc_pg_cgroup_tasks",
		"The number of tasks in the cgroup", cgroupLabels, nil)
	collectedAtDesc = prometheus.NewDesc("opensvc_pg_collected_at_seconds",
		"The time the series were read at, in seconds since the epoch: collection=walk for the node, its slices and its objects, collection=parts for the subsets and the resources of the objects asked for", []string{"collection"}, nil)

	// detailDescs is what /metrics/pg answers with.
	detailDescs = []*prometheus.Desc{
		cgroupExistsDesc, cpuUsageDesc, cpuUserUsageDesc, cpuSystemUsageDesc,
		memoryCurrentDesc, memoryMaxDesc, cpuWeightDesc,
		cpuQuotaDesc, cpuPeriodDesc, cpuCpusDesc, blkioWeightDesc,
		memoryStatDesc, memoryStatPagesDesc, cpuStatDesc,
		ioReadBytesDesc, ioWriteBytesDesc, ioReadIOsDesc, ioWriteIOsDesc,
		tasksDesc, collectedAtDesc,
	}
)

// The labels of the series: the scope says which cgroup a series is of, the
// namespace and the path the object it belongs to, and the subset and the
// rid the part of the object, for the subset and resource scopes, which are
// reported on demand only. A label that does not apply is empty.
var cgroupLabels = []string{"scope", "namespace", "path", "subset", "rid"}
var cgroupStatLabels = []string{"scope", "namespace", "path", "subset", "rid", "stat"}

// The hints, on the default registry. Every metric above carries a path
// label and so grows with the cluster, which is why they are served
// apart, at /metrics/pg. These three are what tells you to go look, and
// they are cheap enough to answer on every scrape of /metrics.
var (
	cgroupsDesc = prometheus.NewDesc("opensvc_pg_cgroups",
		"The number of cgroups reported at /metrics/pg", nil, nil)
	objectsWithoutCgroupDesc = prometheus.NewDesc("opensvc_pg_objects_without_cgroup",
		"The number of svc and vol objects with no cgroup (the cgroups that do exist are at /metrics/pg)", nil, nil)
	memoryUtilizationMaxDesc = prometheus.NewDesc("opensvc_pg_cgroup_memory_utilization_max_ratio",
		"The highest memory usage over memory limit ratio among the limited cgroups (per cgroup at /metrics/pg)", nil, nil)
)

// Manager manages the collection and reporting of cgroup metrics
type Manager struct {
	ctx    context.Context
	cancel context.CancelFunc
	log    *plog.Logger

	// mu guards snap, and is held across a walk so that concurrent
	// scrapes wait for the one in flight instead of each starting theirs.
	mu   sync.Mutex
	snap *snapshot

	detail detailCollector
	hint   hintCollector
}

// snapshot is one walk of the cgroup tree.
//
// The detail is built as const metrics during the walk, so a scrape only
// forwards them, and two scrapes can share one snapshot without copying:
// a const metric cannot be modified.
type snapshot struct {
	at     time.Time
	full   bool
	detail []prometheus.Metric

	cgroups        int
	withoutCgroup  int
	utilizationMax float64
}

// minInterval is how old a snapshot may be before a scrape walks the tree
// again. It is short: it only lets the scrapes arriving together, the
// tabs of a webapp or the nodes relaying the scrape of another, share a
// walk, which costs milliseconds. The scraper sets the pace, and a scrape
// reads the cgroups as they are, so that two scrapes a few seconds apart
// give a rate. Nothing walks while nothing is scraping.
//
// A scrape may still be answered with a walk up to minInterval older than
// itself: the time of the walk is opensvc_pg_collected_at_seconds, which a
// client computing rates divides by rather than by the time it scraped at.
var minInterval = time.Second

// emitter accumulates the metrics of one walk.
type emitter struct {
	out []prometheus.Metric

	// stacked caches, for the walk, whether a block device has another
	// stacked on it.
	stacked map[string]bool

	// buf holds the file read last: the walk reads about ten files a
	// cgroup, each parsed before the next is read.
	buf []byte

	// set is the label pairs of the cgroup emitted last. The series of
	// a cgroup, a hundred of them, share its label values, and so its
	// pairs, where each series had its own copies.
	set *labelSet

	// gauges and statPairs are the chunks the series and the label
	// lists of the stat series are cut from, an allocation a chunk
	// instead of one a series.
	gauges    []gauge
	statPairs []*dto.LabelPair
}

// labelSet is the label pairs of a cgroup, sorted by label name as the
// registry expects them, with and without a stat label.
type labelSet struct {
	values [5]string
	pairs  []*dto.LabelPair
}

// The label names, and where the label pairs sorted by name are in
// cgroupLabels: namespace, path, rid, scope, subset. The stat label of
// cgroupStatLabels sorts before subset.
var (
	sortedLabelNames = [5]string{"namespace", "path", "rid", "scope", "subset"}
	sortedLabelIndex = [5]int{1, 2, 4, 0, 3}
	statLabelName    = "stat"
	statLabelRank    = 4
)

// statLabelPairs holds the label pair of each stat name seen: the names
// are the ones of the kernel, a hundred of them, the same in every cgroup.
// A pair is never modified once stored.
var statLabelPairs sync.Map

func statLabelPair(name []byte) *dto.LabelPair {
	// The lookup converts without allocating, the store clones.
	if v, ok := statLabelPairs.Load(string(name)); ok {
		return v.(*dto.LabelPair)
	}
	s := string(name)
	v, _ := statLabelPairs.LoadOrStore(s, &dto.LabelPair{Name: &statLabelName, Value: &s})
	return v.(*dto.LabelPair)
}

// labelSetOf returns the label pairs of the cgroup labels names, the one
// made last when it is of the same cgroup.
func (e *emitter) labelSetOf(labels []string) *labelSet {
	if len(labels) != len(cgroupLabels) {
		panic(fmt.Sprintf("pgmetrics: %d label values, want %d", len(labels), len(cgroupLabels)))
	}
	if set := e.set; set != nil && set.values == [5]string(labels) {
		return set
	}
	set := &labelSet{values: [5]string(labels), pairs: make([]*dto.LabelPair, len(labels))}
	for i, j := range sortedLabelIndex {
		set.pairs[i] = &dto.LabelPair{Name: &sortedLabelNames[i], Value: &set.values[j]}
	}
	e.set = set
	return set
}

// gauge is a series of the walk: a prometheus.Metric that shares its label
// pairs with the other series of its cgroup. It is not modified once made,
// as the const metrics it replaces, so two scrapes can share a snapshot.
type gauge struct {
	desc  *prometheus.Desc
	pairs []*dto.LabelPair
	value float64
}

func (g *gauge) Desc() *prometheus.Desc { return g.desc }

func (g *gauge) Write(out *dto.Metric) error {
	v := g.value
	out.Label = g.pairs
	out.Gauge = &dto.Gauge{Value: &v}
	return nil
}

func (e *emitter) add(desc *prometheus.Desc, v float64, pairs []*dto.LabelPair) {
	if len(e.gauges) == 0 {
		e.gauges = make([]gauge, 512)
	}
	g := &e.gauges[0]
	e.gauges = e.gauges[1:]
	g.desc, g.pairs, g.value = desc, pairs, v
	e.out = append(e.out, g)
}

// gauge emits a series of a desc with the cgroup labels, or with no label
// that is not constant, as collectedAtDesc.
func (e *emitter) gauge(desc *prometheus.Desc, v float64, labels ...string) {
	if len(labels) != len(cgroupLabels) {
		e.out = append(e.out, prometheus.MustNewConstMetric(desc, prometheus.GaugeValue, v, labels...))
		return
	}
	e.add(desc, v, e.labelSetOf(labels).pairs)
}

// statGauge emits a series of a desc with the cgroup labels and the stat
// one.
func (e *emitter) statGauge(desc *prometheus.Desc, v float64, stat []byte, labels ...string) {
	set := e.labelSetOf(labels)
	n := len(set.pairs) + 1
	if len(e.statPairs) < n {
		e.statPairs = make([]*dto.LabelPair, 512*n)
	}
	pairs := e.statPairs[:n:n]
	e.statPairs = e.statPairs[n:]
	copy(pairs, set.pairs[:statLabelRank])
	pairs[statLabelRank] = statLabelPair(stat)
	copy(pairs[statLabelRank+1:], set.pairs[statLabelRank:])
	e.add(desc, v, pairs)
}

// read returns the content of the file name of the directory open as dirfd,
// valid until the next read: nothing parsed from it is kept, but as a copy.
//
// The files of a cgroup are read with the file descriptor of its directory,
// into the buffer of the walk: a path, a file and a buffer were allocated
// for each of them.
func (e *emitter) read(dirfd int, name string) ([]byte, error) {
	fd, err := retryEINTR(func() (int, error) {
		return unix.Openat(dirfd, name, unix.O_RDONLY|unix.O_CLOEXEC, 0)
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = unix.Close(fd) }()
	if e.buf == nil {
		e.buf = make([]byte, 0, 8192)
	}
	b := e.buf[:0]
	for {
		if len(b) == cap(b) {
			b = append(b, 0)[:len(b)]
		}
		n, err := retryEINTR(func() (int, error) {
			return unix.Read(fd, b[len(b):cap(b)])
		})
		if err != nil {
			e.buf = b[:0]
			return nil, err
		}
		if n <= 0 {
			break
		}
		b = b[:len(b)+n]
	}
	e.buf = b[:0]
	return b, nil
}

func retryEINTR(fn func() (int, error)) (int, error) {
	for {
		n, err := fn()
		if !errors.Is(err, unix.EINTR) {
			return n, err
		}
	}
}

// openDir opens the directory of a cgroup, for read.
func openDir(path string) (int, error) {
	return retryEINTR(func() (int, error) {
		return unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	})
}

// nextLine cuts the first line of b.
func nextLine(b []byte) (line, rest []byte) {
	if i := bytes.IndexByte(b, '\n'); i >= 0 {
		return b[:i], b[i+1:]
	}
	return b, nil
}

// nextField cuts the first field of b, as strings.Fields does for the
// spaces and the tabs.
func nextField(b []byte) (field, rest []byte) {
	i := 0
	for i < len(b) && (b[i] == ' ' || b[i] == '\t' || b[i] == '\r') {
		i++
	}
	j := i
	for j < len(b) && b[j] != ' ' && b[j] != '\t' && b[j] != '\r' {
		j++
	}
	return b[i:j], b[j:]
}

// parseUintBytes is strconv.ParseUint(s, 10, 64) of the digits of b, with no
// string made of them.
func parseUintBytes(b []byte) (uint64, bool) {
	if len(b) == 0 || len(b) > 20 {
		return 0, false
	}
	var n uint64
	for _, c := range b {
		if c < '0' || c > '9' {
			return 0, false
		}
		d := uint64(c - '0')
		if n > (math.MaxUint64-d)/10 {
			return 0, false
		}
		n = n*10 + d
	}
	return n, true
}

// detailCollector answers /metrics/pg, walking the cgroup tree when it is
// scraped rather than on a timer. The walk is shared by the scrapes, the
// filter of each picks its series out of it.
type detailCollector struct {
	m      *Manager
	filter descFilter
}

func (c detailCollector) Describe(ch chan<- *prometheus.Desc) {
	for _, desc := range detailDescs {
		if c.filter.keeps(desc) {
			ch <- desc
		}
	}
}

func (c detailCollector) Collect(ch chan<- prometheus.Metric) {
	for _, metric := range c.m.snapshot(true).detail {
		if c.filter.keeps(metric.Desc()) {
			ch <- metric
		}
	}
}

// hintCollector answers the pg metrics on /metrics. It asks for the cheap
// walk: the two counts need only a stat per object, and the utilization
// ratio two files per cgroup, where the detail opens ten.
type hintCollector struct{ m *Manager }

func (c hintCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- cgroupsDesc
	ch <- objectsWithoutCgroupDesc
	ch <- memoryUtilizationMaxDesc
}

func (c hintCollector) Collect(ch chan<- prometheus.Metric) {
	if !isUnified() {
		// A count of 0 would say the node has no group, not that they
		// are not read.
		return
	}
	s := c.m.snapshot(false)
	ch <- prometheus.MustNewConstMetric(cgroupsDesc, prometheus.GaugeValue, float64(s.cgroups))
	ch <- prometheus.MustNewConstMetric(objectsWithoutCgroupDesc, prometheus.GaugeValue, float64(s.withoutCgroup))
	ch <- prometheus.MustNewConstMetric(memoryUtilizationMaxDesc, prometheus.GaugeValue, s.utilizationMax)
}

// snapshot returns a walk no older than minInterval, doing one when what
// is cached is too old, or was the cheap walk and the detail is wanted.
func (m *Manager) snapshot(full bool) *snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.snap; s != nil && time.Since(s.at) < minInterval && (s.full || !full) {
		return s
	}
	m.snap = m.walk(full)
	return m.snap
}

func (m *Manager) walk(full bool) *snapshot {
	s := &snapshot{at: time.Now(), full: full}
	if !isUnified() {
		m.log.Tracef("the node does not hold the unified cgroup hierarchy alone, skipping collection")
		return s
	}
	if _, err := os.Stat(CgroupRoot); os.IsNotExist(err) {
		m.log.Tracef("cgroup root %s does not exist, skipping collection", CgroupRoot)
		return s
	}
	var e emitter
	if full {
		e.gauge(collectedAtDesc, epochSeconds(s.at), "walk")
	}
	visit := func(cgroupPath string, labels ...string) bool {
		if _, err := os.Stat(cgroupPath); os.IsNotExist(err) {
			if full {
				e.gauge(cgroupExistsDesc, 0, labels...)
			}
			return false
		}
		s.cgroups++
		if full {
			e.gauge(cgroupExistsDesc, 1, labels...)
		}
		if utilization := collectCgroupMetrics(&e, full, cgroupPath, labels...); utilization > s.utilizationMax {
			s.utilizationMax = utilization
		}
		return true
	}
	visit(CgroupRoot, scopeOpensvc, "", "", "", "")
	namespaces := make(map[string]struct{})
	for _, objPath := range object.StatusData.GetPaths() {
		// The configuration of a namespace makes its slice, which it
		// may cap, even with no object in it yet.
		if objPath.Namespace != naming.NsRoot && (hasCgroup(objPath.Kind) || objPath.Kind == naming.KindNscfg) {
			namespaces[objPath.Namespace] = struct{}{}
		}
		if !hasCgroup(objPath.Kind) {
			continue
		}
		if !visit(forgeCgroupPath(objPath), scopeObject, objPath.Namespace, objPath.String(), "", "") {
			s.withoutCgroup++
		}
	}
	for ns := range namespaces {
		visit(forgeNamespaceCgroupPath(ns), scopeNamespace, ns, "", "", "")
	}
	if full {
		for _, name := range otherSlices() {
			visit(filepath.Join(HostCgroupRoot, name), scopeSlice, "", name, "", "")
		}
		collectHost(&e)
	}
	s.detail = e.out
	return s
}

// epochSeconds returns t in seconds since the epoch, to the nanosecond.
func epochSeconds(t time.Time) float64 {
	return float64(t.UnixNano()) / 1e9
}

// otherSlices returns the names of the top level slices and scopes other
// than the opensvc slice, as systemd-cgtop shows them: the virtual machines
// and containers started by libvirt or podman may be in machine.slice
// rather than in the opensvc one.
func otherSlices() []string {
	entries, err := os.ReadDir(HostCgroupRoot)
	if err != nil {
		return nil
	}
	l := make([]string, 0)
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || name == filepath.Base(CgroupRoot) {
			continue
		}
		if strings.HasSuffix(name, ".slice") || strings.HasSuffix(name, ".scope") {
			l = append(l, name)
		}
	}
	return l
}

// collectHost emits the totals of the node, the host scope, with the names
// of the cgroup series where they mean the same: the root cgroup has no
// memory.current nor pids.current, so the memory and the task count are the
// ones of the kernel.
//
//   - cpu usage: the cpu.stat of the root cgroup, which counts the whole node
//     on cgroup v2, or /proc/stat.
//   - cpu cpus: the online cpus.
//   - memory current: MemTotal minus MemAvailable, and memory max MemTotal.
//   - io: the io.stat of the root cgroup, the devices stacked on left out.
//   - tasks: the tasks of the node, the total of /proc/loadavg.
func collectHost(e *emitter) {
	labels := []string{scopeHost, "", "", "", ""}
	if cpuStat, err := readFile(HostCgroupRoot, "cpu.stat"); err == nil {
		parseCPUStat(e, []byte(cpuStat), labels...)
	} else if usec, err := procStatUsageUsec(); err == nil {
		e.gauge(cpuUsageDesc, usec, labels...)
	}
	if online, err := os.ReadFile(CPUOnlineFile); err == nil {
		e.gauge(cpuCpusDesc, float64(countCPUs(strings.TrimSpace(string(online)))), labels...)
	}
	if total, available, err := memInfo(); err == nil {
		e.gauge(memoryCurrentDesc, total-available, labels...)
		e.gauge(memoryMaxDesc, total, labels...)
	}
	if ioStat, err := readFile(HostCgroupRoot, "io.stat"); err == nil {
		parseIOStat(e, []byte(ioStat), labels...)
	}
	if loadavg, err := readFile(ProcRoot, "loadavg"); err == nil {
		// "0.10 0.20 0.30 <running>/<total> <last pid>"
		if fields := strings.Fields(loadavg); len(fields) >= 4 {
			if _, total, ok := strings.Cut(fields[3], "/"); ok {
				if val, err := parseUint(total); err == nil {
					e.gauge(tasksDesc, float64(val), labels...)
				}
			}
		}
	}
}

// procStatUsageUsec returns the cpu time the node spent out of idle and
// iowait, in microseconds, from the "cpu" line of /proc/stat, which counts
// in USER_HZ, 100 a second on Linux.
func procStatUsageUsec() (float64, error) {
	b, err := readFile(ProcRoot, "stat")
	if err != nil {
		return 0, err
	}
	line, _, _ := strings.Cut(b, "\n")
	fields := strings.Fields(line)
	if len(fields) < 9 || fields[0] != "cpu" {
		return 0, fmt.Errorf("stat: no cpu line in %q", line)
	}
	var ticks uint64
	// user nice system idle iowait irq softirq steal
	for _, i := range []int{1, 2, 3, 6, 7, 8} {
		v, err := parseUint(fields[i])
		if err != nil {
			return 0, err
		}
		ticks += v
	}
	return float64(ticks) * 1e6 / 100, nil
}

// memInfo returns MemTotal and MemAvailable, in bytes, from /proc/meminfo.
func memInfo() (total, available float64, err error) {
	b, err := readFile(ProcRoot, "meminfo")
	if err != nil {
		return 0, 0, err
	}
	var haveTotal, haveAvailable bool
	for _, line := range strings.Split(b, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		v, err := parseUint(fields[1])
		if err != nil {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			total, haveTotal = float64(v)*1024, true
		case "MemAvailable:":
			available, haveAvailable = float64(v)*1024, true
		}
	}
	if !haveTotal || !haveAvailable {
		return 0, 0, fmt.Errorf("meminfo: no MemTotal or MemAvailable")
	}
	return total, available, nil
}

// New creates a new pgmetrics manager.
//
// It takes no queue sizer any more: it subscribes to nothing, having no
// goroutine left to receive on. The cgroup tree is read by the scrapes
// that ask for it.
func New() *Manager {
	return &Manager{
		log: plog.NewDefaultLogger().
			Attr("pkg", "daemon/pgmetrics").
			WithPrefix("daemon: pgmetrics: "),
	}
}

// Start registers the collectors. There is no goroutine to start any
// more: the work happens on the scrapes that ask for it.
func (m *Manager) Start(parent context.Context) error {
	m.log.Infof("starting")
	defer m.log.Infof("started")
	m.ctx, m.cancel = context.WithCancel(parent)
	m.registerMetrics()
	return nil
}

func (m *Manager) Stop() error {
	m.log.Infof("stopping")
	defer m.log.Infof("stopped")
	m.cancel()
	m.unregisterMetrics()
	return nil
}

// running is the manager whose walk a filtered scrape of /metrics/pg
// reads, the unfiltered ones going through metricsreg.PG.
var running atomic.Pointer[Manager]

func (m *Manager) registerMetrics() {
	m.detail = detailCollector{m: m}
	m.hint = hintCollector{m: m}
	metricsreg.PG.MustRegister(m.detail)
	prometheus.MustRegister(m.hint)
	running.Store(m)
}

func (m *Manager) unregisterMetrics() {
	running.CompareAndSwap(m, nil)
	metricsreg.PG.Unregister(m.detail)
	prometheus.Unregister(m.hint)
}

// collectCgroupMetrics reads one cgroup and returns its memory usage over
// its memory limit, or 0 when it has no limit or either value could not
// be read.
//
// With full false it reads only the two files that ratio needs and emits
// nothing. That is the walk a scrape of /metrics wants: the hint tells
// you whether to go and look, and it should not cost what looking costs.
func collectCgroupMetrics(e *emitter, full bool, cgroupPath string, labels ...string) (memoryUtilization float64) {
	// Read memory.current and memory.max first: they are the only files
	// the hint walk opens, and the ratio is computed from them.
	dirfd, err := openDir(cgroupPath)
	if err != nil {
		return 0
	}
	defer func() { _ = unix.Close(dirfd) }()
	var memCurrentVal, memMaxVal float64
	var haveCurrent, haveMax bool
	if memCurrent, err := e.read(dirfd, "memory.current"); err == nil {
		if val, err := parseUint(string(memCurrent)); err == nil {
			if full {
				e.gauge(memoryCurrentDesc, float64(val), labels...)
			}
			memCurrentVal, haveCurrent = float64(val), true
		}
	}

	// Read memory.max
	if memMax, err := e.read(dirfd, "memory.max"); err == nil {
		if val, err := parseLimit(string(memMax)); err == nil {
			if full {
				e.gauge(memoryMaxDesc, val, labels...)
			}
			memMaxVal, haveMax = val, true
		}
	}
	if haveCurrent && haveMax && !math.IsInf(memMaxVal, 1) && memMaxVal > 0 {
		memoryUtilization = memCurrentVal / memMaxVal
	}
	if !full {
		return memoryUtilization
	}

	// Read cpu.stat
	if cpuStat, err := e.read(dirfd, "cpu.stat"); err == nil {
		parseCPUStat(e, cpuStat, labels...)
	}

	// Read memory.stat
	if memStat, err := e.read(dirfd, "memory.stat"); err == nil {
		parseMemoryStat(e, memStat, labels...)
	}

	// Read cpu.weight. The files read here are those of the unified
	// hierarchy alone, the only one collected: see isUnified.
	if cpuWeight, err := e.read(dirfd, "cpu.weight"); err == nil {
		if val, err := parseUint(string(cpuWeight)); err == nil {
			e.gauge(cpuWeightDesc, float64(val), labels...)
		}
	}

	// Read cpu.max, which carries the quota and the period in one file,
	// both in microseconds.
	if cpuMax, err := e.read(dirfd, "cpu.max"); err == nil {
		if quota, period, err := parseCPUMax(string(cpuMax)); err == nil {
			e.gauge(cpuQuotaDesc, quota, labels...)
			e.gauge(cpuPeriodDesc, period, labels...)
		}
	}

	// Read cpuset.cpus.effective, the cpus the cgroup runs on, or
	// cpuset.cpus where there is no effective one. An empty cpuset.cpus
	// is the cpus of the parent, not none: no series rather than a zero.
	for _, name := range []string{"cpuset.cpus.effective", "cpuset.cpus"} {
		cpusetCPUs, err := e.read(dirfd, name)
		if err != nil {
			continue
		}
		if count := countCPUs(strings.TrimSpace(string(cpusetCPUs))); count > 0 {
			e.gauge(cpuCpusDesc, float64(count), labels...)
		}
		break
	}

	// Read io.stat (cgroup v2), whose devices the io controller of the
	// cgroup accounts, and pids.current. A cgroup whose controller is not
	// enabled has neither file, and no series rather than a zero.
	if ioStat, err := e.read(dirfd, "io.stat"); err == nil {
		parseIOStat(e, ioStat, labels...)
	}
	if pids, err := e.read(dirfd, "pids.current"); err == nil {
		if val, err := parseUint(string(pids)); err == nil {
			e.gauge(tasksDesc, float64(val), labels...)
		}
	}

	// Read io.weight
	if ioWeight, err := e.read(dirfd, "io.weight"); err == nil {
		if val, err := parseIOWeight(string(ioWeight)); err == nil {
			e.gauge(blkioWeightDesc, float64(val), labels...)
		}
	}

	return memoryUtilization
}

func parseCPUStat(e *emitter, content []byte, labels ...string) {
	for len(content) > 0 {
		var line []byte
		line, content = nextLine(content)
		statName, rest := nextField(line)
		value, _ := nextField(rest)
		statValue, ok := parseUintBytes(value)
		if !ok {
			continue
		}

		// Set the specific metric based on stat name
		switch string(statName) {
		case "usage_usec":
			e.gauge(cpuUsageDesc, float64(statValue), labels...)
		case "user_usec":
			e.gauge(cpuUserUsageDesc, float64(statValue), labels...)
		case "system_usec":
			e.gauge(cpuSystemUsageDesc, float64(statValue), labels...)
		default:
			// Other CPU stats
			e.statGauge(cpuStatDesc, float64(statValue), statName, labels...)
		}
	}
}

// parseIOStat sums the io.stat lines, "<major>:<minor> rbytes=<n> wbytes=<n>
// rios=<n> wios=<n> ...", over the devices no other device is stacked on.
//
// An io to a device mapper, md or multipath device is accounted to it and to
// the devices under it too: summing them all would count it twice. The
// devices a stacked device holds are left out, as the holders directory of
// the device, or of one of its partitions, names them. The stacks the kernel
// does not record there, drbd over its backing device, a loop device over a
// file, are counted at both levels.
func parseIOStat(e *emitter, content []byte, labels ...string) {
	var rbytes, wbytes, rios, wios uint64
	for len(content) > 0 {
		var line, dev, field []byte
		line, content = nextLine(content)
		dev, line = nextField(line)
		if field, _ = nextField(line); len(field) == 0 || e.isStacked(dev) {
			continue
		}
		for {
			if field, line = nextField(line); len(field) == 0 {
				break
			}
			k, v, ok := bytes.Cut(field, []byte{'='})
			if !ok {
				continue
			}
			n, ok := parseUintBytes(v)
			if !ok {
				continue
			}
			switch string(k) {
			case "rbytes":
				rbytes += n
			case "wbytes":
				wbytes += n
			case "rios":
				rios += n
			case "wios":
				wios += n
			}
		}
	}
	e.gauge(ioReadBytesDesc, float64(rbytes), labels...)
	e.gauge(ioWriteBytesDesc, float64(wbytes), labels...)
	e.gauge(ioReadIOsDesc, float64(rios), labels...)
	e.gauge(ioWriteIOsDesc, float64(wios), labels...)
}

// isStacked says another block device is stacked on the device dev, a
// "<major>:<minor>": its holders directory, or the one of a partition of it,
// is not empty.
func (e *emitter) isStacked(devName []byte) bool {
	if v, ok := e.stacked[string(devName)]; ok {
		return v
	}
	// A copy: devName is of the read buffer.
	dev := string(devName)
	if e.stacked == nil {
		e.stacked = make(map[string]bool)
	}
	dir := filepath.Join(BlockRoot, dev)
	v := hasEntries(filepath.Join(dir, "holders"))
	if !v {
		entries, _ := os.ReadDir(dir)
		for _, entry := range entries {
			// A partition is a directory: the files, the links and
			// the directories of the kernel are no partition, and a
			// stat of each, 30 a device, was most of the walk cost.
			if !entry.IsDir() || notPartition[entry.Name()] {
				continue
			}
			if _, err := os.Stat(filepath.Join(dir, entry.Name(), "partition")); err != nil {
				continue
			}
			if hasEntries(filepath.Join(dir, entry.Name(), "holders")) {
				v = true
				break
			}
		}
	}
	e.stacked[dev] = v
	return v
}

// notPartition is the directories the kernel has in the sysfs directory of
// a block device, none of them a partition.
var notPartition = map[string]bool{
	"holders":   true,
	"integrity": true,
	"mq":        true,
	"power":     true,
	"queue":     true,
	"slaves":    true,
	"trace":     true,
}

func hasEntries(dir string) bool {
	entries, err := os.ReadDir(dir)
	return err == nil && len(entries) > 0
}

// pageStats is the page-based memory statistics (in pages, not bytes):
// page counters that have the _pages suffix.
var pageStats = map[string]bool{
	"workingset_refault_anon":  true,
	"workingset_refault_file":  true,
	"workingset_activate_anon": true,
	"workingset_activate_file": true,
	"workingset_restore_anon":  true,
	"workingset_restore_file":  true,
	"workingset_nodereclaim":   true,
	"pgscan":                   true,
	"pgsteal":                  true,
	"pgscan_kswapd":            true,
	"pgscan_direct":            true,
	"pgscan_khugepaged":        true,
	"pgsteal_kswapd":           true,
	"pgsteal_direct":           true,
	"pgsteal_khugepaged":       true,
	"pgfault":                  true,
	"pgmajfault":               true,
	"pgrefill":                 true,
	"pgactivate":               true,
	"pgdeactivate":             true,
	"pglazyfree":               true,
	"pglazyfreed":              true,
	"zswpin":                   true,
	"zswpout":                  true,
	"zswpwb":                   true,
	"thp_fault_alloc":          true,
	"thp_collapse_alloc":       true,
	"thp_swpout":               true,
	"thp_swpout_fallback":      true,
}

func parseMemoryStat(e *emitter, content []byte, labels ...string) {
	for len(content) > 0 {
		var line []byte
		line, content = nextLine(content)
		statName, rest := nextField(line)
		value, _ := nextField(rest)
		statValue, ok := parseUintBytes(value)
		if !ok {
			continue
		}

		// Route to appropriate metric based on whether it's page-based or byte-based
		if pageStats[string(statName)] {
			e.statGauge(memoryStatPagesDesc, float64(statValue), statName, labels...)
		} else {
			e.statGauge(memoryStatDesc, float64(statValue), statName, labels...)
		}
	}
}

func readFile(dir, filename string) (string, error) {
	path := filepath.Join(dir, filename)
	content, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(content), nil
}

func parseUint(s string) (uint64, error) {
	return strconv.ParseUint(strings.TrimSpace(s), 10, 64)
}

// parseLimit parses a cgroup v2 limit file, which holds a number or the
// literal "max" when the resource is not limited.
//
// Unlimited comes back as +Inf, which is what prometheus uses for no
// limit. Returning an error instead, as parsing it as a number did, left
// the series unpublished on every cgroup that had no limit set, which is
// all of them by default: cgroup_memory_max_bytes was empty. And 0 would
// not do either, being indistinguishable from a limit of zero.
func parseLimit(s string) (float64, error) {
	s = strings.TrimSpace(s)
	if s == "max" {
		return math.Inf(1), nil
	}
	v, err := parseUint(s)
	if err != nil {
		return 0, err
	}
	return float64(v), nil
}

// parseCPUMax parses cgroup v2 cpu.max, which is "$QUOTA $PERIOD" in
// microseconds, $QUOTA being the literal "max" on a cgroup that is not
// throttled.
func parseCPUMax(s string) (quota, period float64, err error) {
	fields := strings.Fields(s)
	if len(fields) != 2 {
		return 0, 0, fmt.Errorf("cpu.max: want 2 fields, got %d in %q", len(fields), strings.TrimSpace(s))
	}
	if quota, err = parseLimit(fields[0]); err != nil {
		return 0, 0, err
	}
	if period, err = parseLimit(fields[1]); err != nil {
		return 0, 0, err
	}
	return quota, period, nil
}

// parseIOWeight reads the default weight out of io.weight, whose form is
// "default $WEIGHT" followed by optional per device lines.
func parseIOWeight(s string) (uint64, error) {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	fields := strings.Fields(line)
	if len(fields) == 2 && fields[0] == "default" {
		return parseUint(fields[1])
	}
	return 0, fmt.Errorf("io.weight: no default weight in %q", line)
}

// countCPUs counts the number of CPUs in a cpuset.cpus string
// Format: "0-3,5,7-9" -> 7 CPUs (0,1,2,3,5,7,8,9)
func countCPUs(cpus string) int {
	if cpus == "" {
		return 0
	}
	count := 0
	ranges := strings.Split(cpus, ",")
	for _, r := range ranges {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		if strings.Contains(r, "-") {
			parts := strings.Split(r, "-")
			if len(parts) == 2 {
				start, err1 := strconv.Atoi(parts[0])
				end, err2 := strconv.Atoi(parts[1])
				if err1 == nil && err2 == nil {
					count += end - start + 1
				}
			}
		} else {
			if _, err := strconv.Atoi(r); err == nil {
				count++
			}
		}
	}
	return count
}
