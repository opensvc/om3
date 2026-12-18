package command

import (
	"errors"
	"os"
	"sync"
	"syscall"
	"time"
)

// processGroupState is what the cancel and the wait of a command run in a
// process group share.
//
// A signal to a process group names it by its id, the pid of the command,
// and reaches whatever group has that id when it is sent. The id is the one
// of the group of the command as long as the command is not waited: a
// process that exited keeps its pid until then, so no new process, and no
// new group, takes it. Once the command is waited, its pid is free as soon
// as the group has no process left, for a new process to take, and a new
// group with it.
//
// So every signal to the group is sent with mu held and released unset, and
// the wait sets released, with mu held, before the command is waited: no
// signal follows.
//
// The command is waited once nothing is left to signal its group for: its
// output is read to its end, or was waited for the wait delay, and a group
// asked to end has ended.
type processGroupState struct {
	mu sync.Mutex

	// released is set once the command is waited, or about to be: its
	// pid no longer names its group.
	released bool

	// asked is closed once the group was asked to end.
	asked chan struct{}

	// cancelled is set once the group was asked to end, with killed,
	// closed once the group was killed at the end of the stop grace, and
	// done, closed once the group is released.
	cancelled bool
	killed    chan struct{}
	done      chan struct{}

	// refused is set once a cancel found the command exited and its
	// group empty, and signalled nothing: os/exec has read the wait delay
	// since, and counts it from then.
	refused bool
}

// groupPollInterval is how long after the exit of a cancelled command its
// process group is looked at again, during the stop grace, a time doubled
// at each look, up to groupPollIntervalMax: reading the group of every
// process is not free.
const (
	groupPollInterval    = 50 * time.Millisecond
	groupPollIntervalMax = time.Second
)

// signalGroup sends sig to the process group of the command, pgid, unless
// the command is waited.
func (t *T) signalGroup(pgid int, sig syscall.Signal) error {
	t.pgroup.mu.Lock()
	defer t.pgroup.mu.Unlock()
	if t.pgroup.released {
		return os.ErrProcessDone
	}
	if t.groupReleasedAtExit && exitedUnreaped(pgid) {
		// The group is about to be released: see cancelGroup.
		return os.ErrProcessDone
	}
	return syscall.Kill(-pgid, sig)
}

// cancelGroup is the cancel of a command run in a process group: the group
// is asked to end, and killed at the end of the stop grace.
func (t *T) cancelGroup() error {
	if t.cmd.Process == nil {
		return nil
	}
	pgid := t.cmd.Process.Pid
	g := &t.pgroup
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.released {
		// The command exited, its output read, as its context ended,
		// and is waited.
		return os.ErrProcessDone
	}
	if exitedUnreaped(pgid) && (t.groupReleasedAtExit || !groupHasOtherProcess(pgid)) {
		// The command exited by itself and left no process in its
		// group, or its group is released at its exit, which the wait
		// is about to do: the cancel has nothing to end, and the
		// command says its own result, not the end of its context.
		g.refused = true
		return os.ErrProcessDone
	}
	// The command may exit between the look above and the signal below,
	// a system call apart: the signal then succeeds on a leader not
	// waited, and the command is said ended by the cancel. Nothing tells
	// that exit from the one of a command that handled the signal and
	// exited at once, and a command its deadline ended is not to be said
	// successful: the command that exited as its deadline passed timed out.
	if t.stopGrace <= 0 {
		return t.cancelSentTo(syscall.Kill(-pgid, syscall.SIGKILL))
	}
	// os/exec kills the command itself at the end of WaitDelay, which it
	// reads after this cancel: the wait is the grace from now on, the
	// one for the output of a command that exited by itself unchanged.
	t.cmd.WaitDelay = max(t.waitDelay, t.stopGrace)
	err := syscall.Kill(-pgid, syscall.SIGTERM)
	g.cancelled = true
	close(g.asked)
	g.killed = make(chan struct{})
	g.done = make(chan struct{})
	go t.killGroupAfterGrace(pgid)
	return t.cancelSentTo(err)
}

// cancelSentTo notes the signal of the cancel was sent to the process
// group, err being what the kill returned, and returns what os/exec is
// told: a group with no process left, out of Linux where the command is
// waited first, is a command done.
func (t *T) cancelSentTo(err error) error {
	switch {
	case err == nil:
		t.cancelSent.Store(true)
	case errors.Is(err, syscall.ESRCH):
		return os.ErrProcessDone
	}
	return err
}

