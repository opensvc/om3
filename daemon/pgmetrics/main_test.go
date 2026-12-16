package pgmetrics

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"strings"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/util/metricsreg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// countSeries counts the metrics a collector emits. Done by hand rather
// than with prometheus' testutil, which is not in the module graph and
// would cost a go mod tidy to add.
func countSeries(c prometheus.Collector) int {
	ch := make(chan prometheus.Metric, 1024)
	c.Collect(ch)
	close(ch)
	n := 0
	for range ch {
		n++
	}
	return n
}

func TestParseLimit(t *testing.T) {
	// "max" is what a cgroup v2 limit file holds when nothing is limited,
	// which is the default, so getting this wrong left the metric empty
	// on every cgroup rather than on an unusual one.
	v, err := parseLimit("max\n")
	require.NoError(t, err)
	assert.True(t, math.IsInf(v, 1), "unlimited must be +Inf, got %v", v)

	v, err = parseLimit(" 1073741824 \n")
	require.NoError(t, err)
	assert.Equal(t, float64(1073741824), v)

	_, err = parseLimit("not a number")
	assert.Error(t, err)
}

func TestUnlimitedRendersAsPlusInf(t *testing.T) {
	reg := prometheus.NewRegistry()
	vec := prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "m"}, []string{"p"})
	reg.MustRegister(vec)
	v, err := parseLimit("max")
	if err != nil {
		t.Fatal(err)
	}
	vec.WithLabelValues("a").Set(v)
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	var sb strings.Builder
	enc := expfmt.NewEncoder(&sb, expfmt.NewFormat(expfmt.TypeTextPlain))
	for _, f := range families {
		if err := enc.Encode(f); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("exposition:\n%s", sb.String())
	if !strings.Contains(sb.String(), "+Inf") {
		t.Fatalf("expected +Inf")
	}
}

func TestParseCPUMax(t *testing.T) {
	// The default on every cgroup v2 node: not throttled.
	quota, period, err := parseCPUMax("max 100000\n")
	require.NoError(t, err)
	assert.True(t, math.IsInf(quota, 1), "an unthrottled quota must be +Inf, got %v", quota)
	assert.Equal(t, float64(100000), period)

	quota, period, err = parseCPUMax("200000 100000\n")
	require.NoError(t, err)
	assert.Equal(t, float64(200000), quota)
	assert.Equal(t, float64(100000), period)

	_, _, err = parseCPUMax("100000\n")
	assert.Error(t, err, "one field is not a cpu.max")
}

func TestParseIOWeight(t *testing.T) {
	// cgroup v2, which is what made cgroup_blkio_weight empty: the bare
	// number parse rejected the "default " prefix.
	v, err := parseIOWeight("default 100\n")
	require.NoError(t, err)
	assert.Equal(t, uint64(100), v)

	v, err = parseIOWeight("default 250\n8:0 200\n8:16 300\n")
	require.NoError(t, err)
	assert.Equal(t, uint64(250), v, "per device lines follow the default and are not it")

	// A bare number is the blkio.weight of cgroup v1, which is not read.
	_, err = parseIOWeight("500\n")
	assert.Error(t, err)

	_, err = parseIOWeight("default\n")
	assert.Error(t, err)
}

// TestParsersAcceptThisHostsCgroupFiles is the check that would have
// caught every one of these: it reads the real files rather than the ones
// the author imagined, and fails if a parser rejects what the kernel
// actually writes. It skips where there is no opensvc cgroup tree.
func TestParsersAcceptThisHostsCgroupFiles(t *testing.T) {
	dirs, err := filepath.Glob(filepath.Join(CgroupRoot, "*.slice"))
	if err != nil || len(dirs) == 0 {
		t.Skipf("no cgroup under %s to read", CgroupRoot)
	}
	dir := dirs[0]
	t.Logf("reading %s", dir)
	checked := 0
	for name, parse := range map[string]func(string) error{
		"memory.max":     func(s string) error { _, err := parseLimit(s); return err },
		"memory.current": func(s string) error { _, err := parseUint(s); return err },
		"cpu.max":        func(s string) error { _, _, err := parseCPUMax(s); return err },
		"cpu.weight":     func(s string) error { _, err := parseUint(s); return err },
		"io.weight":      func(s string) error { _, err := parseIOWeight(s); return err },
	} {
		content, err := readFile(dir, name)
		if err != nil {
			t.Logf("%s: absent on this host", name)
			continue
		}
		checked++
		assert.NoError(t, parse(content), "%s holds %q, which the parser rejects", name, strings.TrimSpace(content))
	}
	assert.Greater(t, checked, 0, "no cgroup file was readable, the test proved nothing")
}

