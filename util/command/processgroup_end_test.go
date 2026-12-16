package command_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/opensvc/om3/v3/util/command"
)

// The wait of a cancelled process group returns once the group ended, not
// when its command did: a process the command started that takes its time
// to end on SIGTERM is waited, and no kill is left pending for the id of a
// group that is gone, which a new group may have.
func TestTheWaitOfACancelledProcessGroupReturnsWhenTheGroupEnded(t *testing.T) {
	marker := t.TempDir() + "/ended"
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	// The shell ends at once on SIGTERM, and the subshell it started a
	// second later, its trap run.
	script := fmt.Sprintf("(trap 'sleep 1; touch %s; exit 0' TERM; while :; do sleep 0.1; done) & exec sleep 300", marker)
	cmd := command.New(
		command.WithContext(ctx),
		command.WithProcessGroup(),
		command.WithStopGrace(8*time.Second),
		command.WithName("/bin/bash"),
		command.WithVarArgs("-c", script),
	)
	begin := time.Now()
	assert.Error(t, cmd.Run())
	elapsed := time.Since(begin)
	assert.FileExists(t, marker, "the process the command started ended before the wait returned")
	assert.Less(t, elapsed, 5*time.Second, "the wait returned when the group ended, before the end of the grace")
}

// A process of a cancelled group that ignores SIGTERM is killed before the
// wait returns, the command itself ended on SIGTERM or not: the process
// waiting may exit next, and a kill left to a timer would go with it.
func TestTheWaitOfACancelledProcessGroupLeavesNoProcess(t *testing.T) {
	marker := fmt.Sprintf("omtest-pgleft-%d", os.Getpid())
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	script := fmt.Sprintf("(trap '' TERM; exec -a %s sleep 300) & exec sleep 300", marker)
	cmd := command.New(
		command.WithContext(ctx),
		command.WithProcessGroup(),
		command.WithStopGrace(2*time.Second),
		command.WithName("/bin/bash"),
		command.WithVarArgs("-c", script),
	)
	assert.Error(t, cmd.Run())
	// The kill is sent: the process is given a moment to die of it.
	time.Sleep(200 * time.Millisecond)
	if exec.Command("pgrep", "-f", marker).Run() == nil {
		_ = exec.Command("pkill", "-KILL", "-f", marker).Run()
		assert.Fail(t, "a process of the group ran on after the wait returned")
	}
}