// killGroupAfterGrace kills the process group pgid, asked to end, at the
// end of the stop grace, unless it is released before.
func (t *T) killGroupAfterGrace(pgid int) {
	g := &t.pgroup
	grace := time.NewTimer(t.stopGrace)
	defer grace.Stop()
	select {
	case <-g.done:
		return
	case <-grace.C:
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.released {
		killGroup(pgid)
	}
	close(g.killed)
}

// releaseGroup is called with the lock of the group held, before the
// command is waited: no signal is sent to the group from now on.
func (t *T) releaseGroup() {
	g := &t.pgroup
	if g.released {
		return
	}
	g.released = true
	if g.done != nil {
		close(g.done)
	}
}

// releaseGroupAtExit releases the process group of the command, which
// exited and is not waited, unless the cancel asked the group to end while
// the command ran, and says if it did. The copy of the output is then told
// to end with what the command wrote, see lineWriter.endCopy: the processes
// left in the group hold the output open, and are no longer waited for.
func (t *T) releaseGroupAtExit() bool {
	g := &t.pgroup
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.cancelled {
		return false
	}
	t.releaseGroup()
	ended := true
	for _, w := range []*lineWriter{t.stdoutWriter, t.stderrWriter} {
		if w != nil && !w.endCopy() {
			ended = false
		}
	}
	if !ended && !g.refused {
		// The copy can not be told to end: os/exec ends it, by closing
		// the pipes, as soon as the command is waited. A cancel that
		// found the command exited read the delay already.
		t.cmd.WaitDelay = time.Nanosecond
	}
	return ended
}

// waitOutputUnwaited returns once the output of the command, which exited
// and is not waited, is read to its end, or the group is asked to end. It
// says true if the wait delay ended first: something holds the output open.
//
// os/exec reads the output to its end too, for the wait delay, but only
// once it waited the command: the group could no longer be signalled during
// that time, the one a process the command left in its group holds its
// output for.
func (t *T) waitOutputUnwaited() bool {
	var delay <-chan time.Time
	if t.waitDelay > 0 {
		timer := time.NewTimer(t.waitDelay)
		defer timer.Stop()
		delay = timer.C
	}
	for _, w := range []*lineWriter{t.stdoutWriter, t.stderrWriter} {
		if w == nil {
			continue
		}
		select {
		case <-w.copied:
		case <-t.pgroup.asked:
			return false
		case <-delay:
			return true
		}
	}
	return false
}

// waitInGroup waits the command run in a process group.
//
// The exit of the command is seen first, and the command left unwaited
// while its output is read, for the wait delay at most: a process it left
// in its group, holding its output, is one a cancel ends and a relayed
// signal reaches, as before the exit. A group asked to end by the cancel is
// then looked at until it has no other process left, or is killed at the
// end of the stop grace, and the command is waited then. The command is
// over when its group is, as the process waiting may exit next, and the
// kill at the end of the grace with it.
//
// A command that exits with no cancel is waited once its output is read,
// and the processes it left in its group run on: nothing signals them
// later.
//
// With WithGroupReleasedAtExit, the group is released as the exit of the
// command is seen, and the output is not waited for: a cancel finding the
// command exited is refused from the exit on, see cancelGroup, so the
// processes left in the group are signalled by nothing.
func (t *T) waitInGroup() error {
	g := &t.pgroup
	pgid := t.cmd.Process.Pid
	var (
		waited  bool
		waitErr error
		held    bool
	)
	wait := func() error {
		if !waited {
			waited = true
			waitErr = t.cmd.Wait()
		}
		return waitErr
	}
	exitErr := waitExitUnreaped(pgid)
	switch {
	case errors.Is(exitErr, errors.ErrUnsupported):
		// The exit can not be seen with the command left unwaited,
		// here: the command is waited, and its group looked at by its
		// id, which is its own as long as it has a process. No signal
		// reaches the group while the output is read.
		_ = wait()
	case exitErr == nil && t.groupReleasedAtExit:
		// The group is released, or was asked to end: the output is
		// waited for in neither case, but the time its copy takes to
		// end with what the command wrote.
		if t.releaseGroupAtExit() {
			_ = t.waitOutputUnwaited()
		}
	case exitErr == nil:
		held = t.waitOutputUnwaited()
	}
	g.mu.Lock()
	if !g.cancelled || (exitErr != nil && !waited) {
		if held && !g.refused {
			// The output was waited for the whole delay: os/exec,
			// which counts it from the wait of the command, is left
			// none. The cancel reads the delay after it took the
			// lock, to find the group released. A cancel refused
			// before read it already: os/exec then ends the wait
			// for the output a wait delay after that cancel.
			t.cmd.WaitDelay = time.Nanosecond
		}
		t.releaseGroup()
		g.mu.Unlock()
		return wait()
	}
	killed := g.killed
	g.mu.Unlock()
	interval := groupPollInterval
	poll := time.NewTimer(interval)
	defer poll.Stop()
	for ended := false; !ended && groupHasOtherProcess(pgid); {
		select {
		case <-killed:
			ended = true
		case <-poll.C:
			interval = min(2*interval, groupPollIntervalMax)
			poll.Reset(interval)
		}
	}
	g.mu.Lock()
	t.releaseGroup()
	g.mu.Unlock()
	return wait()
}
