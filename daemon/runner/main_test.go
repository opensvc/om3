package runner

import (
	"bytes"
	"context"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/priority"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/pubsub"
)

// syncBuffer is a log destination the runner and the test goroutines write
// and read concurrently.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (t *syncBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.b.Write(p)
}

func (t *syncBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.b.String()
}

// TestTheActionsHeldBackByMaxRunningAreLogged verifies the runner says which
// action waits for a slot, and how long it waited, which is the only trace
// of max_parallel holding actions back.
func TestTheActionsHeldBackByMaxRunningAreLogged(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	bus := pubsub.NewBus(t.Name())
	ctx = pubsub.ContextWithBus(ctx, bus)
	bus.Start(ctx)

	var logs syncBuffer
	r := New(pubsub.WithQueueSize(100))
	r.log = plog.NewLogger(zerolog.New(&logs))
	r.SetMaxRunning(1)
	r.SetInterval(10 * time.Millisecond)
	require.NoError(t, r.Start(ctx))
	defer func() { _ = r.Stop() }()

	release := make(chan struct{})
	started := make(chan struct{})
	firstDone := make(chan error)
	go func() {
		firstDone <- r.Run(priority.T(10), "svc1: starting", func() error {
			close(started)
			<-release
			return nil
		})
	}()
	<-started
	assert.NotContains(t, logs.String(), "svc1: starting: queued", "a free slot holds nothing back")

	secondDone := make(chan error)
	go func() {
		secondDone <- r.Run(priority.T(10), "svc2: starting", func() error { return nil })
	}()
	require.Eventually(t, func() bool {
		return strings.Contains(logs.String(), "svc2: starting: queued behind 1 running (max 1), 1 waiting")
	}, time.Second, 10*time.Millisecond, logs.String())

	close(release)
	require.NoError(t, <-firstDone)
	require.NoError(t, <-secondDone)
	assert.Regexp(t, `svc2: starting: runs after waiting [0-9.]+m?s \(1 running, 0 waiting\)`, logs.String())
}

// TestItemBefore pins the order of the queue: the more urgent priority
// first, then the arrival order.
func TestItemBefore(t *testing.T) {
	for _, c := range []struct {
		name string
		a, b Item
		want bool
	}{
		{"more urgent first", Item{priority: 10, seq: 2}, Item{priority: 50, seq: 1}, true},
		{"less urgent after", Item{priority: 50, seq: 1}, Item{priority: 10, seq: 2}, false},
		{"equal priority, first queued first", Item{priority: 50, seq: 1}, Item{priority: 50, seq: 2}, true},
		{"equal priority, last queued after", Item{priority: 50, seq: 2}, Item{priority: 50, seq: 1}, false},
	} {
		assert.Equal(t, c.want, c.a.Before(c.b), c.name)
	}
}

// startBlockedRunner starts a runner of one slot, held by an action until the
// function returned is called.
func startBlockedRunner(t *testing.T) (*T, func()) {
	t.Helper()
	return startBlockedRunnerLoggingTo(t, &syncBuffer{})
}

func startBlockedRunnerLoggingTo(t *testing.T, logs *syncBuffer) (*T, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	bus := pubsub.NewBus(t.Name())
	ctx = pubsub.ContextWithBus(ctx, bus)
	bus.Start(ctx)

	r := New(pubsub.WithQueueSize(100))
	r.log = plog.NewLogger(zerolog.New(logs))
	r.SetMaxRunning(1)
	r.SetInterval(10 * time.Millisecond)
	require.NoError(t, r.Start(ctx))
	t.Cleanup(func() { _ = r.Stop() })

	release := make(chan struct{})
	started := make(chan struct{})
	go func() {
		_ = r.Run(priority.T(50), "blocker", func() error {
			close(started)
			<-release
			return nil
		})
	}()
	<-started
	return r, func() { close(release) }
}

// queueRecorded queues one action per label at its priority, each recording
// its label as it runs, and returns the function waiting for all of them and
// returning the order they ran in.
func queueRecorded(r *T, labels []string, prios []priority.T) func() []string {
	var (
		mu    sync.Mutex
		order []string
		wg    sync.WaitGroup
	)
	for i, label := range labels {
		wg.Add(1)
		r.Enqueue(prios[i], label, nil, func() error {
			mu.Lock()
			order = append(order, label)
			mu.Unlock()
			wg.Done()
			return nil
		})
	}
	return func() []string {
		wg.Wait()
		mu.Lock()
		defer mu.Unlock()
		return append([]string{}, order...)
	}
}

