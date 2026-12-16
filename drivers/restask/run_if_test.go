package restask

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/resourceid"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/xsession"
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

func newTask(t *testing.T, maxParallel int) *BaseTask {
	t.Helper()
	task := &BaseTask{MaxParallel: maxParallel}
	task.ResourceID = &resourceid.T{Name: "task#1"}
	task.SetObject(fakeObject{varDir: t.TempDir()})
	return task
}

// runInProgressElsewhere writes the run file of a run of the task in
// progress in another process: the parent of the test stands for it.
func runInProgressElsewhere(t *testing.T, task *BaseTask) {
	t.Helper()
	dir := task.RunDir().Path
	require.NoError(t, os.MkdirAll(dir, 0755))
	p := filepath.Join(dir, strconv.Itoa(os.Getppid()))
	require.NoError(t, os.WriteFile(p, []byte(xsession.SessionID().String()), 0660))
}

// What the ended runs of a task left running counts as runs of it: with the
// runs in progress, they are the max_parallel of the task at most.
func TestRunIfCountsWhatTheEndedRunsLeftRunning(t *testing.T) {
	ctx := context.Background()
	ran := func(ran *bool) func(context.Context) error {
		return func(context.Context) error {
			*ran = true
			return nil
		}
	}
	left := func(names ...string) func(context.Context) ([]string, error) {
		return func(context.Context) ([]string, error) { return names, nil }
	}

	t.Run("a run is refused when the runs and what was left reach max_parallel", func(t *testing.T) {
		var done bool
		task := newTask(t, 2)
		runInProgressElsewhere(t, task)
		err := task.RunIfCounting(ctx, left("c1"), ran(&done))
		require.ErrorContains(t, err, "task is already running 2 times")
		assert.ErrorContains(t, err, "c1")
		assert.False(t, done)
		n, err := task.RunDir().Count()
		require.NoError(t, err)
		assert.Equal(t, 1, n, "the refused run has no run file")
	})

	t.Run("a run is accepted under max_parallel", func(t *testing.T) {
		var done bool
		task := newTask(t, 2)
		require.NoError(t, task.RunIfCounting(ctx, left("c1"), ran(&done)))
		assert.True(t, done)
	})

	t.Run("a run is refused when what was left cannot be counted", func(t *testing.T) {
		var done bool
		task := newTask(t, 2)
		err := task.RunIfCounting(ctx, func(context.Context) ([]string, error) {
			return nil, fmt.Errorf("cannot connect to the engine")
		}, ran(&done))
		require.ErrorContains(t, err, "cannot connect to the engine")
		assert.False(t, done)
	})

	t.Run("what was left is not looked at when the runs reach max_parallel", func(t *testing.T) {
		var done, looked bool
		task := newTask(t, 1)
		runInProgressElsewhere(t, task)
		err := task.RunIfCounting(ctx, func(context.Context) ([]string, error) {
			looked = true
			return nil, nil
		}, ran(&done))
		require.ErrorContains(t, err, "task is already running 1 times")
		assert.False(t, looked)
		assert.False(t, done)
	})

	t.Run("the lock of the task is released when the run is refused", func(t *testing.T) {
		var done bool
		task := newTask(t, 1)
		require.Error(t, task.RunIfCounting(ctx, left("c1"), ran(&done)))
		require.NoError(t, task.RunIfCounting(ctx, nil, ran(&done)))
		assert.True(t, done)
	})
}
