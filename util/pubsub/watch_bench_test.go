package pubsub

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// BenchmarkWatch is a watch of the bus of a daemon like the one of dev2n1:
// 685 subscriptions, and the 3 publications a second of an idle cluster,
// each taken by 7 subscribers, which read them at once.
func BenchmarkWatch(b *testing.B) {
	bus := NewBus("bench")
	// the watch is called by the benchmark, the bus goroutine idle
	bus.SetWatchInterval(time.Hour)
	bus.Start(context.Background())
	defer bus.Stop()
	families := []string{"imon", "omon", "nmon", "dns", "api", "scheduler", "istat"}
	for i := 0; i < 678; i++ {
		sub := bus.Sub(fmt.Sprintf("%s %d", families[i%len(families)], i))
		sub.AddFilter(&msgS{})
		sub.Start()
	}
	takers := make([]*Subscription, 7)
	for i := range takers {
		takers[i] = bus.Sub(fmt.Sprintf("taker %d", i))
		takers[i].AddFilter(&msgT{})
		takers[i].Start()
	}
	now := time.Now()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		for j := 0; j < 3; j++ {
			bus.Pub(&msgT{v: j})
			for _, sub := range takers {
				<-sub.C
			}
		}
		b.StartTimer()
		bus.watch(now)
	}
}