// TestMetricsGoToTheDetailRegistry pins which registry the per cgroup
// series land in. They carry a path label, so on a large cluster they are
// most of what /metrics used to cost, and they are served at /metrics/pg
// instead.
func withFakeCgroupTree(t testing.TB, paths []string, withCgroup []string) *Manager {
	t.Helper()
	host := t.TempDir()
	root := filepath.Join(host, "opensvc.slice")
	require.NoError(t, os.MkdirAll(root, 0755))
	wasRoot, wasData := CgroupRoot, object.StatusData
	wasHost, wasProc, wasOnline, wasBlock := HostCgroupRoot, ProcRoot, CPUOnlineFile, BlockRoot
	CgroupRoot, HostCgroupRoot = root, host
	withUnified(t, true)
	ProcRoot = t.TempDir()
	CPUOnlineFile = filepath.Join(ProcRoot, "online")
	// No block device is stacked on another unless a test says so: the
	// devices of the host running the tests, as a loop device holding a
	// volume group, would drop the io of the fixtures from the sums.
	BlockRoot = t.TempDir()
	object.StatusData = object.NewData[object.Status]()
	t.Cleanup(func() {
		CgroupRoot, object.StatusData = wasRoot, wasData
		HostCgroupRoot, ProcRoot, CPUOnlineFile, BlockRoot = wasHost, wasProc, wasOnline, wasBlock
	})

	for _, ps := range paths {
		p, err := naming.ParsePath(ps)
		require.NoError(t, err)
		object.StatusData.Set(p, &object.Status{})
	}
	for _, ps := range withCgroup {
		p, err := naming.ParsePath(ps)
		require.NoError(t, err)
		writeCgroupFiles(t, forgeCgroupPath(p))
	}
	return New()
}

// writeCgroupFiles makes the cgroup dir, with the files the walk reads.
func writeCgroupFiles(t testing.TB, dir string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0755))
	for name, content := range map[string]string{
		"memory.current": "16384\n",
		"memory.max":     "65536\n",
		"cpu.max":        "max 100000\n",
		"cpu.weight":     "100\n",
		"io.weight":      "default 100\n",
		"cpu.stat":       "usage_usec 1000\nuser_usec 600\nsystem_usec 400\nnr_periods 3\n",
		"memory.stat":    "anon 4096\nfile 8192\npgfault 12\n",
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0644))
	}
}

func isRegistered(reg prometheus.Registerer, name string) bool {
	probe := prometheus.NewGauge(prometheus.GaugeOpts{Name: name, Help: "probe"})
	if err := reg.Register(probe); err != nil {
		return true
	}
	reg.Unregister(probe)
	return false
}

func TestCollectorsGoToTheRightRegistries(t *testing.T) {
	m := New()
	m.registerMetrics()
	t.Cleanup(m.unregisterMetrics)

	for _, desc := range detailDescs {
		name := descName(t, desc)
		assert.True(t, isRegistered(metricsreg.PG, name), "%s must be served at /metrics/pg", name)
		assert.False(t, isRegistered(prometheus.DefaultRegisterer, name), "%s must not be on /metrics", name)
	}
	for _, name := range []string{
		"opensvc_pg_cgroups",
		"opensvc_pg_objects_without_cgroup",
		"opensvc_pg_cgroup_memory_utilization_max_ratio",
	} {
		assert.True(t, isRegistered(prometheus.DefaultRegisterer, name), "%s is the hint, it belongs on /metrics", name)
		assert.False(t, isRegistered(metricsreg.PG, name), "%s must not also be at /metrics/pg", name)
	}
}

func descName(t *testing.T, desc *prometheus.Desc) string {
	t.Helper()
	s := desc.String()
	start := strings.Index(s, `fqName: "`) + len(`fqName: "`)
	return s[start : start+strings.Index(s[start:], `"`)]
}

