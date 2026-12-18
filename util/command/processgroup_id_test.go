package command_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/util/command"
)

// procState is the state of the process pid in its stat file, Z for one that
// exited and is not waited yet, and the empty string when it has none.
func procState(pid int) string {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return ""
	}
	s := string(b)
	fields := strings.Fields(s[strings.LastIndexByte(s, ')')+1:])
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

// The command of a cancelled process group is left unwaited as long as its
// group is looked at, and may be killed: it keeps its pid until then, the
// id of the group, which no new process group can take. A signal to the
// group reaches no other.
func TestTheCommandOfACancelledProcessGroupKeepsItsPidUntilTheGroupEnded(t *testing.T) {
	if _, err := os.Stat("/proc/self/stat"); err != nil {
		t.Skip("needs /proc")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	// The shell ends at once on SIGTERM, and the subshell it started a
	// second and a half later.
	script := "(trap 'sleep 1.5; exit 0' TERM; while :; do sleep 0.1; done) >/dev/null 2>&1 & exec sleep 300"
	cmd := command.New(
		command.WithContext(ctx),
		command.WithProcessGroup(),
		command.WithStopGrace(8*time.Second),
		command.WithName("/bin/bash"),
		command.WithVarArgs("-c", script),
	)
	require.NoError(t, cmd.Start())
	pid := cmd.Cmd().Process.Pid
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()

	// The group was asked to end 700ms ago: the command exited, and the
	// subshell runs its trap.
	time.Sleep(time.Second)
	assert.Equal(t, "Z", procState(pid), "the command exited and keeps its pid while its group has a process")
	assert.NoError(t, syscall.Kill(-pid, 0), "the group is there")
	select {
	case err := <-waited:
		t.Fatalf("the wait returned before the group ended: %v", err)
	default:
	}

	select {
	case err := <-waited:
		assert.ErrorIs(t, err, context.DeadlineExceeded)
	case <-time.After(5 * time.Second):
		t.Fatal("the wait did not return once the group ended")
	}
	assert.Equal(t, "", procState(pid), "the command is waited once its group ended")
	assert.ErrorIs(t, syscall.Kill(-pid, 0), syscall.ESRCH, "the group ended")
}

// A command that exits with no cancel is waited at once, the processes it
// left in its group running on: the end of its context, later, signals
// nothing.
func TestAProcessGroupOutlivingItsCommandIsLeftAlone(t *testing.T) {
	marker := fmt.Sprintf("omtest-pgalone-%d", os.Getpid())
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	cmd := command.New(
		command.WithContext(ctx),
		command.WithProcessGroup(),
		command.WithStopGrace(500*time.Millisecond),
		command.WithName("/bin/bash"),
		command.WithVarArgs("-c", fmt.Sprintf("(exec -a %s sleep 300) >/dev/null 2>&1 & exit 0", marker)),
	)
	begin := time.Now()
	require.NoError(t, cmd.Run())
	assert.Less(t, time.Since(begin), 500*time.Millisecond, "the command is waited as it exits")
	defer func() { _ = exec.Command("pkill", "-KILL", "-f", marker).Run() }()
	// The context ends, then the stop grace.
	time.Sleep(2 * time.Second)
	assert.NoError(t, exec.Command("pgrep", "-f", marker).Run(), "the process left in the group runs on")
}

const pidNamespaceEnv = "OM_TEST_COMMAND_PIDNS"

// The id of a cancelled process group that ended during the stop grace is
// not signalled once a new process group has it: the kill at the end of
// the grace is for the group of the command, or for none.
//
// The test runs itself in a pid namespace of its own, where the pid of the
// next process can be chosen, under a shell waiting the orphans.
func TestTheKillAtTheEndOfTheGraceSparesANewGroupWithTheSameID(t *testing.T) {
	if os.Getenv(pidNamespaceEnv) == "" {
		if os.Getuid() != 0 {
			t.Skip("needs root, to run in a pid namespace of its own")
		}
		if _, err := exec.LookPath("unshare"); err != nil {
			t.Skip("needs unshare, to run in a pid namespace of its own")
		}
		c := exec.Command("unshare", "--fork", "--pid", "--mount-proc", "/bin/bash", "-c", `"$0" "$@"; exit $?`,
			os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v")
		c.Env = append(os.Environ(), pidNamespaceEnv+"=1")
		b, err := c.CombinedOutput()
		t.Logf("in a pid namespace:\n%s", b)
		require.NoError(t, err)
		return
	}
	// The id freed by the group is the next pid the namespace hands out,
	// and a thread the runtime starts in the meantime takes it as well as
	// a process: the threads the test needs are started beforehand, and
	// left idle for the runtime to reuse.
	preStartThreads(32)
	const grace = 2 * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	// The shell ends at once on SIGTERM, and the subshell it started
	// 300ms later, well before the end of the grace.
	script := "(trap 'sleep 0.3; exit 0' TERM; while :; do sleep 0.1; done) >/dev/null 2>&1 & exec sleep 300"
	cmd := command.New(
		command.WithContext(ctx),
		command.WithProcessGroup(),
		command.WithStopGrace(grace),
		command.WithName("/bin/bash"),
		command.WithVarArgs("-c", script),
	)
	require.NoError(t, cmd.Start())
	pgid := cmd.Cmd().Process.Pid
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()

	// A new process group takes the id as soon as it is free.
	deadline := time.Now().Add(10 * time.Second)
	for !errors.Is(syscall.Kill(-pgid, 0), syscall.ESRCH) {
		require.True(t, time.Now().Before(deadline), "the group of the command ended")
		time.Sleep(100 * time.Microsecond)
	}
	var other *exec.Cmd
	for i := 0; i < 50 && other == nil; i++ {
		require.NoError(t, os.WriteFile("/proc/sys/kernel/ns_last_pid", []byte(strconv.Itoa(pgid-1)), 0644))
		c := exec.Command("/bin/sleep", "30")
		c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		require.NoError(t, c.Start())
		if c.Process.Pid == pgid {
			other = c
			break
		}
		_ = c.Process.Kill()
		_ = c.Wait()
	}
	if other == nil && heldByThisProcess(pgid) {
		t.Skipf("a thread of the test took the id %d before a new process group", pgid)
	}
	require.NotNil(t, other, "a new process group has the id %d", pgid)
	ended := make(chan error, 1)
	go func() { ended <- other.Wait() }()

	select {
	case err := <-ended:
		t.Fatalf("the new process group was ended by a signal for the one of the command: %v", err)
	case <-time.After(grace + time.Second):
	}
	_ = other.Process.Kill()
	<-ended
	select {
	case <-waited:
	case <-time.After(5 * time.Second):
		t.Fatal("the wait of the command did not return")
	}
}

// preStartThreads has the runtime start n threads, all locked at once, then
// releases them to its pool of idle threads.
func preStartThreads(n int) {
	var locked, done sync.WaitGroup
	release := make(chan struct{})
	locked.Add(n)
	done.Add(n)
	for i := 0; i < n; i++ {
		go func() {
			defer done.Done()
			runtime.LockOSThread()
			locked.Done()
			<-release
			runtime.UnlockOSThread()
		}()
	}
	locked.Wait()
	close(release)
	done.Wait()
}

// heldByThisProcess tells whether the id is the one of a thread of the test
// process.
func heldByThisProcess(id int) bool {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", id))
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "Tgid:"); ok {
			return strings.TrimSpace(v) == strconv.Itoa(os.Getpid())
		}
	}
	return false
}
