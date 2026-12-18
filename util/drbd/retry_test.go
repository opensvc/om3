package drbd

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/util/command"
)

// A command failing on a device in use is run again, each attempt a new
// command: running the same one again failed with "command: already
// started", which hid the error of the command.
func TestRetryRunsANewCommandEachAttempt(t *testing.T) {
	saved := RetryDelay
	RetryDelay = 10 * time.Millisecond
	t.Cleanup(func() { RetryDelay = saved })
	count := filepath.Join(t.TempDir(), "count")
	script := `echo x >>` + count + `; [ $(wc -l <` + count + `) -ge 3 ] || exit 11`
	newCmd := func() *command.T {
		return command.New(command.WithName("/bin/sh"), command.WithArgs([]string{"-c", script}))
	}
	require.NoError(t, retry(context.Background(), newCmd))
	b, err := os.ReadFile(count)
	require.NoError(t, err)
	require.Equal(t, "x\nx\nx\n", string(b), "three attempts")
}

// A failure that is not a device in use is returned as it is, the first
// time.
func TestRetryReturnsTheErrorOfTheCommand(t *testing.T) {
	newCmd := func() *command.T {
		return command.New(command.WithName("/bin/sh"), command.WithArgs([]string{"-c", "exit 3"}))
	}
	err := retry(context.Background(), newCmd)
	require.Error(t, err)
	require.NotContains(t, err.Error(), "already started")
}

// retryOn runs the command again while it fails with one of the given
// exit codes, and calls onRetry with each of these exit codes.
func TestRetryOnRetriesTheExitCodesGiven(t *testing.T) {
	saved := RetryDelay
	RetryDelay = 10 * time.Millisecond
	t.Cleanup(func() { RetryDelay = saved })
	count := filepath.Join(t.TempDir(), "count")
	script := `echo x >>` + count + `; [ $(wc -l <` + count + `) -ge 3 ] || exit 17`
	newCmd := func() *command.T {
		return command.New(command.WithName("/bin/sh"), command.WithArgs([]string{"-c", script}))
	}
	var retried []int
	require.NoError(t, retryOn(context.Background(), newCmd, func(exitCode int) { retried = append(retried, exitCode) }, ExitCodeDeviceInUse, ExitCodeNoUpToDateDisk))
	require.Equal(t, []int{17, 17}, retried)
}

// newDownTestCmd returns a newCmd that runs script in place of drbdadm
// down, and keeps its stderr lines in stderr, as Down does.
func newDownTestCmd(script string, stderr *[]string) func() *command.T {
	return func() *command.T {
		*stderr = (*stderr)[:0]
		return command.New(
			command.WithName("/bin/sh"),
			command.WithArgs([]string{"-c", script}),
			command.WithOnStderrLine(func(s string) { *stderr = append(*stderr, s) }),
		)
	}
}

// The kernel refuses the down with the exit code 17 while a process holds
// the device open. down runs it again, and when the refusal lasts, its
// error names the processes that the kernel listed.
func TestDownRetriesARefusedDetachAndNamesTheOpeners(t *testing.T) {
	savedDelay, savedTimeout := RetryDelay, RetryTimeout
	RetryDelay, RetryTimeout = 10*time.Millisecond, 100*time.Millisecond
	t.Cleanup(func() { RetryDelay, RetryTimeout = savedDelay, savedTimeout })
	count := filepath.Join(t.TempDir(), "count")
	script := `echo x >>` + count + `
echo "repro: State change failed: (-2) Need access to UpToDate data" >&2
echo "/dev/drbd99 open_cnt:1, writable:0; list of openers follows" >&2
echo "drbd99: dd(1234) open for 5000ms" >&2
exit 17`
	var stderr []string
	err := New("repro").down(context.Background(), newDownTestCmd(script, &stderr), &stderr)
	require.Error(t, err)
	require.Contains(t, err.Error(), "drbd repro: down:")
	require.Contains(t, err.Error(), "Need access to UpToDate data")
	require.Contains(t, err.Error(), "dd(1234)", "the opener named")
	b, readErr := os.ReadFile(count)
	require.NoError(t, readErr)
	require.Greater(t, len(b), len("x\n"), "run again")
}

// A down that the kernel refuses for a short time, as during a udev
// probe, succeeds when the device is released.
func TestDownSucceedsOnceTheDeviceIsReleased(t *testing.T) {
	saved := RetryDelay
	RetryDelay = 10 * time.Millisecond
	t.Cleanup(func() { RetryDelay = saved })
	count := filepath.Join(t.TempDir(), "count")
	script := `echo x >>` + count + `; [ $(wc -l <` + count + `) -ge 2 ] || { echo refused >&2; exit 17; }`
	var stderr []string
	require.NoError(t, New("repro").down(context.Background(), newDownTestCmd(script, &stderr), &stderr))
}

// A down failing for another reason is not run again.
func TestDownDoesNotRetryOtherFailures(t *testing.T) {
	count := filepath.Join(t.TempDir(), "count")
	script := `echo x >>` + count + `; echo "repro: No such resource" >&2; exit 10`
	var stderr []string
	err := New("repro").down(context.Background(), newDownTestCmd(script, &stderr), &stderr)
	require.ErrorContains(t, err, "No such resource")
	b, readErr := os.ReadFile(count)
	require.NoError(t, readErr)
	require.Equal(t, "x\n", string(b), "one attempt")
}

// When the context is done during the wait after a refused down, down
// returns at once, after one attempt. Its error is the one of the refused
// attempt, so it names the processes that hold the device. A canceled
// shutdown or rollback thus does not wait one more RetryDelay.
func TestDownReturnsAtOnceWhenItsContextIsDone(t *testing.T) {
	savedDelay, savedTimeout := RetryDelay, RetryTimeout
	RetryDelay, RetryTimeout = 5*time.Second, 30*time.Second
	t.Cleanup(func() { RetryDelay, RetryTimeout = savedDelay, savedTimeout })
	count := filepath.Join(t.TempDir(), "count")
	script := `echo x >>` + count + `; echo "drbd99: dd(1234) open for 5000ms" >&2; exit 17`
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	var stderr []string
	begin := time.Now()
	err := New("repro").down(ctx, newDownTestCmd(script, &stderr), &stderr)
	require.Less(t, time.Since(begin), time.Second, "not held for RetryDelay")
	require.ErrorContains(t, err, "dd(1234)", "the opener named")
	b, readErr := os.ReadFile(count)
	require.NoError(t, readErr)
	require.Equal(t, "x\n", string(b), "one attempt")
}

// retryOn takes a nil context for context.Background(), as util/command
// does: the wait between two attempts does not panic, and retryOn
// returns the error of the last attempt.
func TestRetryOnTakesANilContext(t *testing.T) {
	savedDelay, savedTimeout := RetryDelay, RetryTimeout
	RetryDelay, RetryTimeout = 10*time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { RetryDelay, RetryTimeout = savedDelay, savedTimeout })
	newCmd := func() *command.T {
		return command.New(command.WithName("/bin/sh"), command.WithArgs([]string{"-c", "exit 11"}))
	}
	//nolint:staticcheck // SA1012: the test passes a nil context on purpose
	err := retryOn(nil, newCmd, nil, ExitCodeDeviceInUse)
	require.Error(t, err)
}