// TestAVanishedCgroupLeavesNoSeries is what used to need a deletion pass
// over every vector, and a pair of maps to know which cgroups to run it
// for. A walk emits metrics for what it found, so a cgroup that is gone
// is simply not in the next one.
func TestAVanishedCgroupLeavesNoSeries(t *testing.T) {
	m := withFakeCgroupTree(t, []string{"ns1/svc/a", "ns1/svc/b"}, []string{"ns1/svc/a"})

	s := m.snapshot(true)
	assert.Equal(t, 3, s.cgroups, "the opensvc slice, the ns1 slice and ns1/svc/a")
	assert.Equal(t, 1, s.withoutCgroup)
	assert.Contains(t, seriesOf(s.detail, "opensvc_pg_cgroup_memory_current_bytes"), `object,ns1,ns1/svc/a`)

	p, err := naming.ParsePath("ns1/svc/a")
	require.NoError(t, err)
	require.NoError(t, os.RemoveAll(forgeCgroupPath(p)))

	m.snap = nil // the cache would otherwise still hold the walk above
	s = m.snapshot(true)
	assert.Equal(t, 2, s.cgroups)
	assert.Equal(t, 2, s.withoutCgroup)
	assert.NotContains(t, seriesOf(s.detail, "opensvc_pg_cgroup_memory_current_bytes"), `object,ns1,ns1/svc/a`,
		"the usage series must go with the cgroup")
	assert.Contains(t, valuesOf(s.detail, "opensvc_pg_cgroup_exists"), `object,ns1,ns1/svc/a=0`,
		"and exists must stay, to report it is gone")
}

// The opensvc slice and the slice of each namespace are reported as the
// objects are, told apart by the scope label: what runs in a namespace
// slice outside of its objects, and the total of the node, are read from
// them. The root namespace has no slice, its objects are in the opensvc one.
func TestTheSlicesAreReportedByScope(t *testing.T) {
	m := withFakeCgroupTree(t, []string{"ns1/svc/a", "svc/b", "ns2/vol/c"}, []string{"ns1/svc/a", "svc/b"})
	writeCgroupFiles(t, CgroupRoot)
	writeCgroupFiles(t, forgeNamespaceCgroupPath("ns1"))

	s := m.snapshot(true)
	assert.ElementsMatch(t, []string{
		"opensvc,,=1",
		"namespace,ns1,=1",
		"namespace,ns2,=0",
		"object,ns1,ns1/svc/a=1",
		"object,root,b=1",
		"object,ns2,ns2/vol/c=0",
	}, valuesOf(s.detail, "opensvc_pg_cgroup_exists"))
	assert.ElementsMatch(t, []string{
		"opensvc,,",
		"namespace,ns1,",
		"object,ns1,ns1/svc/a",
		"object,root,b",
	}, seriesOf(s.detail, "opensvc_pg_cgroup_memory_current_bytes"))
}

// The objects with no process group, the namespace configurations, the
// secrets, the configmaps and the users, have no cgroup to report: they
// are not reported missing either.
func TestTheObjectsWithNoProcessGroupAreNotReported(t *testing.T) {
	m := withFakeCgroupTree(t, []string{"ns1/svc/a", "ns1/", "/", "ns1/sec/s", "ns1/cfg/c", "system/usr/u"}, []string{"ns1/svc/a"})

	s := m.snapshot(true)
	assert.Equal(t, 0, s.withoutCgroup)
	for _, v := range valuesOf(s.detail, "opensvc_pg_cgroup_exists") {
		assert.True(t, strings.HasPrefix(v, "opensvc,") || strings.HasPrefix(v, "namespace,ns1,") || strings.HasPrefix(v, "object,ns1,ns1/svc/a="), v)
	}
}

// seriesOf returns the label values, joined by commas, of the series named
// name in metrics.
func seriesOf(metrics []prometheus.Metric, name string) []string {
	l := make([]string, 0)
	for _, v := range valuesOf(metrics, name) {
		l = append(l, v[:strings.LastIndex(v, "=")])
	}
	return l
}

