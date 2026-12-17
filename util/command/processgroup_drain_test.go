package command

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/util/signalrelay"
)

// processIsGone says if no process named marker is left, looked at for a
// moment: a signal sent is given the time to end the process. A process
// left is killed.
func processIsGone(marker string) bool {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if exec.Command("pgrep", "-f", marker).Run() != nil {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = exec.Command("pkill", "-KILL", "-f", marker).Run()
	return false
}

// A command that exited, its output held open by a process it left in its
// group, is still a command run: a cancel during the wait for its output
// ends the group, as one before its exit does, and the wait returns then,
// not at the end of the wait delay with the process left running.
func TestACancelDuringTheWaitForTheOutputEndsTheGroup(t *testing.T) {
	marker := fmt.Sprintf("omtest-pgdrain-%d", os.Getpid())
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	// The shell exits at once, and the sleep it leaves holds its stdout.
	cmd := New(
		WithContext(ctx),
		WithProcessGroup(),
		WithName("/bin/bash"),
		WithVarArgs("-c", fmt.Sprintf("echo started; (exec -a %s sleep 300) & exit 0", marker)),
		WithBufferedStdout(),
		WithWaitDelay(6*time.Second),
	)
	begin := time.Now()
	err := cmd.Run()
	elapsed := time.Since(begin)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.True(t, processIsGone(marker), "the process holding the output was ended by the cancel")
	assert.Less(t, elapsed, 4*time.Second, "the wait returned at the cancel, not at the end of the wait delay")
	assert.Equal(t, "started\n", string(cmd.Stdout()))
}

// The signal relayed during the wait for the output of a command that
// exited reaches the process holding it, in the group of the command.
func TestASignalRelayedDuringTheWaitForTheOutputReachesTheGroup(t *testing.T) {
	marker := fmt.Sprintf("omtest-pgdrainrelay-%d", os.Getpid())
	ctx, stop := signalrelay.WithSignals(context.Background(), syscall.SIGUSR2)
	defer stop()
	cmd := New(
		WithName("/bin/bash"),
		WithVarArgs("-c", fmt.Sprintf("echo started; (exec -a %s sleep 300) & exit 0", marker)),
		WithSignalRelay(ctx),
		WithProcessGroup(),
		WithBufferedStdout(),
		WithWaitDelay(6*time.Second),
	)
	require.NoError(t, cmd.Start())
	time.Sleep(time.Second)
	began := time.Now()
	require.NoError(t, syscall.Kill(os.Getpid(), syscall.SIGUSR2))
	err := cmd.Wait()
	elapsed := time.Since(began)
	assert.NoError(t, err, "the command exited well before the signal")
	assert.Equal(t, 0, cmd.ExitCode())
	assert.True(t, processIsGone(marker), "the process holding the output got the signal")
	assert.Less(t, elapsed, 4*time.Second, "the wait returned as the output was let go, not at the end of the wait delay")
}

// A command that leaves a process in its group, its output let go, is
// waited at once: the process is not waited for, and runs on.
func TestAProcessLeftWithTheOutputLetGoIsNotWaitedFor(t *testing.T) {
	marker := fmt.Sprintf("omtest-pgdrainfree-%d", os.Getpid())
	cmd := New(
		WithProcessGroup(),
		WithName("/bin/bash"),
		WithVarArgs("-c", fmt.Sprintf("echo started; (exec -a %s sleep 300 >/dev/null 2>&1) & exit 0", marker)),
		WithBufferedStdout(),
		WithBufferedStderr(),
	)
	begin := time.Now()
	require.NoError(t, cmd.Run())
	assert.Less(t, time.Since(begin), 2*time.Second, "the wait returned at the exit of the command")
	assert.NoError(t, exec.Command("pgrep", "-f", marker).Run(), "the process left runs on")
	_ = exec.Command("pkill", "-KILL", "-f", marker).Run()
	assert.Equal(t, "started\n", string(cmd.Stdout()))
}

// The wait for the output of a command that exited is the wait delay, once:
// a process left holding the output, and ending on no signal, is not waited
// for twice the delay.
func TestTheWaitForTheOutputOfAProcessGroupIsTheWaitDelayOnce(t *testing.T) {
	marker := fmt.Sprintf("omtest-pgdrainonce-%d", os.Getpid())
	cmd := New(
		WithProcessGroup(),
		WithName("/bin/bash"),
		WithVarArgs("-c", fmt.Sprintf("echo started; (exec -a %s sleep 300) & exit 0", marker)),
		WithBufferedStdout(),
		WithWaitDelay(time.Second),
	)
	begin := time.Now()
	require.NoError(t, cmd.Run())
	elapsed := time.Since(begin)
	assert.GreaterOrEqual(t, elapsed, time.Second, "not cut before the delay")
	assert.Less(t, elapsed, 1900*time.Millisecond, "and not waited for twice")
	assert.NoError(t, exec.Command("pgrep", "-f", marker).Run(), "the process left runs on")
	_ = exec.Command("pkill", "-KILL", "-f", marker).Run()
	assert.Equal(t, "started\n", string(cmd.Stdout()))
}
