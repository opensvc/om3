package restaskocibase

import (
	"context"
	"fmt"
	"os"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/resourceid"
	"github.com/opensvc/om3/v3/drivers/rescontainerocibase"
	"github.com/opensvc/om3/v3/util/plog"
)

// fakeObject is the object of a task under test: its var directory.
type fakeObject struct {
	varDir string
}

func (o fakeObject) Log() *plog.Logger                   { return plog.NewDefaultLogger() }
func (o fakeObject) VarDir() string                      { return o.varDir }
func (o fakeObject) ResourceByID(string) resource.Driver { return nil }
func (o fakeObject) ResourcesByDrivergroups([]driver.Group) resource.Drivers {
	return nil
}

// fakeInspect is what the engine says of a container: running or not, and
// the exit code it reports, 0 while the container runs.
type fakeInspect struct {
	rescontainerocibase.Inspecter
	running  bool
	exitCode int
}

func (i fakeInspect) Running() bool { return i.running }
func (i fakeInspect) ExitCode() int { return i.exitCode }

// outlivingContainer is a container that runs on when the engine client
// starting it is killed by a deadline, as the ones of docker and podman do,
// until it is stopped.
type outlivingContainer struct {
	mu sync.Mutex

	// startTimeout is the start_timeout of the container, the run
	// timeout of its task.
	startTimeout time.Duration

	running bool
	removed bool

	// stopCtxErr is the error of the context the container was stopped
	// with, when it was stopped.
	stopCtxErr error
	stops      int

	// stopErr is the error of a stop that fails, the container running
	// on, and stopErrAfterStop the one of a stop that fails once the
	// container is stopped, as on its removal.
	stopErr          error
	stopErrAfterStop error

	// engine is the engine of a container of a task running several
	// runs at once, which lists its containers, and name its name
	// there. lists counts the listings asked to a container with none.
	engine *fakeEngine
	name   string
	lists  int
}

func (c *outlivingContainer) Start(ctx context.Context) error {
	c.mu.Lock()
	c.running = true
	c.mu.Unlock()
	if c.startTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.startTimeout)
		defer cancel()
	}
	<-ctx.Done()
	return fmt.Errorf("start: %w", ctx.Err())
}

func (c *outlivingContainer) Stop(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stops++
	c.stopCtxErr = ctx.Err()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if c.stopErr != nil {
		return c.stopErr
	}
	c.running = false
	if c.stopErrAfterStop != nil {
		return c.stopErrAfterStop
	}
	c.removed = true
	return nil
}

func (c *outlivingContainer) RemoveContainer(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.running {
		return fmt.Errorf("cannot remove container: container is running")
	}
	c.removed = true
	return nil
}

func (c *outlivingContainer) ContainerInspectRefresh(ctx context.Context) (rescontainerocibase.Inspecter, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.removed {
		return nil, nil
	}
	return fakeInspect{running: c.running}, nil
}

func (c *outlivingContainer) Signal(context.Context, syscall.Signal) error { return nil }

func (c *outlivingContainer) LabeledContainerNames(context.Context) ([]string, error) {
	if c.engine != nil {
		return c.engine.names(false)
	}
	return nil, nil
}