// valuesOf returns the label values, joined by commas, and the value of the
// series named name in metrics, as "<labels>=<value>".
func valuesOf(metrics []prometheus.Metric, name string) []string {
	l := make([]string, 0)
	for _, metric := range metrics {
		if !strings.Contains(metric.Desc().String(), `fqName: "`+name+`"`) {
			continue
		}
		var pb dto.Metric
		if err := metric.Write(&pb); err != nil {
			continue
		}
		values := make([]string, 0, len(pb.Label))
		for _, label := range []string{"scope", "namespace", "path", "stat"} {
			for _, lp := range pb.Label {
				if lp.GetName() == label {
					values = append(values, lp.GetValue())
				}
			}
		}
		l = append(l, fmt.Sprintf("%s=%g", strings.Join(values, ","), pb.GetGauge().GetValue()))
	}
	return l
}

func metricNames(metrics []prometheus.Metric) []string {
	seen := make(map[string]bool, len(metrics))
	l := make([]string, 0, len(metrics))
	for _, metric := range metrics {
		name := metric.Desc().String()
		start := strings.Index(name, `fqName: "`) + len(`fqName: "`)
		name = name[start : start+strings.Index(name[start:], `"`)]
		if !seen[name] {
			seen[name] = true
			l = append(l, name)
		}
	}
	return l
}

// TestTheHintWalkDoesNotPayForTheDetail is the point of the split: a
// scrape of /metrics happens every few seconds and must not open the ten
// files per cgroup that /metrics/pg needs.
func TestTheHintWalkDoesNotPayForTheDetail(t *testing.T) {
	m := withFakeCgroupTree(t, []string{"ns1/svc/a", "ns1/svc/b"}, []string{"ns1/svc/a"})

	s := m.snapshot(false)
	assert.Empty(t, s.detail, "the cheap walk emits no detail")
	assert.Equal(t, 3, s.cgroups, "but still counts the cgroups, the slices included")
	assert.Equal(t, 1, s.withoutCgroup)
	assert.InDelta(t, 16384.0/65536.0, s.utilizationMax, 1e-9, "and still reads the two files the ratio needs")
}

// TestSnapshotIsReusedWithinMinInterval keeps the walk from happening on
// every scrape: /metrics is scraped far more often than the tree changes.
func TestSnapshotIsReusedWithinMinInterval(t *testing.T) {
	m := withFakeCgroupTree(t, []string{"ns1/svc/a"}, []string{"ns1/svc/a"})

	first := m.snapshot(true)
	assert.Same(t, first, m.snapshot(true), "a second scrape reuses the walk")
	assert.Same(t, first, m.snapshot(false), "and a hint scrape is happy with a full one")

	// A hint walk is not enough for the detail, though.
	cheap := &snapshot{at: time.Now(), full: false}
	m.snap = cheap
	got := m.snapshot(true)
	assert.NotSame(t, cheap, got, "the detail must not be served from a cheap walk")
	assert.True(t, got.full)
	assert.NotEmpty(t, got.detail)
}

// A client computing a rate divides by the time the two walks it was
// answered with were done at, which a reused walk makes earlier than the
// scrape: the detail says when, and the hint, which has no rate, does not.
func TestTheWalkSaysWhenItWasDone(t *testing.T) {
	m := withFakeCgroupTree(t, []string{"ns1/svc/a"}, []string{"ns1/svc/a"})

	s := m.snapshot(true)
	assert.Equal(t, []string{fmt.Sprintf("=%g", epochSeconds(s.at))}, valuesOf(s.detail, "opensvc_pg_collected_at_seconds"))

	m.snap = nil
	assert.Empty(t, valuesOf(m.snapshot(false).detail, "opensvc_pg_collected_at_seconds"))
}

func BenchmarkWalkFull(b *testing.B) {
	m := benchTree(b)
	b.ResetTimer()
	for b.Loop() {
		m.walk(true)
	}
}

func BenchmarkWalkHint(b *testing.B) {
	m := benchTree(b)
	b.ResetTimer()
	for b.Loop() {
		m.walk(false)
	}
}

func benchTree(b *testing.B) *Manager {
	paths := make([]string, 0, 100)
	for i := range 100 {
		paths = append(paths, fmt.Sprintf("ns1/svc/o%d", i))
	}
	return withFakeCgroupTree(b, paths, paths[:24])
}

