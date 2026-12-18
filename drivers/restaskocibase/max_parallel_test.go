package restaskocibase

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/drivers/rescontainerocibase"
	"github.com/opensvc/om3/v3/util/xsession"
)

// fakeEngine is the engine of a task running several runs at once: it has
// a container per run, named as the task names it, and lists them.
type fakeEngine struct {
	mu         sync.Mutex
	task       *T
	containers map[string]*outlivingContainer

	// newContainer makes the container of a run, the nth the engine
	// was asked, from 0.
	newContainer func(n int) *outlivingContainer

	// lists counts the listings of the running containers, listErr is
	// the error of a listing that fails, and afterList is called after
	// each, with its rank.
	lists     int
	listErr   error
	afterList func(n int)
}

func newFakeEngine(newContainer func(n int) *outlivingContainer) *fakeEngine {
	return &fakeEngine{
		containers:   make(map[string]*outlivingContainer),
		newContainer: newContainer,
	}
}

// GetContainerDetached returns the container the task names now, made on
// its first use: the one of the run in progress, or the one of the resource
// out of a run.
func (e *fakeEngine) GetContainerDetached() ContainerTasker {
	e.mu.Lock()
	defer e.mu.Unlock()
	name := e.task.RunContainerName()
	if c, ok := e.containers[name]; ok {
		return c
	}
	var c *outlivingContainer
	if name == "" {
		// The container of the resource, which no run has.
		c = &outlivingContainer{}
	} else {
		c = e.newContainer(e.runContainers())
	}
	c.engine = e
	c.name = name
	e.containers[name] = c
	return c
}

// add adds a container the engine has, running or not.
func (e *fakeEngine) add(name string, running bool) *outlivingContainer {
	e.mu.Lock()
	defer e.mu.Unlock()
	c := &outlivingContainer{engine: e, name: name, running: running}
	e.containers[name] = c
	return c
}

func (e *fakeEngine) names(runningOnly bool) ([]string, error) {
	e.mu.Lock()
	var l []string
	for name, c := range e.containers {
		c.mu.Lock()
		if name != "" && !c.removed && (c.running || !runningOnly) {
			l = append(l, name)
		}
		c.mu.Unlock()
	}
	var n int
	if runningOnly {
		e.lists++
		n = e.lists
	}
	err, afterList := e.listErr, e.afterList
	e.mu.Unlock()
	if err != nil {
		return nil, err
	}
	sort.Strings(l)
	if runningOnly && afterList != nil {
		afterList(n)
	}
	return l, nil
}

// hasRunning says a container runs, with no listing counted.
func (e *fakeEngine) hasRunning() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, c := range e.containers {
		c.mu.Lock()
		running := c.running
		c.mu.Unlock()
		if running {
			return true
		}
	}
	return false
}

func (e *fakeEngine) listings() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.lists
}

// runContainers counts the containers of the runs, e locked.
func (e *fakeEngine) runContainers() int {
	n := len(e.containers)
	if _, ok := e.containers[""]; ok {
		n--
	}
	return n
}

func (e *fakeEngine) count() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.runContainers()
}

func newParallelTask(t *testing.T, maxParallel int, e *fakeEngine) *T {
	t.Helper()
	task := newTimeoutTask(t, nil)
	task.MaxParallel = maxParallel
	e.task = task
	task.SetContainerGetter(e)
	return task
}

// asAnotherRun gives the test the exec id of another om process: each run
// of a task is an om process, and names its container after its exec id.
func asAnotherRun(t *testing.T) {
	t.Helper()
	was := *xsession.ExecID()
	*xsession.ExecID() = xsession.NewExecID()
	t.Cleanup(func() { *xsession.ExecID() = was })
}

// runInProgressElsewhere writes the run file of a run of the task in
// progress in another process, which has no container yet, as during its
// install: the parent of the test stands for it. It returns what ends it.
func runInProgressElsewhere(t *testing.T, task *T) func() {
	t.Helper()
	dir := task.RunDir().Path
	require.NoError(t, os.MkdirAll(dir, 0755))
	p := filepath.Join(dir, strconv.Itoa(os.Getppid()))
	require.NoError(t, os.WriteFile(p, []byte(xsession.SessionID().String()), 0660))
	return func() { require.NoError(t, os.Remove(p)) }
}

// A task running several runs at once counts the container a run left
// running as a run: the run that timed out and could not stop its container
// returned, so no run file counts it, and the next runs have a container of
// their own name, so the look at the container of the run does not see it.
// The task would run max_parallel times beside it.
func TestAContainerLeftRunningCountsAsARunOfAParallelTask(t *testing.T) {
	e := newFakeEngine(func(n int) *outlivingContainer {
		c := &outlivingContainer{startTimeout: 50 * time.Millisecond}
		if n == 0 {
			c.stopErr = fmt.Errorf("cannot connect to the engine")
		}
		return c
	})
	task := newParallelTask(t, 2, e)
	ctx := context.Background()

	err := task.Run(ctx)
	require.ErrorContains(t, err, "still runs", "the first run times out and leaves its container running")
	left := runContainerName(task)
	require.Equal(t, 1, e.count())
	require.True(t, e.containers[left].running)

	// One left of two: a run is accepted, and has its own container.
	asAnotherRun(t)
	err = task.Run(ctx)
	require.ErrorContains(t, err, "the container was stopped on timeout", "the second run runs, beside the container left")
	require.Equal(t, 2, e.count(), "in a container of its own")

	// One left and one in progress, of two: a run is refused.
	asAnotherRun(t)
	end := runInProgressElsewhere(t, task)
	err = task.Run(ctx)
	require.Error(t, err)
	assert.ErrorContains(t, err, "already running 2 times", "the container left counts as a run")
	assert.ErrorContains(t, err, left, "and the error names it")
	assert.Equal(t, 2, e.count(), "the refused run started no container")

	// The stop of the task stops the container left: the task runs again.
	e.containers[left].mu.Lock()
	e.containers[left].stopErr = nil
	e.containers[left].mu.Unlock()
	require.NoError(t, task.Stop(ctx))
	assert.False(t, e.containers[left].running, "the stop of the task stops the container left")
	err = task.Run(ctx)
	require.ErrorContains(t, err, "the container was stopped on timeout", "a run is accepted once the container left is stopped")
	end()
}

// runContainerName returns the name the container of a run of task by
// this process has.
func runContainerName(task *T) string {
	return rescontainerocibase.ContainerNameOf(task.Name, task.Path, task.ResourceID.String()) + "." + xsession.ExecID().String()
}
