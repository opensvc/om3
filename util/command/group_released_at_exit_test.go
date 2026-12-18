package command_test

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

	"github.com/opensvc/om3/v3/util/command"
	"github.com/opensvc/om3/v3/util/funcopt"
)

// forkingStartOpts are the options of the start command of a forking
// application.
func forkingStartOpts() []funcopt.O {
	return []funcopt.O{command.WithProcessGroup(), command.WithGroupReleasedAtExit()}
}

// forkingScript writes a start script that puts a sleep in the background,
// with no redirection of its outputs and no session of its own, after it
// ran head, and before it runs tail. It returns the path of the script and
// what pgrep -f finds the sleep by.
func forkingScript(t *testing.T, head, tail string) (string, string) {
	t.Helper()
	sleepFor := fmt.Sprintf("1000.%d%d", os.Getpid(), time.Now().UnixNano()%100000)
	path := filepath.Join(t.TempDir(), "start.sh")
	script := fmt.Sprintf("#!/bin/sh\n%s\n/usr/bin/sleep %s &\n%s\n", head, sleepFor, tail)
	require.NoError(t, os.WriteFile(path, []byte(script), 0o755))
	pattern := "^/usr/bin/sleep " + strings.ReplaceAll(sleepFor, ".", "\\.") + "$"
	t.Cleanup(func() { _ = exec.Command("pkill", "-KILL", "-f", pattern).Run() })
	return path, pattern
}

func runs(pattern string) bool {
	return exec.Command("pgrep", "-f", pattern).Run() == nil
}

func goneWithin(pattern string, d time.Duration) bool {
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if !runs(pattern) {
			return true
		}
	}
	return false
}

// A start script that puts a process in the background, with no redirection
// and no setsid, and exits 0: the start returns at once with 0, what the
// script wrote before it exited is read, and the process outlives the
// deadline of the command.
func TestAGroupReleasedAtExitOutlivesTheDeadline(t *testing.T) {
	path, pattern := forkingScript(t, "echo starting; echo warning >&2", "echo started; exit 0")
	cmd := command.New(append(forkingStartOpts(),
		command.WithName(path),
		command.WithTimeout(1500*time.Millisecond),
		command.WithBufferedStdout(),
		command.WithBufferedStderr(),
	)...)
	begin := time.Now()
	err := cmd.Run()
	elapsed := time.Since(begin)
	assert.NoError(t, err, "the script exited 0 before its deadline")
	assert.Equal(t, 0, cmd.NormalizedExitCode())
	assert.Less(t, elapsed, time.Second, "the start does not wait for the output the process holds")
	assert.Equal(t, "starting\nstarted\n", string(cmd.Stdout()), "what the script wrote before it exited is read")
	assert.Equal(t, "warning\n", string(cmd.Stderr()))
	// The deadline passes.
	time.Sleep(2*time.Second - min(elapsed, 2*time.Second))
	assert.True(t, runs(pattern), "the process the script left runs on after the deadline")
}

// The same with a context cancelled once the script exited.
func TestAGroupReleasedAtExitOutlivesTheCancel(t *testing.T) {
	path, pattern := forkingScript(t, "echo starting", "exit 0")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := command.New(append(forkingStartOpts(),
		command.WithContext(ctx),
		command.WithName(path),
		command.WithBufferedStdout(),
	)...)
	// The script exited for long when the cancel comes.
	timer := time.AfterFunc(700*time.Millisecond, cancel)
	defer timer.Stop()
	begin := time.Now()
	err := cmd.Run()
	elapsed := time.Since(begin)
	assert.NoError(t, err)
	assert.Equal(t, 0, cmd.NormalizedExitCode())
	assert.Less(t, elapsed, 500*time.Millisecond)
	assert.Equal(t, "starting\n", string(cmd.Stdout()))
	cancel()
	time.Sleep(500 * time.Millisecond)
	assert.True(t, runs(pattern), "the process the script left runs on after the cancel")
}

// The result is the exit code of the script, whatever it left.
func TestAGroupReleasedAtExitSaysTheExitCodeOfTheCommand(t *testing.T) {
	path, pattern := forkingScript(t, "echo starting", "exit 3")
	cmd := command.New(append(forkingStartOpts(),
		command.WithName(path),
		command.WithTimeout(1500*time.Millisecond),
		command.WithBufferedStdout(),
	)...)
	begin := time.Now()
	err := cmd.Run()
	var exitErr *command.ErrExitCode
	require.ErrorAs(t, err, &exitErr)
	assert.Equal(t, 3, exitErr.ExitCode())
	assert.Less(t, time.Since(begin), time.Second)
	time.Sleep(2 * time.Second)
	assert.True(t, runs(pattern), "the process the script left runs on")
}

// A start script still running at its deadline is stopped with its group,
// and the start timed out.
func TestAGroupReleasedAtExitIsStoppedWhenItsCommandRunsAtTheDeadline(t *testing.T) {
	path, pattern := forkingScript(t, "echo starting", "wait")
	cmd := command.New(append(forkingStartOpts(),
		command.WithName(path),
		command.WithTimeout(700*time.Millisecond),
		command.WithBufferedStdout(),
	)...)
	begin := time.Now()
	err := cmd.Run()
	assert.ErrorIs(t, err, context.DeadlineExceeded, "the script ran at its deadline")
	assert.Less(t, time.Since(begin), 5*time.Second)
	assert.Equal(t, "starting\n", string(cmd.Stdout()))
	assert.True(t, goneWithin(pattern, 2*time.Second), "the process of the group was stopped with the script")
}

// What the script wrote before it exited is read whole, more than a pipe
// holds, with no wait.
func TestAGroupReleasedAtExitReadsAllTheCommandWrote(t *testing.T) {
	const lines = 5000
	for i := 0; i < 10; i++ {
		head := fmt.Sprintf("i=0; while [ $i -lt %d ]; do echo \"line $i of the start script\"; i=$((i+1)); done", lines)
		path, pattern := forkingScript(t, "echo starting", head+"; echo last; exit 0")
		var got []string
		cmd := command.New(append(forkingStartOpts(),
			command.WithName(path),
			command.WithTimeout(10*time.Second),
			command.WithOnStdoutLine(func(s string) { got = append(got, s) }),
		)...)
		begin := time.Now()
		require.NoError(t, cmd.Run())
		elapsed := time.Since(begin)
		require.Len(t, got, lines+2)
		assert.Equal(t, "last", got[len(got)-1])
		assert.Less(t, elapsed, 3*time.Second)
		assert.True(t, runs(pattern))
		_ = exec.Command("pkill", "-KILL", "-f", pattern).Run()
	}
}

// With no output read, the group is released at the exit all the same.
func TestAGroupReleasedAtExitWithNoOutputRead(t *testing.T) {
	path, pattern := forkingScript(t, "echo starting", "exit 0")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := command.New(append(forkingStartOpts(),
		command.WithContext(ctx),
		command.WithName(path),
	)...)
	require.NoError(t, cmd.Run())
	cancel()
	time.Sleep(300 * time.Millisecond)
	assert.True(t, runs(pattern))
}
