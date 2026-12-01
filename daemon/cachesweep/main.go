// Package cachesweep removes, once a day, what the om processes of the
// sessions left behind, killed, crashed or exiting without purging it: the
// session cache directories and the lock files of their cache files. The
// sweep itself is sessioncache.Sweep.
//
// Its logs are audited by "om daemon audit cachesweep".
package cachesweep

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/opensvc/om3/v3/daemon/daemonctx"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/pubsub"
	"github.com/opensvc/om3/v3/util/sessioncache"
)

type (
	// Manager runs the sweep of the session caches.
	Manager struct {
		ctx    context.Context
		cancel context.CancelFunc
		log    *plog.Logger
		wg     sync.WaitGroup
	}
)

// auditName is the name "om daemon audit" selects the logs of the sweep with.
const auditName = "cachesweep"

var (
	// MaxAge is how long a session cache, or a lock file of its cache files,
	// no process changed is kept: well over the duration of any command.
	MaxAge = 24 * time.Hour

	// sweepInterval is the pace of the sweeps.
	sweepInterval = 24 * time.Hour

	// startDelay is the delay of the first sweep after the start, out of
	// the busy startup of the daemon.
	startDelay = time.Minute

	// sweepFunc is the sweep, replaced by the tests.
	sweepFunc = sessioncache.Sweep
)

// New returns the manager of the sweep of the session caches.
func New() *Manager {
	return &Manager{
		log: plog.NewDefaultLogger().Attr("pkg", "daemon/cachesweep").WithPrefix("daemon: cachesweep: "),
	}
}

// Start sweeps the session caches startDelay after the start, then every
// sweepInterval, its logs sent to the audit sessions selecting them.
func (t *Manager) Start(ctx context.Context) error {
	if t.ctx != nil {
		return fmt.Errorf("cachesweep already started")
	}
	t.ctx, t.cancel = context.WithCancel(ctx)
	sub := pubsub.SubFromContext(t.ctx, "daemon.cachesweep")
	sub.AddFilter(&msgbus.AuditStart{})
	sub.AddFilter(&msgbus.AuditStop{})
	sub.Start()
	// A session begun before the subscription sent its AuditStart to no
	// sweep.
	t.attachActiveAuditIfAny()
	t.wg.Add(1)
	go func() {
		defer t.wg.Done()
		defer func() { _ = sub.Stop() }()
		timer := time.NewTimer(startDelay)
		defer timer.Stop()
		// done tells the end of the sweep running, nil when none runs.
		var done chan struct{}
		for {
			select {
			case <-t.ctx.Done():
				return
			case ev := <-sub.C:
				switch c := ev.(type) {
				case *msgbus.AuditStart:
					t.log.HandleAuditStart(c.Q, c.Subsystems, auditName)
				case *msgbus.AuditStop:
					t.log.HandleAuditStop(c.Q, c.Subsystems, auditName)
				}
			case <-done:
				done = nil
			case <-timer.C:
				timer.Reset(sweepInterval)
				if done != nil {
					t.log.Warnf("skip a sweep: the previous one is still running")
					continue
				}
				// The sweep runs out of the loop: a sweep of many
				// leftovers does not delay the audit sessions.
				done = make(chan struct{})
				t.wg.Add(1)
				go func(done chan struct{}) {
					defer t.wg.Done()
					defer close(done)
					t.sweep()
				}(done)
			}
		}
	}()
	return nil
}

// Stop stops the sweeps, waiting for the one running.
func (t *Manager) Stop() error {
	if t.cancel != nil {
		t.cancel()
	}
	t.wg.Wait()
	return nil
}

// attachActiveAuditIfAny sends the logs to the audit session running, if it
// selects the sweep.
func (t *Manager) attachActiveAuditIfAny() {
	reg := daemonctx.AuditRegistry(t.ctx)
	if reg == nil {
		return
	}
	if sess, ok := reg.Snapshot(); ok {
		t.log.HandleAuditStart(sess.Q, sess.Subsystems, auditName)
	}
}

func (t *Manager) sweep() {
	removed, err := sweepFunc(MaxAge, t.log)
	if err != nil {
		t.log.Warnf("sweep: %s", err)
	}
	t.log.Debugf("removed %d stale session cache directories and lock files", removed)
}
