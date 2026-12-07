package daemonapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/errcontext"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/pubsub"
)

// shutdownFixture is a daemon api asked a shutdown, with fake instance
// monitors answering its requests as answer says, and recording the reverts.
type shutdownFixture struct {
	t     *testing.T
	bus   *pubsub.Bus
	api   *DaemonAPI
	paths []naming.Path

	mu       sync.Mutex
	asked    []naming.Path
	askedID  map[naming.Path]uuid.UUID
	reverted map[naming.Path]uuid.UUID
}

// shutdownAnswer is what a fake instance monitor does with the n-th shutdown
// asked, c being the request: answer the error returned, or not answer at
// all when it returns false.
type shutdownAnswer func(f *shutdownFixture, n int, c *msgbus.SetInstanceMonitor) (error, bool)

const shutdownTestNode = "node1"

func newShutdownFixture(t *testing.T, paths []naming.Path, withConfig bool, answer shutdownAnswer) *shutdownFixture {
	t.Helper()
	f := &shutdownFixture{t: t, paths: paths, askedID: make(map[naming.Path]uuid.UUID), reverted: make(map[naming.Path]uuid.UUID)}
	f.bus = pubsub.NewBus(t.Name())
	ctx, cancel := context.WithCancel(context.Background())
	f.bus.Start(ctx)
	t.Cleanup(func() {
		cancel()
		f.bus.Wait()
	})
	for _, p := range paths {
		if withConfig {
			instance.ConfigData.Set(p, shutdownTestNode, &instance.Config{ActorConfig: &instance.ActorConfig{}})
		}
		instance.MonitorData.Set(p, shutdownTestNode, &instance.Monitor{
			State:       instance.MonitorStateIdle,
			LocalExpect: instance.MonitorLocalExpectStarted,
		})
		t.Cleanup(func() {
			instance.ConfigData.Unset(p, shutdownTestNode)
			instance.MonitorData.Unset(p, shutdownTestNode)
		})
	}
	sub := f.bus.Sub(t.Name())
	sub.AddFilter(&msgbus.SetInstanceMonitor{})
	sub.Start()
	t.Cleanup(func() { _ = sub.Stop() })
	go func() {
		for i := range sub.C {
			c, ok := i.(*msgbus.SetInstanceMonitor)
			if !ok {
				continue
			}
			var (
				err     error
				answers = true
			)
			f.mu.Lock()
			switch {
			case c.Value.LocalExpect != nil && *c.Value.LocalExpect == instance.MonitorLocalExpectShutdown:
				f.asked = append(f.asked, c.Path)
				f.askedID[c.Path] = c.Value.CandidateOrchestrationID
				n := len(f.asked)
				f.mu.Unlock()
				err, answers = answer(f, n, c)
			case c.Value.LocalExpect != nil:
				f.mu.Unlock()
				f.t.Errorf("%s is set the local expect %s: a revert sets none, the instance monitor gives back its own", c.Path, *c.Value.LocalExpect)
			default:
				f.reverted[c.Path] = c.Value.RevertShutdownID
				f.mu.Unlock()
			}
			if v, ok := c.Err.(errcontext.ErrCloseSender); ok && answers {
				v.Send(err)
				v.Close()
			}
		}
	}()
	f.api = &DaemonAPI{Bus: f.bus, localhost: shutdownTestNode, LabelLocalhost: pubsub.Label{"node", shutdownTestNode}}
	return f
}

// shutdown asks the daemon shutdown and returns the http code answered.
func (f *shutdownFixture) shutdown() int {
	f.t.Helper()
	rec := httptest.NewRecorder()
	eCtx := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/", nil), rec)
	eCtx.Set("logger", plog.NewDefaultLogger())
	require.NoError(f.t, f.api.localPostDaemonShutdown(eCtx, api.PostDaemonShutdownParams{}))
	return rec.Code
}

// requireReverted waits for every path to be reverted, and checks each was
// asked to undo the shutdown it was asked, and no other.
func (f *shutdownFixture) requireReverted() {
	f.t.Helper()
	require.Eventually(f.t, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.reverted) == len(f.paths)
	}, 3*time.Second, 10*time.Millisecond, "every instance asked is reverted")
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.paths {
		assert.NotEqual(f.t, uuid.Nil, f.reverted[p], "%s is asked to undo a shutdown", p)
		assert.Equal(f.t, f.askedID[p], f.reverted[p], "%s is asked to undo the shutdown it was asked", p)
	}
}

