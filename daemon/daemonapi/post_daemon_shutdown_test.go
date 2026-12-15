package daemonapi

import (
	"context"
	"errors"
	"fmt"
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
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/daemon/daemondata"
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

	// nodeStates are the node monitor states announced, and stops the
	// count of daemon stops asked.
	nodeStates []node.MonitorState
	stops      int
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
	// A shutdown that succeeded is one of the daemon of this test: the
	// next test has its own.
	t.Cleanup(func() { daemonShutdowns.succeeded = false })
	sub := f.bus.Sub(t.Name())
	sub.AddFilter(&msgbus.SetInstanceMonitor{})
	sub.AddFilter(&msgbus.SetNodeMonitor{})
	sub.AddFilter(&msgbus.DaemonCtl{})
	sub.Start()
	t.Cleanup(func() { _ = sub.Stop() })
	go func() {
		for i := range sub.C {
			switch m := i.(type) {
			case *msgbus.SetNodeMonitor:
				f.mu.Lock()
				f.nodeStates = append(f.nodeStates, *m.Value.State)
				f.mu.Unlock()
			case *msgbus.DaemonCtl:
				f.mu.Lock()
				f.stops++
				f.mu.Unlock()
			}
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
	return f.shutdownWithin(context.Background(), "").Code
}

// shutdownWithin asks the daemon shutdown with the duration, none when
// empty, as a requester gone when ctx is done, and returns what is answered.
func (f *shutdownFixture) shutdownWithin(ctx context.Context, duration string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	eCtx := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/", nil).WithContext(ctx), rec)
	eCtx.Set("logger", plog.NewDefaultLogger())
	params := api.PostDaemonShutdownParams{}
	if duration != "" {
		params.Duration = &duration
	}
	assert.NoError(f.t, f.api.localPostDaemonShutdown(eCtx, params))
	return rec
}

// publish has the fake instance monitor asked c publish the state, as the
// one of the shutdown c asks.
func (f *shutdownFixture) publish(c *msgbus.SetInstanceMonitor, state instance.MonitorState) {
	v := instance.Monitor{State: state, LocalExpect: instance.MonitorLocalExpectShutdown, OrchestrationID: c.Value.CandidateOrchestrationID}
	instance.MonitorData.Set(c.Path, shutdownTestNode, &v)
	f.bus.Pub(&msgbus.InstanceMonitorUpdated{Path: c.Path, Node: shutdownTestNode, Value: v}, pubsub.Label{"node", shutdownTestNode})
}

// seen returns the count of shutdowns asked to the instances, the node
// states announced, the count of daemon stops asked and of reverts.
func (f *shutdownFixture) seen() (int, []node.MonitorState, int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.asked), append([]node.MonitorState{}, f.nodeStates...), f.stops, len(f.reverted)
}

// seenStopped returns what seen returns, once the daemon stop the shutdown
// asked is read. The handler publishes the stop before it answers, but the
// fixture reads the bus in a goroutine of its own, which may not have read
// it yet when the answer is received: read at once, the count of stops was
// 0 on a slow runner. The events are read in the order published, so the
// node states announced before the stop are read by then too.
func (f *shutdownFixture) seenStopped() (int, []node.MonitorState, int, int) {
	f.t.Helper()
	require.Eventually(f.t, func() bool {
		_, _, stops, _ := f.seen()
		return stops > 0
	}, 3*time.Second, 10*time.Millisecond, "the daemon is asked to stop")
	return f.seen()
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

// An instance whose shutdown is not answered is waited for, the ask staying
// queued, and reverted too when the shutdown times out: the instance monitor
// may take the shutdown after, the revert queued behind it undoing it. One
// that never took it has no shutdown to undo, and keeps what it has.
func TestADaemonShutdownRevertsAnInstanceWhoseAskTimedOut(t *testing.T) {
	f := newShutdownFixture(t, shutdownTestPaths(), true, func(_ *shutdownFixture, n int, _ *msgbus.SetInstanceMonitor) (error, bool) {
		return nil, n == 1
	})
	require.Equal(t, http.StatusInternalServerError, f.shutdownWithin(context.Background(), "1200ms").Code)
	f.requireReverted()
}

// An instance whose monitor does not answer the ask in time is not one
// refusing the shutdown: a monitor running an action reads no request until
// the action ends, and takes the ask then. It is waited for like the
// others, where the shutdown failed on it after a second, and where, its
// state the one of its action, it was not asked at all.
func TestADaemonShutdownWaitsForAnInstanceAnsweringLate(t *testing.T) {
	paths := shutdownTestPaths()
	f := newShutdownFixture(t, paths, true, func(f *shutdownFixture, n int, c *msgbus.SetInstanceMonitor) (error, bool) {
		if n == 1 {
			go func() {
				// Longer than the wait for the answers.
				time.Sleep(1200 * time.Millisecond)
				f.publish(c, instance.MonitorStateShutdownSuccess)
			}()
			return nil, false
		}
		go f.publish(c, instance.MonitorStateShutdownSuccess)
		return nil, true
	})
	require.Equal(t, http.StatusOK, f.shutdown())
	asked, _, stops, reverts := f.seenStopped()
	assert.Equal(t, len(paths), asked)
	assert.Equal(t, 1, stops)
	assert.Zero(t, reverts)
}

// Every instance is asked to shut down and waited for, whatever the state of
// its monitor: only the idle ones and the ones in a failure state were, so
// the daemon was stopped under the action running of an instance starting,
// and under the instances up in a step of an orchestration, as one waiting
// for its parents, said shut down though none was. No state is set with the
// ask: set idle, an instance was shut down along the action it runs.
func TestADaemonShutdownAsksAndWaitsForTheInstancesInAnyState(t *testing.T) {
	states := []instance.MonitorState{
		instance.MonitorStateStartProgress,
		instance.MonitorStateStopProgress,
		instance.MonitorStateShutdownProgress,
		instance.MonitorStateProvisionProgress,
		instance.MonitorStateRunning,
		instance.MonitorStateSyncing,
		instance.MonitorStateWaitParents,
		instance.MonitorStateWaitChildren,
		instance.MonitorStateWaitPriors,
		instance.MonitorStateWaitLeader,
		instance.MonitorStateReady,
		instance.MonitorStateRestarted,
		instance.MonitorStateStartSuccess,
		instance.MonitorStateStopSuccess,
		instance.MonitorStateShutdownSuccess,
		instance.MonitorStateStartFailure,
		instance.MonitorStateIdle,
	}
	var paths []naming.Path
	for i := range states {
		paths = append(paths, naming.Path{Namespace: "ns1", Kind: naming.KindSvc, Name: fmt.Sprintf("shutdown%d", i)})
	}
	asks := make(chan *msgbus.SetInstanceMonitor, len(paths))
	f := newShutdownFixture(t, paths, true, func(_ *shutdownFixture, _ int, c *msgbus.SetInstanceMonitor) (error, bool) {
		asks <- c
		return nil, true
	})
	stateOf := make(map[naming.Path]instance.MonitorState)
	for i, p := range paths {
		stateOf[p] = states[i]
		instance.MonitorData.Set(p, shutdownTestNode, &instance.Monitor{State: states[i], LocalExpect: instance.MonitorLocalExpectStarted})
	}
	answered := make(chan int, 1)
	go func() { answered <- f.shutdown() }()

	asked := make(map[naming.Path]*msgbus.SetInstanceMonitor)
	for len(asked) < len(paths) {
		select {
		case c := <-asks:
			asked[c.Path] = c
			assert.Nil(t, c.Value.State, "%s: the instance monitor is left to say when the instance is ready to shut down", stateOf[c.Path])
		case code := <-answered:
			var missed []string
			for _, p := range paths {
				if asked[p] == nil {
					missed = append(missed, stateOf[p].String())
				}
			}
			_, _, stops, _ := f.seen()
			t.Fatalf("the shutdown is answered %d, %d daemon stop asked, the instances in these states not asked: %s", code, stops, missed)
		case <-time.After(3 * time.Second):
			t.Fatalf("%d instances asked out of %d", len(asked), len(paths))
		}
	}
	for i, p := range paths {
		select {
		case code := <-answered:
			t.Fatalf("the shutdown is answered %d, %d instances not shut down yet", code, len(paths)-i)
		case <-time.After(10 * time.Millisecond):
		}
		_, _, stops, _ := f.seen()
		require.Zero(t, stops, "the daemon is not stopped under the instances not shut down yet")
		f.publish(asked[p], instance.MonitorStateShutdownSuccess)
	}
	require.Equal(t, http.StatusOK, <-answered)
	require.Eventually(t, func() bool {
		_, _, stops, _ := f.seen()
		return stops == 1
	}, 3*time.Second, 10*time.Millisecond, "the daemon is stopped once every instance is shut down")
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

// twoShutdowns is a daemon asked a first shutdown, whose instance took it
// and is still shutting down, the request of this first ask being returned,
// with the channel its http code is sent to once answered.
func twoShutdowns(t *testing.T, answer shutdownAnswer) (*shutdownFixture, *msgbus.SetInstanceMonitor, chan int) {
	t.Helper()
	asks := make(chan *msgbus.SetInstanceMonitor, 10)
	f := newShutdownFixture(t, shutdownTestPaths()[:1], true, func(f *shutdownFixture, n int, c *msgbus.SetInstanceMonitor) (error, bool) {
		if n == 1 {
			f.publish(c, instance.MonitorStateShutdownProgress)
			asks <- c
			return nil, true
		}
		return answer(f, n, c)
	})
	first := make(chan int, 1)
	go func() { first <- f.shutdown() }()
	select {
	case c := <-asks:
		return f, c, first
	case <-time.After(3 * time.Second):
		t.Fatal("the first shutdown asks its instance")
		return nil, nil, nil
	}
}

func unexpectedAsk(f *shutdownFixture, n int, c *msgbus.SetInstanceMonitor) (error, bool) {
	f.t.Errorf("%s is asked a shutdown again (%d)", c.Path, n)
	return nil, true
}

// A daemon shutdown asked while another runs waits for its end, and is
// answered its success. Run at once, it did not ask the instance shutting
// down for the first, waited for nothing and stopped the daemon under it,
// or, the instance still idle, waited an update carrying its id until its
// timeout, then reverted the instance and announced the node shutdown
// failed under the first.
func TestADaemonShutdownAskedWhileOneRunsIsAnsweredItsSuccess(t *testing.T) {
	f, c, first := twoShutdowns(t, unexpectedAsk)
	second := make(chan int, 1)
	go func() { second <- f.shutdown() }()

	select {
	case code := <-second:
		t.Fatalf("the second is answered %d, the first still running", code)
	case <-time.After(4 * daemondata.PropagationInterval()):
	}
	_, nodeStates, stops, _ := f.seen()
	assert.Equal(t, []node.MonitorState{node.MonitorStateShutdownProgress}, nodeStates, "the second announces nothing while it waits")
	assert.Zero(t, stops, "the daemon is not stopped under the first")

	f.publish(c, instance.MonitorStateShutdownSuccess)
	assert.Equal(t, http.StatusOK, <-first)
	assert.Equal(t, http.StatusOK, <-second)
	asked, nodeStates, stops, reverted := f.seenStopped()
	assert.Equal(t, 1, asked, "the instance is asked once")
	assert.Equal(t, []node.MonitorState{node.MonitorStateShutdownProgress, node.MonitorStateShutdownSuccess}, nodeStates)
	assert.Equal(t, 1, stops, "the daemon is asked to stop once")
	assert.Zero(t, reverted)
}

// A daemon shutdown asked while another runs is run after it when it
// failed, as one asked just after: the requester is not answered the
// failure of a shutdown that was not its own, as its timeout.
func TestADaemonShutdownAskedWhileOneRunsIsRunAfterItsFailure(t *testing.T) {
	f, c, first := twoShutdowns(t, func(f *shutdownFixture, _ int, c *msgbus.SetInstanceMonitor) (error, bool) {
		go f.publish(c, instance.MonitorStateShutdownSuccess)
		return nil, true
	})
	second := make(chan int, 1)
	go func() { second <- f.shutdown() }()
	time.Sleep(100 * time.Millisecond)

	f.publish(c, instance.MonitorStateShutdownFailure)
	assert.Equal(t, http.StatusInternalServerError, <-first)
	assert.Equal(t, http.StatusOK, <-second)
	asked, nodeStates, stops, _ := f.seenStopped()
	assert.Equal(t, 2, asked, "the instance is asked again by the second")
	assert.Equal(t, []node.MonitorState{
		node.MonitorStateShutdownProgress, node.MonitorStateShutdownFailure,
		node.MonitorStateShutdownProgress, node.MonitorStateShutdownSuccess,
	}, nodeStates, "one shutdown after the other")
	assert.Equal(t, 1, stops)
}

// A daemon shutdown whose duration ends while it waits for the one running
// fails, and leaves that one alone: it asked nothing, so it reverts no
// instance, and does not announce the node shutdown failed.
func TestADaemonShutdownTimedOutWaitingForTheOneRunningLeavesIt(t *testing.T) {
	f, c, first := twoShutdowns(t, unexpectedAsk)

	assert.Equal(t, http.StatusInternalServerError, f.shutdownWithin(context.Background(), "100ms").Code)
	asked, nodeStates, stops, reverted := f.seen()
	assert.Equal(t, 1, asked)
	assert.Equal(t, []node.MonitorState{node.MonitorStateShutdownProgress}, nodeStates)
	assert.Zero(t, stops)
	assert.Zero(t, reverted, "the instance of the shutdown running is not reverted")

	f.publish(c, instance.MonitorStateShutdownSuccess)
	assert.Equal(t, http.StatusOK, <-first)
}

// A daemon shutdown whose requester is gone while it waits for the one
// running is dropped: run after that one failed, it would shut down a node
// nobody asks to anymore.
func TestADaemonShutdownWhoseRequesterIsGoneWhileWaitingIsDropped(t *testing.T) {
	f, c, first := twoShutdowns(t, unexpectedAsk)

	ctx, cancel := context.WithCancel(context.Background())
	second := make(chan *httptest.ResponseRecorder, 1)
	go func() { second <- f.shutdownWithin(ctx, "") }()
	time.Sleep(100 * time.Millisecond)
	cancel()
	assert.Zero(t, (<-second).Body.Len(), "nothing is answered")

	f.publish(c, instance.MonitorStateShutdownFailure)
	assert.Equal(t, http.StatusInternalServerError, <-first)
	time.Sleep(100 * time.Millisecond)
	asked, nodeStates, _, _ := f.seen()
	assert.Equal(t, 1, asked, "no shutdown is run after the first")
	assert.Equal(t, []node.MonitorState{node.MonitorStateShutdownProgress, node.MonitorStateShutdownFailure}, nodeStates)
}

// A daemon shutdown asked while the daemon stops after one succeeded is
// answered that success: the node state shutdown is not announced shutting
// over again to the peers, and the stop is not asked twice.
func TestADaemonShutdownAskedAfterOneSucceededIsAnsweredItsSuccess(t *testing.T) {
	f, c, first := twoShutdowns(t, unexpectedAsk)
	f.publish(c, instance.MonitorStateShutdownSuccess)
	require.Equal(t, http.StatusOK, <-first)

	assert.Equal(t, http.StatusOK, f.shutdown())
	asked, nodeStates, stops, _ := f.seenStopped()
	assert.Equal(t, 1, asked)
	assert.Equal(t, []node.MonitorState{node.MonitorStateShutdownProgress, node.MonitorStateShutdownSuccess}, nodeStates)
	assert.Equal(t, 1, stops)
}

// A daemon shutdown asked after one failed is run: the node state shutdown
// failed left by the former holds no later one.
func TestADaemonShutdownAskedAfterOneFailedIsRun(t *testing.T) {
	f, c, first := twoShutdowns(t, func(f *shutdownFixture, _ int, c *msgbus.SetInstanceMonitor) (error, bool) {
		go f.publish(c, instance.MonitorStateShutdownSuccess)
		return nil, true
	})
	f.publish(c, instance.MonitorStateShutdownFailure)
	require.Equal(t, http.StatusInternalServerError, <-first)

	assert.Equal(t, http.StatusOK, f.shutdown())
	asked, _, stops, _ := f.seenStopped()
	assert.Equal(t, 2, asked)
	assert.Equal(t, 1, stops)
}

// A daemon shutdown whose requester is gone when it takes its turn is
// dropped, as one whose requester leaves while it waits: nothing is asked
// yet, and nobody asks for this shutdown anymore.
func TestADaemonShutdownWhoseRequesterIsGoneWhenItTakesItsTurnIsDropped(t *testing.T) {
	f := newShutdownFixture(t, shutdownTestPaths()[:1], true, unexpectedAsk)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	assert.Zero(t, f.shutdownWithin(ctx, "500ms").Body.Len(), "nothing is answered")
	asked, nodeStates, stops, _ := f.seen()
	assert.Zero(t, asked, "no instance is asked")
	assert.Empty(t, nodeStates, "nothing is announced")
	assert.Zero(t, stops)
	assert.Empty(t, daemonShutdowns.gate, "the turn is given back")
}

// The requester of a daemon shutdown may leave as the one it waits for
// ends: the turn and the leave both ready, either is taken, and the turn
// taken is given back, the shutdown not run.
func TestADaemonShutdownWhoseRequesterLeavesAsTheOneRunningEndsIsDropped(t *testing.T) {
	f := newShutdownFixture(t, shutdownTestPaths()[:1], true, unexpectedAsk)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	for i := 0; i < 400; i++ {
		// The turn is held as by a shutdown running, which ends, failed,
		// as the request of the requester gone comes in: a little later
		// at each round, for some to find the turn free, some to find
		// the turn and the leave both ready, and some to wait.
		daemonShutdowns.gate <- struct{}{}
		second := make(chan *httptest.ResponseRecorder, 1)
		go func() { second <- f.shutdownWithin(ctx, "500ms") }()
		for start := time.Now(); time.Since(start) < time.Duration(i%200)*time.Microsecond; {
		}
		<-daemonShutdowns.gate
		require.Zero(t, (<-second).Body.Len(), "nothing is answered")
		asked, nodeStates, stops, _ := f.seen()
		require.Zero(t, asked, "no instance is asked")
		require.Empty(t, nodeStates, "nothing is announced")
		require.Zero(t, stops)
		require.Empty(t, daemonShutdowns.gate, "the turn is given back")
	}
}
