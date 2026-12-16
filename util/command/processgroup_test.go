package command_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/util/command"
)

// A command run in its own process group dies with the processes it started
// when its context is cancelled: a script whose child hangs holding its
// output ends at the deadline, and leaves nothing behind.
func TestAProcessGroupIsKilledAsAWholeOnCancel(t *testing.T) {
	marker := fmt.Sprintf("omtest-pgroup-%d", os.Getpid())
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	cmd := command.New(
		command.WithContext(ctx),
		command.WithProcessGroup(),
		command.WithName("/bin/bash"),
		command.WithVarArgs("-c", fmt.Sprintf("(exec -a %s sleep 300) & wait", marker)),
		command.WithBufferedStdout(),
	)
	go func() {
		// The child is up while the command hangs.
		time.Sleep(500 * time.Millisecond)
		if exec.Command("pgrep", "-f", marker).Run() != nil {
			t.Errorf("the child %s is not running", marker)
		}
	}()
	begin := time.Now()
	err := cmd.Run()
	assert.Error(t, err)
	assert.Less(t, time.Since(begin), 10*time.Second, "the command ends at its deadline")

	// The background child is gone with its group.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if exec.Command("pgrep", "-f", marker).Run() != nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = exec.Command("pkill", "-f", marker).Run()
	require.Fail(t, "the background child outlived the cancelled command")
}

// A cancelled process group is asked to end before it is killed: a script
// that ends on SIGTERM runs its trap, as a program releasing its locks, and
// ends at once, well before the stop grace.
func TestAProcessGroupIsAskedToEndBeforeItIsKilled(t *testing.T) {
	marker := t.TempDir() + "/ended"
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	cmd := command.New(
		command.WithContext(ctx),
		command.WithProcessGroup(),
		command.WithStopGrace(5*time.Second),
		command.WithName("/bin/bash"),
		command.WithVarArgs("-c", fmt.Sprintf("trap 'touch %s; exit 0' TERM; sleep 300 & wait", marker)),
	)
	begin := time.Now()
	_ = cmd.Run()
	assert.Less(t, time.Since(begin), 3*time.Second, "the command ended on SIGTERM, before the grace")
	assert.FileExists(t, marker, "the trap of SIGTERM ran")
}

// A cancelled process group that ignores SIGTERM is killed at the end of
// the stop grace, the command and the processes it started alike.
func TestAProcessGroupIgnoringTheEndIsKilledAfterTheGrace(t *testing.T) {
	marker := fmt.Sprintf("omtest-pgrace-%d", os.Getpid())
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	cmd := command.New(
		command.WithContext(ctx),
		command.WithProcessGroup(),
		command.WithStopGrace(2*time.Second),
		command.WithName("/bin/bash"),
		command.WithVarArgs("-c", fmt.Sprintf("trap '' TERM; (exec -a %s sleep 300) & while :; do sleep 0.1; done", marker)),
	)
	go func() {
		// The child runs on through the grace, SIGTERM ignored.
		time.Sleep(1500 * time.Millisecond)
		if exec.Command("pgrep", "-f", marker).Run() != nil {
			t.Errorf("the child %s did not run through the grace", marker)
		}
	}()
	begin := time.Now()
	assert.Error(t, cmd.Run())
	elapsed := time.Since(begin)
	assert.GreaterOrEqual(t, elapsed, 2*time.Second, "the command ran through the grace")
	assert.Less(t, elapsed, 5*time.Second, "the command was killed at the end of the grace")

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if exec.Command("pgrep", "-f", marker).Run() != nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = exec.Command("pkill", "-f", marker).Run()
	require.Fail(t, "the child ignoring SIGTERM outlived the grace")
}