func shutdownTestPaths() []naming.Path {
	return []naming.Path{
		{Namespace: "ns1", Kind: naming.KindSvc, Name: "shutdown1"},
		{Namespace: "ns1", Kind: naming.KindSvc, Name: "shutdown2"},
	}
}

// A daemon shutdown refused by an instance reverts the instances asked,
// the one that took the local expect shutdown before it though its monitor
// published is still the one from before the request: the instance monitor
// answers a request when it reads it, and publishes what the request
// changed with its next delayed update. Read from the monitor published,
// the instance was taken for one not expecting a shutdown, and went on
// shutting down under a daemon going on. Each is asked to undo this
// shutdown, its instance monitor giving back the local expect it left.
func TestARefusedDaemonShutdownRevertsAnInstanceWhoseShutdownIsNotPublishedYet(t *testing.T) {
	f := newShutdownFixture(t, shutdownTestPaths(), true, func(_ *shutdownFixture, n int, _ *msgbus.SetInstanceMonitor) (error, bool) {
		if n == 1 {
			return nil, true
		}
		return errors.New("refused"), true
	})
	require.Equal(t, http.StatusInternalServerError, f.shutdown())
	f.requireReverted()
}

// An instance whose shutdown was not answered in time is reverted too: the
// ask stays queued, and the instance monitor may take the shutdown after,
// the revert queued behind it undoing it. One that never took it has no
// shutdown to undo, and keeps what it has.
func TestADaemonShutdownRevertsAnInstanceWhoseAskTimedOut(t *testing.T) {
	f := newShutdownFixture(t, shutdownTestPaths(), true, func(_ *shutdownFixture, n int, _ *msgbus.SetInstanceMonitor) (error, bool) {
		return nil, n == 1
	})
	require.Equal(t, http.StatusInternalServerError, f.shutdown())
	f.requireReverted()
}

// A shutdown failed state published before the instance monitor took this
// shutdown, as the one of a former shutdown still queued, is no failure of
// this one: the updates counted are the ones carrying the id of this
// shutdown, which the monitor takes as it accepts it.
func TestADaemonShutdownIgnoresTheUpdatesOfAFormerShutdown(t *testing.T) {
	paths := shutdownTestPaths()[:1]
	f := newShutdownFixture(t, paths, true, func(f *shutdownFixture, _ int, c *msgbus.SetInstanceMonitor) (error, bool) {
		go func() {
			for _, v := range []instance.Monitor{
				{State: instance.MonitorStateShutdownFailure, LocalExpect: instance.MonitorLocalExpectShutdown, OrchestrationID: uuid.New()},
				{State: instance.MonitorStateShutdownSuccess, LocalExpect: instance.MonitorLocalExpectShutdown, OrchestrationID: c.Value.CandidateOrchestrationID},
			} {
				f.bus.Pub(&msgbus.InstanceMonitorUpdated{Path: c.Path, Node: shutdownTestNode, Value: v}, pubsub.Label{"node", shutdownTestNode})
			}
		}()
		return nil, true
	})
	require.Equal(t, http.StatusOK, f.shutdown(), "the shutdown failed state of a former shutdown is not counted")
	f.mu.Lock()
	defer f.mu.Unlock()
	assert.Empty(t, f.reverted)
}

// An instance whose configuration is not known, as one being deleted, is
// asked to shut down like the others, rather than the shutdown failing on a
// nil configuration.
func TestADaemonShutdownAsksAnInstanceOfNoConfiguration(t *testing.T) {
	paths := shutdownTestPaths()[:1]
	f := newShutdownFixture(t, paths, false, func(_ *shutdownFixture, _ int, _ *msgbus.SetInstanceMonitor) (error, bool) {
		return errors.New("refused"), true
	})
	require.NotPanics(t, func() { f.shutdown() })
	f.mu.Lock()
	defer f.mu.Unlock()
	assert.Equal(t, paths, f.asked)
}
