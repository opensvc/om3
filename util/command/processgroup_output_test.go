package command

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// copyIsToldEnded says if the writer was told the end of the copy of the
// output of the command.
func copyIsToldEnded(w *lineWriter) bool {
	select {
	case <-w.copied:
		return true
	default:
		return false
	}
}

// A command run in a process group that writes and exits is waited at once:
// os/exec copies the pipes of the command into the writers of the package
// through their ReadFrom, which tells the end of the copy, and the wait is
// not the wait delay.
func TestAProcessGroupCommandWithOutputIsWaitedAtOnce(t *testing.T) {
	cmd := New(
		WithProcessGroup(),
		WithName("/bin/sh"),
		WithVarArgs("-c", "echo out; echo err >&2"),
		WithBufferedStdout(),
		WithBufferedStderr(),
	)
	begin := time.Now()
	require.NoError(t, cmd.Run())
	elapsed := time.Since(begin)
	assert.Less(t, elapsed, time.Second, "the wait returned at the end of the output, not at the end of the wait delay")
	assert.True(t, copyIsToldEnded(cmd.stdoutWriter), "the end of the copy of stdout is told")
	assert.True(t, copyIsToldEnded(cmd.stderrWriter), "the end of the copy of stderr is told")
	assert.Equal(t, "out\n", string(cmd.Stdout()))
	assert.Equal(t, "err\n", string(cmd.Stderr()))
	t.Logf("waited in %s", elapsed)
}

// With no wait delay, the output is waited for with no bound, and the wait
// returns at its end all the same.
func TestAProcessGroupCommandWithNoWaitDelayIsWaitedAtTheEndOfItsOutput(t *testing.T) {
	cmd := New(
		WithProcessGroup(),
		WithName("/bin/sh"),
		WithVarArgs("-c", "echo out; (sleep 1; echo late) &"),
		WithBufferedStdout(),
		WithWaitDelay(0),
	)
	done := make(chan error, 1)
	begin := time.Now()
	go func() { done <- cmd.Run() }()
	select {
	case err := <-done:
		elapsed := time.Since(begin)
		require.NoError(t, err)
		assert.GreaterOrEqual(t, elapsed, time.Second, "the output is waited for to its end")
		assert.Less(t, elapsed, 3*time.Second)
		assert.Equal(t, "out\nlate\n", string(cmd.Stdout()))
	case <-time.After(10 * time.Second):
		_ = cmd.Cmd().Process.Kill()
		require.Fail(t, "the wait did not return at the end of the output")
	}
}

// With no wait delay, a cancel during the wait for the output held by a
// process the command left in its group ends the group, and the wait.
func TestACancelEndsTheWaitForTheOutputWithNoWaitDelay(t *testing.T) {
	marker := fmt.Sprintf("omtest-pgdrainnodelay-%d", os.Getpid())
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	cmd := New(
		WithContext(ctx),
		WithProcessGroup(),
		WithName("/bin/bash"),
		WithVarArgs("-c", fmt.Sprintf("echo started; (exec -a %s sleep 300) & exit 0", marker)),
		WithBufferedStdout(),
		WithWaitDelay(0),
	)
	done := make(chan error, 1)
	begin := time.Now()
	go func() { done <- cmd.Run() }()
	select {
	case err := <-done:
		assert.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Less(t, time.Since(begin), 4*time.Second, "the wait returned at the cancel")
		assert.True(t, processIsGone(marker), "the process holding the output was ended by the cancel")
	case <-time.After(15 * time.Second):
		_ = exec.Command("pkill", "-KILL", "-f", marker).Run()
		require.Fail(t, "the wait did not return at the cancel")
	}
}
