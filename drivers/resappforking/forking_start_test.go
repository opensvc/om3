package resappforking

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/actionrollback"
	"github.com/opensvc/om3/v3/drivers/resapp"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/executable"
)

// startScript writes a start script that puts a sleep in the background,
// with no redirection of its outputs and no session of its own, then runs
// tail. It returns its path and what pgrep -f finds the sleep by.
func startScript(t *testing.T, td, tail string) (string, string) {
	t.Helper()
	sleepFor := fmt.Sprintf("1000.%d%d", os.Getpid(), time.Now().UnixNano()%100000)
	path := filepath.Join(td, "start.sh")
	script := fmt.Sprintf("#!/bin/sh\necho starting\n/usr/bin/sleep %s &\n%s\n", sleepFor, tail)
	require.NoError(t, os.WriteFile(path, []byte(script), 0o755))
	pattern := "^/usr/bin/sleep " + strings.ReplaceAll(sleepFor, ".", "\\.") + "$"
	t.Cleanup(func() { _ = exec.Command("pkill", "-KILL", "-f", pattern).Run() })
	return path, pattern
}

// A start script that puts a process in the background with no redirection
// of its outputs and no setsid, and exits 0: the start returns at once, and
// the process runs on once the action ended, its context with it.
func TestStartLeavesTheProcessesOfTheScriptRunning(t *testing.T) {
	testhelper.SetExecutable(t, "../..")
	defer executable.Unset()
	td, cleanup := prepareConfig(t)
	defer cleanup()
	path, pattern := startScript(t, td, "exit 0")
	app := WithLoggerAndPgApp(T{resapp.T{StartCmd: path}})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	ctx = actionrollback.NewContext(ctx)
	begin := time.Now()
	err := app.Start(ctx)
	elapsed := time.Since(begin)
	assert.NoError(t, err)
	assert.Less(t, elapsed, time.Second, "the start does not wait for the process the script left")
	// The action ends, on its deadline.
	<-ctx.Done()
	cancel()
	time.Sleep(500 * time.Millisecond)
	assert.NoError(t, exec.Command("pgrep", "-f", pattern).Run(), "the process the script left runs on")
}

// A start script still running at the end of its timeout is stopped with
// the processes it started, and the start fails as timed out.
func TestStartStopsTheScriptRunningAtItsTimeout(t *testing.T) {
	testhelper.SetExecutable(t, "../..")
	defer executable.Unset()
	td, cleanup := prepareConfig(t)
	defer cleanup()
	path, pattern := startScript(t, td, "wait")
	timeout := time.Second
	base := resapp.T{StartCmd: path}
	base.StartTimeout = &timeout
	app := WithLoggerAndPgApp(T{base})
	ctx := actionrollback.NewContext(context.Background())
	begin := time.Now()
	err := app.Start(ctx)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(begin), 5*time.Second)
	gone := false
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end) && !gone; time.Sleep(50 * time.Millisecond) {
		gone = exec.Command("pgrep", "-f", pattern).Run() != nil
	}
	assert.True(t, gone, "the process the script started was stopped with it")
}
