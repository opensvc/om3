package ipampeers

import (
	"fmt"
	"testing"

	"github.com/rs/zerolog"

	"github.com/opensvc/om3/v3/core/instance"
)

// BenchmarkReconcile is the reconcile of every minute on a cluster like
// dev2: 4 networks every node draws from, 2 peers reporting 180 instances
// each, 8 of which hold an address, nothing to change.
func BenchmarkReconcile(b *testing.B) {
	m := newTestManager(b, 4)
	zerolog.SetGlobalLevel(zerolog.WarnLevel)
	for n, nodename := range []string{"n2", "n3"} {
		for i := 0; i < 180; i++ {
			st := statusWithAddrs()
			if i < 8 {
				st = statusWithAddrs(fmt.Sprintf("10.%d.%d.%d", i%4, n+2, i+1))
			}
			instance.StatusData.Set(testPath(i), nodename, st)
		}
	}
	for i := 0; i < 180; i++ {
		instance.StatusData.Set(testPath(i), "n1", statusWithAddrs())
	}
	m.reconcile()
	if n := len(recorded(b, m)); n != 16 {
		b.Fatalf("%d records, expected 16", n)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m.reconcile()
	}
}

// BenchmarkStatusEvent is the status of an instance of a peer updated with
// the addresses it held already, as its periodic status refresh does.
func BenchmarkStatusEvent(b *testing.B) {
	m := newTestManager(b, 4)
	zerolog.SetGlobalLevel(zerolog.WarnLevel)
	for i := 0; i < 8; i++ {
		instance.StatusData.Set(testPath(i), "n2", statusWithAddrs(fmt.Sprintf("10.%d.2.%d", i%4, i+1)))
	}
	m.reconcile()
	st := statusWithAddrs("10.0.2.1")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m.setRecords("n2", testPath(0), *st)
	}
}
