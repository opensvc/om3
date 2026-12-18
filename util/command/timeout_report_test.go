package command_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/util/command"
	"github.com/opensvc/om3/v3/util/funcopt"
)

// A command that exited by itself before its deadline, and is waited after
// it, did not time out: the cancel of the deadline found nothing to end, and
// the command says its own result, with a process group or none.
func TestACommandThatExitedBeforeItsDeadlineIsNotTimedOut(t *testing.T) {
	for name, opts := range map[string][]funcopt.O{
		"no process group": {},
		"process group":    {command.WithProcessGroup()},
	} {
		t.Run(name+"/exit 0", func(t *testing.T) {
			cmd := command.New(append(opts,
				command.WithName("/bin/sh"),
				command.WithVarArgs("-c", "exit 0"),
				command.WithTimeout(300*time.Millisecond),
			)...)
			require.NoError(t, cmd.Start())
			// The command exits at once, and the deadline passes with
			// it not waited.
			time.Sleep(800 * time.Millisecond)
			assert.NoError(t, cmd.Wait(), "the command exited 0 before its deadline")
			assert.Equal(t, 0, cmd.NormalizedExitCode())
		})
		t.Run(name+"/exit 3", func(t *testing.T) {
			cmd := command.New(append(opts,
				command.WithName("/bin/sh"),
				command.WithVarArgs("-c", "exit 3"),
				command.WithTimeout(300*time.Millisecond),
			)...)
			require.NoError(t, cmd.Start())
			time.Sleep(800 * time.Millisecond)
			err := cmd.Wait()
			var exitErr *command.ErrExitCode
			require.ErrorAs(t, err, &exitErr, "the command says its own exit code")
			assert.Equal(t, 3, exitErr.ExitCode())
			assert.NotErrorIs(t, err, context.DeadlineExceeded)
			assert.Equal(t, 3, cmd.NormalizedExitCode())
		})
	}
}

// A context cancelled once the command exited ends nothing either: os/exec
// says the error of the context for a command that exited 0 with the kill
// sent to it not waited yet, and the command exited 0.
func TestACommandThatExitedBeforeTheCancelOfItsContextIsNotCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("/bin/sh"),
		command.WithVarArgs("-c", "exit 0"),
	)
	require.NoError(t, cmd.Start())
	time.Sleep(300 * time.Millisecond)
	cancel()
	time.Sleep(300 * time.Millisecond)
	assert.NoError(t, cmd.Wait())
	assert.Equal(t, 0, cmd.NormalizedExitCode())
}

// A deadline passing while the output of a command that exited is waited
// for, held by a process out of what the cancel ends, stops nothing: the
// command exited 0 before it, and is not reported timed out with the
// process left running.
func TestADeadlineDuringTheWaitForTheOutputOfAnExitedCommandIsNotATimeout(t *testing.T) {
	if _, err := exec.LookPath("setsid"); err != nil {
		t.Skip("no setsid")
	}
	for name, opts := range map[string][]funcopt.O{
		"no process group": {},
		"process group":    {command.WithProcessGroup()},
	} {
		t.Run(name, func(t *testing.T) {
			marker := fmt.Sprintf("omtest-timeoutreport-%d-%d", os.Getpid(), len(opts))
			defer func() { _ = exec.Command("pkill", "-KILL", "-f", marker).Run() }()
			// The shell exits at once. The sleep it leaves, in a session
			// of its own, so out of its process group, holds its output.
			script := fmt.Sprintf("echo started; setsid /bin/bash -c 'exec -a %s sleep 300' & exit 0", marker)
			cmd := command.New(append(opts,
				command.WithName("/bin/bash"),
				command.WithVarArgs("-c", script),
				command.WithBufferedStdout(),
				command.WithTimeout(time.Second),
				command.WithWaitDelay(2*time.Second),
			)...)
			begin := time.Now()
			err := cmd.Run()
			elapsed := time.Since(begin)
			assert.NoError(t, err, "the command exited 0 before its deadline")
			assert.Equal(t, 0, cmd.NormalizedExitCode())
			assert.Equal(t, "started\n", string(cmd.Stdout()))
			assert.GreaterOrEqual(t, elapsed, 2*time.Second, "the output is waited for the wait delay")
			assert.Less(t, elapsed, 4*time.Second, "and no longer")
			assert.NoError(t, exec.Command("pgrep", "-f", marker).Run(), "the process left runs on")
		})
	}
}

// A command its deadline ends is reported timed out, whatever it exits
// with: killed with no process group, and on the SIGTERM its process group
// gets, handled or not.
func TestACommandEndedByItsDeadlineIsTimedOut(t *testing.T) {
	t.Run("no process group", func(t *testing.T) {
		cmd := command.New(
			command.WithName("/bin/sh"),
			command.WithVarArgs("-c", "exec sleep 30"),
			command.WithTimeout(300*time.Millisecond),
		)
		begin := time.Now()
		err := cmd.Run()
		assert.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, 137, cmd.NormalizedExitCode(), "the command was killed")
		assert.Less(t, time.Since(begin), 5*time.Second)
	})
	t.Run("process group", func(t *testing.T) {
		cmd := command.New(
			command.WithProcessGroup(),
			command.WithName("/bin/sh"),
			command.WithVarArgs("-c", "exec sleep 30"),
			command.WithTimeout(300*time.Millisecond),
		)
		begin := time.Now()
		err := cmd.Run()
		assert.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, 143, cmd.NormalizedExitCode(), "the command ended on the SIGTERM")
		assert.Less(t, time.Since(begin), 5*time.Second)
	})
	t.Run("process group, the SIGTERM handled", func(t *testing.T) {
		cmd := command.New(
			command.WithProcessGroup(),
			command.WithName("/bin/bash"),
			command.WithVarArgs("-c", "trap 'exit 0' TERM; sleep 30 & wait"),
			command.WithTimeout(500*time.Millisecond),
			command.WithIgnoredExitCodes(),
		)
		begin := time.Now()
		err := cmd.Run()
		assert.ErrorIs(t, err, context.DeadlineExceeded, "a command exiting 0 on the SIGTERM of its timeout timed out")
		assert.Equal(t, 0, cmd.NormalizedExitCode())
		assert.Less(t, time.Since(begin), 5*time.Second)
	})
	t.Run("process group, killed at once", func(t *testing.T) {
		cmd := command.New(
			command.WithProcessGroup(),
			command.WithStopGrace(0),
			command.WithName("/bin/sh"),
			command.WithVarArgs("-c", "exec sleep 30"),
			command.WithTimeout(300*time.Millisecond),
		)
		err := cmd.Run()
		assert.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, 137, cmd.NormalizedExitCode())
	})
}

// A context cancelled, rather than its deadline passed, ends the command
// with the result it had before: the exit code of the kill, not an error of
// the context.
func TestACommandEndedByTheCancelOfItsContextSaysItsExitCode(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("/bin/sh"),
		command.WithVarArgs("-c", "exec sleep 30"),
	)
	require.NoError(t, cmd.Start())
	time.Sleep(200 * time.Millisecond)
	cancel()
	err := cmd.Wait()
	var exitErr *command.ErrExitCode
	require.True(t, errors.As(err, &exitErr), "got %v", err)
	assert.Equal(t, 137, exitErr.ExitCode())
}