func (c *outlivingContainer) RunningLabeledContainerNames(context.Context) ([]string, error) {
	if c.engine != nil {
		return c.engine.names(true)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lists++
	return nil, nil
}

type containerGetter struct{ c ContainerTasker }

func (g containerGetter) GetContainerDetached() ContainerTasker { return g.c }

func newTimeoutTask(t *testing.T, c ContainerTasker) *T {
	t.Helper()
	task := &T{}
	task.ResourceID = &resourceid.T{Name: "task#1"}
	task.SetObject(fakeObject{varDir: t.TempDir()})
	task.MaxParallel = 1
	task.RetCodes = "0:up 1:down"
	task.Remove = true
	task.SetContainerGetter(containerGetter{c: c})
	return task
}

// A run that times out stops its container, as a run receiving a signal
// does, with a context of its own, and is recorded as a run that was killed:
// the container does not run on, untracked, behind a run reported as failed,
// and the last run is not the exit code 0 the engine reports of a container
// that still runs.
func TestARunThatTimesOutStopsItsContainer(t *testing.T) {
	t.Run("on the timeout of the task", func(t *testing.T) {
		c := &outlivingContainer{startTimeout: 50 * time.Millisecond}
		task := newTimeoutTask(t, c)
		err := task.Run(context.Background())
		require.Error(t, err)
		assert.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, 1, c.stops, "the container is stopped")
		assert.NoError(t, c.stopCtxErr, "with a context that is not done")
		assert.False(t, c.running, "the container does not run on")
		exitCode, ok := task.StatusInfo(context.Background())["last_run_exitcode"]
		require.True(t, ok, "the run is recorded")
		assert.Equal(t, 128+int(syscall.SIGKILL), exitCode, "as a run that was killed")
	})

	t.Run("on the end of the context of the action", func(t *testing.T) {
		c := &outlivingContainer{}
		task := newTimeoutTask(t, c)
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		err := task.Run(ctx)
		require.Error(t, err)
		assert.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, 1, c.stops, "the container is stopped")
		assert.NoError(t, c.stopCtxErr, "with a context that is not done")
		assert.False(t, c.running, "the container does not run on")
		exitCode, ok := task.StatusInfo(context.Background())["last_run_exitcode"]
		require.True(t, ok, "the run is recorded")
		assert.Equal(t, 128+int(syscall.SIGKILL), exitCode, "as a run that was killed")
	})
}

// A run that times out and whose container cannot be stopped says so: the
// run failed, and its error names the container left running, rather than
// a container that was stopped. The run is recorded as one that timed out
// all the same, the last run not left to the one before, and the next run
// is refused as long as the container runs.
func TestARunThatTimesOutSaysItsContainerWasNotStopped(t *testing.T) {
	c := &outlivingContainer{startTimeout: 50 * time.Millisecond, stopErr: fmt.Errorf("cannot connect to the engine")}
	task := newTimeoutTask(t, c)
	require.NoError(t, os.MkdirAll(task.VarDir(), 0755))
	require.NoError(t, task.WriteLastRun(0), "the run before succeeded")
	err := task.Run(context.Background())
	require.Error(t, err)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Equal(t, 1, c.stops, "the stop of the container is tried")
	assert.True(t, c.running, "the container runs on")
	assert.ErrorContains(t, err, "cannot connect to the engine", "the error says why the container was not stopped")
	assert.ErrorContains(t, err, "still runs", "and that it still runs")
	assert.NotContains(t, err.Error(), "was stopped")
	exitCode, ok := task.StatusInfo(context.Background())["last_run_exitcode"]
	require.True(t, ok, "the run is recorded")
	assert.Equal(t, 128+int(syscall.SIGKILL), exitCode, "as a run that timed out, not as the run before")

	err = task.Run(context.Background())
	require.Error(t, err)
	assert.ErrorContains(t, err, "already running", "the next run is refused while the container runs")
}

// A stop that fails once the container is stopped, as on its removal, is
// the stop of the run all the same: the container does not run on.
func TestARunThatTimesOutWithAContainerStoppedAndNotRemoved(t *testing.T) {
	c := &outlivingContainer{startTimeout: 50 * time.Millisecond, stopErrAfterStop: fmt.Errorf("cannot remove the container")}
	task := newTimeoutTask(t, c)
	err := task.Run(context.Background())
	require.Error(t, err)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.False(t, c.running, "the container does not run on")
	assert.NotContains(t, err.Error(), "still runs")
	exitCode, ok := task.StatusInfo(context.Background())["last_run_exitcode"]
	require.True(t, ok, "the run is recorded")
	assert.Equal(t, 128+int(syscall.SIGKILL), exitCode, "as a run that was killed")
}
