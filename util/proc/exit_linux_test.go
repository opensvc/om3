//go:build linux

package proc

import (
	"os/exec"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// The end of a process is told when it is killed, and not before, with a
// pidfd and on a kernel without one.
func TestExited(t *testing.T) {
	for name, open := range map[string]func(int, int) (int, error){
		"pidfd":    unix.PidfdOpen,
		"no pidfd": func(int, int) (int, error) { return -1, unix.ENOSYS },
	} {
		t.Run(name, func(t *testing.T) {
			pidfdOpen, exitPollInterval = open, 10*time.Millisecond
			t.Cleanup(func() { pidfdOpen, exitPollInterval = unix.PidfdOpen, time.Second })

			cmd := exec.Command("sleep", "60")
			require.NoError(t, cmd.Start())
			t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
			exited, err := New(cmd.Process.Pid).Exited()
			require.NoError(t, err)
			select {
			case <-exited:
				t.Fatalf("a process running is told ended")
			case <-time.After(100 * time.Millisecond):
			}

			// The process killed is not reaped yet: a zombie is ended.
			require.NoError(t, cmd.Process.Kill())
			select {
			case <-exited:
			case <-time.After(5 * time.Second):
				t.Fatalf("the end of the process killed is not told")
			}

			_ = cmd.Wait()
			exited, err = New(cmd.Process.Pid).Exited()
			require.NoError(t, err)
			select {
			case <-exited:
			default:
				assert.Fail(t, "a process gone is not told ended at once")
			}
		})
	}
}