// Actions of equal priority run in the order they were queued: the heap of the
// queue kept no arrival order between them, and ran the last queued first, as
// provisions queued after preflights running before them.
func TestActionsOfEqualPriorityRunInArrivalOrder(t *testing.T) {
	r, release := startBlockedRunner(t)
	labels := []string{"a", "b", "c", "d", "e"}
	wait := queueRecorded(r, labels, []priority.T{50, 50, 50, 50, 50})
	release()
	assert.Equal(t, labels, wait())
}

// A more urgent action runs before the ones queued before it, the others in
// their arrival order.
func TestAMoreUrgentPriorityRunsFirst(t *testing.T) {
	r, release := startBlockedRunner(t)
	wait := queueRecorded(r, []string{"a", "b", "c", "d"}, []priority.T{50, 50, 10, 50})
	release()
	assert.Equal(t, []string{"c", "a", "b", "d"}, wait())
}

// SetMaxRunning is safe while the runner runs, and takes effect: raising the
// max running starts the actions waiting, the one running not ended.
func TestSetMaxRunningWhileRunning(t *testing.T) {
	r, release := startBlockedRunner(t)
	defer release()

	started := make(chan string, 2)
	hold := make(chan struct{})
	defer close(hold)
	for _, label := range []string{"a", "b"} {
		r.Enqueue(priority.T(50), label, nil, func() error {
			started <- label
			<-hold
			return nil
		})
	}
	select {
	case l := <-started:
		t.Fatalf("%s started with the only slot held", l)
	case <-time.After(50 * time.Millisecond):
	}

	r.SetMaxRunning(3)
	var got []string
	for range 2 {
		select {
		case l := <-started:
			got = append(got, l)
		case <-time.After(2 * time.Second):
			t.Fatalf("the actions waiting did not start, started: %v", got)
		}
	}
	assert.Equal(t, []string{"a", "b"}, got, "in arrival order")
}

// A max running beyond 32 bits is clamped, not wrapped: 4294967296 wrapped to
// 0, and the runner started no action.
func TestClampMaxRunning(t *testing.T) {
	for _, c := range []struct {
		n    int
		want int32
	}{
		{10, 10},
		{math.MaxInt32, math.MaxInt32},
		{math.MaxInt32 + 1, math.MaxInt32},
		{4294967296, math.MaxInt32},
	} {
		assert.Equal(t, c.want, clampMaxRunning(c.n), "%d", c.n)
	}
	r := New(pubsub.WithQueueSize(10))
	r.SetMaxRunning(4294967296)
	assert.Equal(t, int32(math.MaxInt32), r.maxRunning.Load(), "SetMaxRunning clamps")
}

// An action of a negative priority runs with every slot held, and holds none:
// the starts waiting for their dns record held them all, the start of the
// nameserver they were waiting for queued behind them.
func TestANegativePriorityNeedsNoSlot(t *testing.T) {
	var logs syncBuffer
	r, release := startBlockedRunnerLoggingTo(t, &logs)

	dnsUp := make(chan struct{})
	hold := make(chan struct{})
	dnsDone := make(chan error, 1)
	go func() {
		dnsDone <- r.Run(priority.T(-1), "dns: starting", func() error {
			close(dnsUp)
			<-hold
			return nil
		})
	}()
	select {
	case <-dnsUp:
	case <-time.After(2 * time.Second):
		t.Fatal("the action of a negative priority waits for a slot")
	}
	assert.Contains(t, logs.String(), "dns: starting: runs above the max running actions, its priority -1 being negative (1 running, max 1)")
	assert.NotContains(t, logs.String(), "queued")

	// 0 is the first of the queue, and waits.
	wait := queueRecorded(r, []string{"a", "b"}, []priority.T{50, 0})
	time.Sleep(50 * time.Millisecond)
	assert.Equal(t, int32(1), r.running.Load(), "the action of a negative priority is not counted")

	// The slot released serves the queue, the negative one still running.
	release()
	assert.Equal(t, []string{"b", "a"}, wait())

	close(hold)
	require.NoError(t, <-dnsDone)
	require.Eventually(t, func() bool { return r.running.Load() == 0 }, time.Second, 5*time.Millisecond)
}