// The io of a cgroup is summed over the block devices no other device is
// stacked on: an io to a multipath device is accounted to its paths too, and
// one to a logical volume to the partition it is on. The tasks are the
// pids.current of the cgroup. A cgroup with neither file has no series.
func TestIOAndTasks(t *testing.T) {
	m := withFakeCgroupTree(t, []string{"ns1/svc/a", "ns1/svc/b"}, []string{"ns1/svc/a", "ns1/svc/b"})
	wasBlock := BlockRoot
	BlockRoot = t.TempDir()
	t.Cleanup(func() { BlockRoot = wasBlock })

	// 252:0 is a multipath device over 8:0 and 8:16, 252:1 a logical
	// volume on the partition 8:33 of 8:32, and 7:0 a device nothing is
	// stacked on.
	for dir, holders := range map[string][]string{
		"252:0":       nil,
		"252:1":       nil,
		"7:0":         nil,
		"8:0":         {"dm-0"},
		"8:16":        {"dm-0"},
		"8:32":        nil,
		"8:32/sdc1":   {"dm-1"},
		"8:32/subdir": {"x"},
	} {
		require.NoError(t, os.MkdirAll(filepath.Join(BlockRoot, dir, "holders"), 0755))
		for _, h := range holders {
			require.NoError(t, os.WriteFile(filepath.Join(BlockRoot, dir, "holders", h), nil, 0644))
		}
	}
	require.NoError(t, os.WriteFile(filepath.Join(BlockRoot, "8:32/sdc1/partition"), []byte("1\n"), 0644))
	// A directory with holders that is not a partition is not one.
	require.NoError(t, os.MkdirAll(filepath.Join(BlockRoot, "8:48/subdir/holders/x"), 0755))

	p, err := naming.ParsePath("ns1/svc/a")
	require.NoError(t, err)
	dir := forgeCgroupPath(p)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "io.stat"), []byte(
		"252:0 rbytes=100 wbytes=10 rios=1 wios=2 dbytes=0 dios=0\n"+
			"8:0 rbytes=50 wbytes=5 rios=1 wios=1 dbytes=0 dios=0\n"+
			"8:16 rbytes=50 wbytes=5 rios=1 wios=1 dbytes=0 dios=0\n"+
			"252:1 rbytes=1000 wbytes=100 rios=3 wios=4 dbytes=0 dios=0\n"+
			"8:32 rbytes=1000 wbytes=100 rios=3 wios=4 dbytes=0 dios=0\n"+
			"7:0 rbytes=1 wbytes=1 rios=1 wios=1 dbytes=0 dios=0\n"+
			"8:48 rbytes=2 wbytes=2 rios=2 wios=2 dbytes=0 dios=0\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "pids.current"), []byte("7\n"), 0644))

	s := m.snapshot(true)
	for name, want := range map[string]string{
		"opensvc_pg_cgroup_io_read_bytes":  "object,ns1,ns1/svc/a=1103",
		"opensvc_pg_cgroup_io_write_bytes": "object,ns1,ns1/svc/a=113",
		"opensvc_pg_cgroup_io_read_ios":    "object,ns1,ns1/svc/a=7",
		"opensvc_pg_cgroup_io_write_ios":   "object,ns1,ns1/svc/a=9",
		"opensvc_pg_cgroup_tasks":          "object,ns1,ns1/svc/a=7",
	} {
		assert.Equal(t, []string{want}, valuesOf(s.detail, name), name)
	}
}

