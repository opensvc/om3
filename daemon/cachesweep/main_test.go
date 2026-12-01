package cachesweep

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/daemon/daemonctx"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/auditstate"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/pubsub"
)

// testContext returns a context with a bus started, as the one of the daemon,
// and the bus.
func testContext(t *testing.T) (context.Context, *pubsub.Bus) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	bus := pubsub.NewBus(t.Name())
	ctx = pubsub.ContextWithBus(ctx, bus)
	bus.Start(ctx)
	return ctx, bus
}

// setDurations sets the delays of the sweeps for the test, and the sweep run,
// restored at its end.
func setDurations(t *testing.T, delay, interval time.Duration, fn func(time.Duration, *plog.Logger) (int, error)) {
	t.Helper()
	origDelay, origInterval, origSweep := startDelay, sweepInterval, sweepFunc
	t.Cleanup(func() { startDelay, sweepInterval, sweepFunc = origDelay, origInterval, origSweep })
	startDelay, sweepInterval, sweepFunc = delay, interval, fn
}

// The first sweep runs startDelay after the start, the next ones every
// sweepInterval, with MaxAge, and none once stopped.
func TestManagerSweeps(t *testing.T) {
	ctx, _ := testContext(t)
	var calls atomic.Int32
	var first atomic.Int64
	var age atomic.Int64
	started := time.Now()
	setDurations(t, 50*time.Millisecond, 20*time.Millisecond, func(maxAge time.Duration, _ *plog.Logger) (int, error) {
		if calls.Add(1) == 1 {
			first.Store(int64(time.Since(started)))
		}
		age.Store(int64(maxAge))
		return 0, nil
	})

	m := New()
	require.NoError(t, m.Start(ctx))
	assert.Eventually(t, func() bool { return calls.Load() >= 3 }, 2*time.Second, 5*time.Millisecond)
	require.NoError(t, m.Stop())

	assert.GreaterOrEqual(t, time.Duration(first.Load()), startDelay, "the first sweep after startDelay")
	assert.Equal(t, 24*time.Hour, time.Duration(age.Load()), "the sweep of what is older than 24h")
	n := calls.Load()
	time.Sleep(5 * sweepInterval)
	assert.Equal(t, n, calls.Load(), "no sweep once stopped")
}

// The sweep runs once a day, the first one a minute after the start.
func TestManagerDefaults(t *testing.T) {
	assert.Equal(t, time.Minute, startDelay)
	assert.Equal(t, 24*time.Hour, sweepInterval)
	assert.Equal(t, 24*time.Hour, MaxAge)
}

// waitAudited waits for a log message containing s on the audit queue q.
func waitAudited(t *testing.T, q chan plog.LogMessage, s string) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case msg := <-q:
			if strings.Contains(msg.Message, s) {
				return
			}
		case <-deadline:
			t.Fatalf("no audited log %q", s)
		}
	}
}

// An audit session selecting cachesweep receives the logs of the sweeps, the
// result at debug level, until it stops.
func TestAuditCachesweep(t *testing.T) {
	ctx, bus := testContext(t)
	setDurations(t, 20*time.Millisecond, 20*time.Millisecond, func(_ time.Duration, log *plog.Logger) (int, error) {
		log.Debugf("swept a session cache")
		return 1, nil
	})
	m := New()
	require.NoError(t, m.Start(ctx))
	defer func() { _ = m.Stop() }()

	q := make(chan plog.LogMessage, 100)
	bus.Pub(&msgbus.AuditStart{Q: q, Subsystems: []string{"cachesweep"}})
	waitAudited(t, q, "swept a session cache")
	waitAudited(t, q, "removed 1 stale session cache directories and lock files")

	bus.Pub(&msgbus.AuditStop{Q: q, Subsystems: []string{"cachesweep"}})
	assert.Eventually(t, func() bool { return m.log.Q() == nil }, 2*time.Second, 5*time.Millisecond, "detached")
}

// An audit session selecting another subsystem does not receive the logs of
// the sweeps.
func TestAuditOtherSubsystem(t *testing.T) {
	ctx, bus := testContext(t)
	setDurations(t, time.Hour, time.Hour, sweepFunc)
	m := New()
	require.NoError(t, m.Start(ctx))
	defer func() { _ = m.Stop() }()

	q := make(chan plog.LogMessage, 100)
	bus.Pub(&msgbus.AuditStart{Q: q, Subsystems: []string{"scheduler"}})
	time.Sleep(100 * time.Millisecond)
	assert.Nil(t, m.log.Q(), "not attached")
}

// An audit session begun before the start of the sweep is attached from the
// registry: its AuditStart went to no sweep.
func TestAuditBegunBeforeTheStart(t *testing.T) {
	ctx, _ := testContext(t)
	reg := &auditstate.Registry{}
	ctx = daemonctx.WithAuditRegistry(ctx, reg)
	q := make(chan plog.LogMessage, 100)
	_, err := reg.Begin(context.Background(), q, []string{"cachesweep"}, make(chan struct{}), "root", false, nil)
	require.NoError(t, err)

	setDurations(t, time.Hour, time.Hour, sweepFunc)
	m := New()
	require.NoError(t, m.Start(ctx))
	defer func() { _ = m.Stop() }()
	assert.Equal(t, q, m.log.Q(), "attached at the start")
}

// A sweep running does not hold the audit sessions: one beginning meanwhile
// is attached at once, and gets the logs of the sweep. Stop waits for the
// sweep.
func TestAuditDuringASweep(t *testing.T) {
	ctx, bus := testContext(t)
	running := make(chan struct{})
	release := make(chan struct{})
	setDurations(t, 10*time.Millisecond, time.Hour, func(_ time.Duration, log *plog.Logger) (int, error) {
		close(running)
		<-release
		log.Debugf("swept after the audit began")
		return 0, nil
	})
	m := New()
	require.NoError(t, m.Start(ctx))

	<-running
	q := make(chan plog.LogMessage, 100)
	bus.Pub(&msgbus.AuditStart{Q: q, Subsystems: []string{"cachesweep"}})
	assert.Eventually(t, func() bool { return m.log.Q() == q }, 2*time.Second, 5*time.Millisecond,
		"attached while the sweep runs")

	stopped := make(chan struct{})
	go func() {
		_ = m.Stop()
		close(stopped)
	}()
	select {
	case <-stopped:
		t.Fatal("Stop returned before the end of the sweep")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	waitAudited(t, q, "swept after the audit began")
	<-stopped
}

// A sweep due while the previous one still runs is skipped, not run beside
// it.
func TestNoSweepBesideTheOneRunning(t *testing.T) {
	ctx, _ := testContext(t)
	var running, calls atomic.Int32
	release := make(chan struct{})
	setDurations(t, 10*time.Millisecond, 10*time.Millisecond, func(time.Duration, *plog.Logger) (int, error) {
		calls.Add(1)
		if running.Add(1) > 1 {
			t.Error("two sweeps at once")
		}
		defer running.Add(-1)
		<-release
		return 0, nil
	})
	m := New()
	require.NoError(t, m.Start(ctx))
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, int32(1), calls.Load(), "the sweeps due meanwhile skipped")
	close(release)
	assert.Eventually(t, func() bool { return calls.Load() >= 2 }, 2*time.Second, 5*time.Millisecond, "sweeping again once done")
	require.NoError(t, m.Stop())
}
