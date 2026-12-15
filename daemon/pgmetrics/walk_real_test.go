package pgmetrics

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/common/expfmt"
	"github.com/stretchr/testify/assert"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
)

// realTree makes a tree of the size of a dev cluster node: 136 objects, 36
// of them with a cgroup, whose files are copies of the ones of a cgroup of a
// host (testdata/cgroup), 3 namespaces and 4 other slices.
func realTree(tb testing.TB) *Manager {
	fixture := filepath.Join("testdata", "cgroup")
	paths := make([]string, 0, 136)
	for i := range 136 {
		paths = append(paths, fmt.Sprintf("ns%d/svc/o%d", i%3, i))
	}
	m := withFakeCgroupTree(tb, paths, nil)
	fill := func(dir string) {
		require.NoError(tb, os.MkdirAll(dir, 0755))
		entries, err := os.ReadDir(fixture)
		require.NoError(tb, err)
		for _, entry := range entries {
			b, err := os.ReadFile(filepath.Join(fixture, entry.Name()))
			require.NoError(tb, err)
			require.NoError(tb, os.WriteFile(filepath.Join(dir, entry.Name()), b, 0644))
		}
	}
	fill(CgroupRoot)
	for _, ps := range paths[:36] {
		p, err := naming.ParsePath(ps)
		require.NoError(tb, err)
		fill(forgeCgroupPath(p))
	}
	for i := range 3 {
		fill(forgeNamespaceCgroupPath(fmt.Sprintf("ns%d", i)))
	}
	for _, name := range []string{"system.slice", "user.slice", "machine.slice", "init.scope"} {
		fill(filepath.Join(HostCgroupRoot, name))
	}
	return m
}

func BenchmarkRealWalkFull(b *testing.B) {
	m := realTree(b)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		m.walk(true)
	}
}

func BenchmarkRealWalkHint(b *testing.B) {
	m := realTree(b)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		m.walk(false)
	}
}

// BenchmarkRealScrape is the walk and the gather of its series, as a
// scrape of /metrics/pg pays them, without the encoding.
func BenchmarkRealScrape(b *testing.B) {
	m := realTree(b)
	reg := prometheus.NewRegistry()
	reg.MustRegister(detailCollector{m: m})
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		m.snap = nil
		mfs, err := reg.Gather()
		if err != nil || len(mfs) == 0 {
			b.Fatal(err)
		}
	}
}

// TestConcurrentScrapesShareASnapshot gathers the same snapshot from many
// goroutines: its series share their label pairs.
func TestConcurrentScrapesShareASnapshot(t *testing.T) {
	m := realTree(t)
	was := minInterval
	minInterval = time.Hour
	defer func() { minInterval = was }()
	reg := prometheus.NewPedanticRegistry()
	reg.MustRegister(detailCollector{m: m})
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 5 {
				mfs, err := reg.Gather()
				assert.NoError(t, err)
				for _, mf := range mfs {
					_, _ = expfmt.MetricFamilyToText(io.Discard, mf)
				}
			}
		}()
	}
	wg.Wait()
}