// The host scope reports the totals of the node, the root cgroup having no
// memory.current nor pids.current, and the slice scope the other top level
// slices, the opensvc one being the opensvc scope.
func TestTheHostAndTheOtherSlices(t *testing.T) {
	m := withFakeCgroupTree(t, []string{"svc/a"}, []string{"svc/a"})
	writeCgroupFiles(t, filepath.Join(HostCgroupRoot, "system.slice"))
	writeCgroupFiles(t, filepath.Join(HostCgroupRoot, "machine.slice"))
	require.NoError(t, os.MkdirAll(filepath.Join(HostCgroupRoot, "init.scope"), 0755))
	require.NoError(t, os.MkdirAll(filepath.Join(HostCgroupRoot, "notaslice"), 0755))
	for name, content := range map[string]string{
		filepath.Join(HostCgroupRoot, "cpu.stat"): "usage_usec 5000\nuser_usec 3000\nsystem_usec 2000\n",
		filepath.Join(HostCgroupRoot, "io.stat"):  "7:0 rbytes=10 wbytes=20 rios=1 wios=2 dbytes=0 dios=0\n",
		filepath.Join(ProcRoot, "meminfo"):        "MemTotal:       1000 kB\nMemFree:         100 kB\nMemAvailable:    400 kB\n",
		filepath.Join(ProcRoot, "loadavg"):        "0.10 0.20 0.30 2/345 6789\n",
		CPUOnlineFile:                             "0-3,6\n",
	} {
		require.NoError(t, os.WriteFile(name, []byte(content), 0644))
	}

	s := m.snapshot(true)
	for name, want := range map[string]string{
		"opensvc_pg_cgroup_cpu_usage_usec":       "host,,=5000",
		"opensvc_pg_cgroup_cpu_cpus":             "host,,=5",
		"opensvc_pg_cgroup_memory_current_bytes": "host,,=614400",
		"opensvc_pg_cgroup_memory_max_bytes":     "host,,=1.024e+06",
		"opensvc_pg_cgroup_io_read_bytes":        "host,,=10",
		"opensvc_pg_cgroup_io_write_ios":         "host,,=2",
		"opensvc_pg_cgroup_tasks":                "host,,=345",
	} {
		assert.Contains(t, valuesOf(s.detail, name), want, name)
	}
	assert.ElementsMatch(t, []string{
		"opensvc,,=1",
		"object,root,a=1",
		"slice,,init.scope=1",
		"slice,,machine.slice=1",
		"slice,,system.slice=1",
	}, valuesOf(s.detail, "opensvc_pg_cgroup_exists"), "notaslice is not a slice, opensvc.slice is the opensvc scope")
	assert.Contains(t, seriesOf(s.detail, "opensvc_pg_cgroup_memory_current_bytes"), "slice,,machine.slice")

	// The hint walk reads none of it.
	m.snap = nil
	assert.Equal(t, 2, m.snapshot(false).cgroups)
}

// Without the cpu.stat of the root cgroup, the cpu usage of the host is read
// from /proc/stat, in USER_HZ, idle and iowait left out.
func TestProcStatUsageUsec(t *testing.T) {
	wasProc := ProcRoot
	ProcRoot = t.TempDir()
	t.Cleanup(func() { ProcRoot = wasProc })
	require.NoError(t, os.WriteFile(filepath.Join(ProcRoot, "stat"), []byte("cpu  10 1 5 1000 50 2 3 4 0 0\ncpu0 1 1 1 1 1 1 1 1 0 0\n"), 0644))
	usec, err := procStatUsageUsec()
	require.NoError(t, err)
	assert.Equal(t, float64(10+1+5+2+3+4)*1e4, usec)
}

// The cpus of a cgroup are its effective ones: an empty cpuset.cpus is the
// cpus of its parent, which cpuset.cpus.effective names, and no series is
// better than a zero where neither says.
func TestCPUCountIsTheEffectiveOne(t *testing.T) {
	m := withFakeCgroupTree(t, []string{"svc/a", "svc/b", "svc/c"}, []string{"svc/a", "svc/b", "svc/c"})
	for path, files := range map[string]map[string]string{
		"svc/a": {"cpuset.cpus": "\n", "cpuset.cpus.effective": "0-7\n"},
		"svc/b": {"cpuset.cpus": "0-1\n"},
		"svc/c": {"cpuset.cpus": "\n"},
	} {
		p, err := naming.ParsePath(path)
		require.NoError(t, err)
		for name, content := range files {
			require.NoError(t, os.WriteFile(filepath.Join(forgeCgroupPath(p), name), []byte(content), 0644))
		}
	}
	assert.ElementsMatch(t, []string{"object,root,a=8", "object,root,b=2"}, valuesOf(m.snapshot(true).detail, "opensvc_pg_cgroup_cpu_cpus"))
}

// A namespace with its configuration and no object yet has its slice
// reported: the configuration makes it, and may cap it.
func TestANamespaceWithItsConfigurationOnlyIsReported(t *testing.T) {
	m := withFakeCgroupTree(t, []string{"ns1/", "ns2/cfg/c"}, nil)
	writeCgroupFiles(t, forgeNamespaceCgroupPath("ns1"))
	assert.ElementsMatch(t, []string{"opensvc,,=1", "namespace,ns1,=1"}, valuesOf(m.snapshot(true).detail, "opensvc_pg_cgroup_exists"))
}

