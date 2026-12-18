package restaskocibase

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/resource"
)

// The containers left are the running ones no run in progress says it has:
// the one of a run in progress is counted by its run file already, and one
// not running is no run.
func TestTheContainersLeftAreTheRunningOnesNoRunHas(t *testing.T) {
	e := newFakeEngine(nil)
	task := newParallelTask(t, 3, e)
	ctx := context.Background()

	left, err := task.leftRunContainers(ctx)
	require.NoError(t, err)
	assert.Empty(t, left, "no container")

	e.add("svc.task.1.mine", true)
	e.add("svc.task.1.exited", false)
	require.NoError(t, task.runContainersDir().Create([]byte("svc.task.1.mine")))
	listings := e.listings()
	left, err = task.leftRunContainers(ctx)
	require.NoError(t, err)
	assert.Empty(t, left, "the container of a run in progress, and one not running")
	assert.Equal(t, 1, e.listings()-listings, "in one listing")

	e.add("svc.task.1.left", true)
	left, err = task.leftRunContainers(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"svc.task.1.left"}, left, "a running container no run has")

	require.NoError(t, task.runContainersDir().Remove())
	left, err = task.leftRunContainers(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"svc.task.1.left", "svc.task.1.mine"}, left, "the container of a run that returned is left too")
}

// A container seen running, whose run removes it and forgets it before the
// runs are read, is not one left: the look is confirmed by a second listing.
func TestAContainerRemovedDuringTheLookIsNotLeft(t *testing.T) {
	e := newFakeEngine(nil)
	task := newParallelTask(t, 2, e)
	c := e.add("svc.task.1.ending", true)
	e.afterList = func(n int) {
		if n == 1 {
			c.mu.Lock()
			c.running = false
			c.removed = true
			c.mu.Unlock()
		}
	}
	left, err := task.leftRunContainers(context.Background())
	require.NoError(t, err)
	assert.Empty(t, left)
	assert.Equal(t, 2, e.listings(), "the containers are listed again")
}

// A task running one run at a time lists no container: its container has a
// fixed name, which the run looks at.
func TestATaskRunningOneRunAtATimeListsNoContainer(t *testing.T) {
	c := &outlivingContainer{running: true}
	task := newTimeoutTask(t, c)
	err := task.Run(context.Background())
	require.ErrorContains(t, err, "the task is already running, in container")
	task.Status(context.Background())
	assert.Zero(t, c.lists)
}

// A run of a task running several at once is refused when the containers
// cannot be listed: those left would not be counted.
func TestARunIsRefusedWhenTheContainersCannotBeListed(t *testing.T) {
	e := newFakeEngine(func(int) *outlivingContainer { return &outlivingContainer{} })
	e.listErr = fmt.Errorf("cannot connect to the engine")
	task := newParallelTask(t, 2, e)
	err := task.Run(context.Background())
	require.ErrorContains(t, err, "cannot connect to the engine")
	assert.Zero(t, e.count(), "no container is started")
}

// A run in progress says its container, and forgets it once it removed it.
func TestARunSaysItsContainerWhileItHasIt(t *testing.T) {
	var said []string
	var task *T
	e := newFakeEngine(func(int) *outlivingContainer { return &outlivingContainer{} })
	task = newParallelTask(t, 2, e)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.afterList = func(n int) {
		// The first listing is the one of the run, before it has a
		// container, and the second the look below, while it runs.
		if n == 2 {
			runs, err := task.runContainersDir().List()
			assert.NoError(t, err)
			for _, run := range runs {
				said = append(said, string(run.Content))
			}
		}
	}
	go func() {
		// The run has its container once it runs.
		for {
			if e.hasRunning() {
				left, err := task.leftRunContainers(context.Background())
				assert.NoError(t, err)
				assert.Empty(t, left, "the container of the run in progress is not left")
				cancel()
				return
			}
		}
	}()
	err := task.Run(ctx)
	require.ErrorContains(t, err, "the container was stopped on timeout")
	assert.Equal(t, []string{runContainerName(task)}, said)
	runs, err := task.runContainersDir().List()
	require.NoError(t, err)
	assert.Empty(t, runs, "the run forgot its container")
}

// The status of a task running several runs at once warns of the
// containers left running, and counts them as runs.
func TestTheStatusWarnsOfTheContainersLeft(t *testing.T) {
	e := newFakeEngine(nil)
	task := newParallelTask(t, 2, e)
	e.add("svc.task.1.left", true)
	end := runInProgressElsewhere(t, task)
	defer end()
	task.Status(context.Background())
	var warned, reached bool
	for _, entry := range task.StatusLog().Entries() {
		switch {
		case entry.Level == resource.WarnLevel && strings.Contains(entry.Message, "svc.task.1.left"):
			warned = true
		case strings.Contains(entry.Message, "2/2 max parallel runs reached"):
			reached = true
		}
	}
	assert.True(t, warned, "the status warns of the container left: %v", task.StatusLog().Entries())
	assert.True(t, reached, "and counts it as a run: %v", task.StatusLog().Entries())
}