// valuesWithAllLabels returns the scope, namespace, path, subset and rid
// labels, joined by commas, and the value of the series named name in
// metrics, as "<labels>=<value>".
func valuesWithAllLabels(metrics []prometheus.Metric, name string) []string {
	l := make([]string, 0)
	for _, metric := range metrics {
		if !strings.Contains(metric.Desc().String(), `fqName: "`+name+`"`) {
			continue
		}
		var pb dto.Metric
		if err := metric.Write(&pb); err != nil {
			continue
		}
		values := make([]string, 0, len(pb.Label))
		for _, label := range []string{"scope", "namespace", "path", "subset", "rid"} {
			for _, lp := range pb.Label {
				if lp.GetName() == label {
					values = append(values, lp.GetValue())
				}
			}
		}
		l = append(l, fmt.Sprintf("%s=%g", strings.Join(values, ","), pb.GetGauge().GetValue()))
	}
	return l
}

// withUnified has the collectors read the node as holding the unified cgroup
// hierarchy, or not, whatever the node the tests run on holds.
func withUnified(t testing.TB, unified bool) {
	t.Helper()
	was := isUnified
	isUnified = func() bool { return unified }
	t.Cleanup(func() { isUnified = was })
}

// A node of the cgroup v1 hierarchy keeps its groups in a directory per
// controller, which the collectors do not read. It reports no pg series:
// neither a count of 0 groups on /metrics, nor anything on /metrics/pg,
// where a group existing and capped was said not to exist.
func TestACgroupV1NodeReportsNoPGSeries(t *testing.T) {
	m := withFakeCgroupTree(t, []string{"ns1/svc/s1"}, []string{"ns1/svc/s1"})

	gather := func(c prometheus.Collector) []string {
		reg := prometheus.NewRegistry()
		require.NoError(t, reg.Register(c))
		families, err := reg.Gather()
		require.NoError(t, err)
		names := make([]string, 0, len(families))
		for _, family := range families {
			names = append(names, family.GetName())
		}
		return names
	}

	assert.Contains(t, gather(hintCollector{m: m}), "opensvc_pg_cgroups", "the unified hierarchy is read")
	assert.Contains(t, gather(detailCollector{m: m}), "opensvc_pg_cgroup_exists", "the unified hierarchy is read")

	withUnified(t, false)
	m.snap = nil
	assert.Empty(t, gather(hintCollector{m: m}))
	assert.Empty(t, gather(detailCollector{m: m}))
}

// A device is stacked on when its holders directory, or the one of a
// partition of it, has entries. The files, the links and the directories of
// the kernel in the directory of the device are no partition.
func TestIsStackedLooksAtThePartitionsOnly(t *testing.T) {
	wasBlock := BlockRoot
	BlockRoot = t.TempDir()
	t.Cleanup(func() { BlockRoot = wasBlock })

	// a sysfs device directory: files, links, kernel directories, and
	// a partition, with holders or not
	device := func(dev string, partHolders ...string) {
		dir := filepath.Join(BlockRoot, dev)
		for _, d := range []string{"holders", "integrity", "mq/0", "power", "queue", "slaves", "trace", "sdx1/holders"} {
			require.NoError(t, os.MkdirAll(filepath.Join(dir, d), 0755))
		}
		for _, f := range []string{"size", "stat", "ro", "uevent", "sdx1/partition"} {
			require.NoError(t, os.WriteFile(filepath.Join(dir, f), []byte("1\n"), 0644))
		}
		require.NoError(t, os.Symlink(filepath.Join(dir, "queue"), filepath.Join(dir, "bdi")))
		for _, h := range partHolders {
			require.NoError(t, os.WriteFile(filepath.Join(dir, "sdx1/holders", h), nil, 0644))
		}
	}
	device("8:64", "dm-2")
	device("8:80")
	require.NoError(t, os.WriteFile(filepath.Join(BlockRoot, "8:80/holders/dm-3"), nil, 0644))
	device("8:96")

	e := &emitter{}
	assert.True(t, e.isStacked([]byte("8:64")), "a partition has a holder")
	assert.True(t, e.isStacked([]byte("8:80")), "the device has a holder")
	assert.False(t, e.isStacked([]byte("8:96")), "no holder")
	assert.False(t, e.isStacked([]byte("9:0")), "no such device")
}
