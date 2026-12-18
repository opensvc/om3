//go:build !linux

package command

import (
	"errors"
	"syscall"
)

// exitSeenUnreaped says the exit of a command is seen only once it is
// waited.
const exitSeenUnreaped = false

// waitExitUnreaped is not implemented: the command is waited as it exits,
// and its group looked at by its id, which a new group may have taken
// since the last look, a poll interval before at most.
func waitExitUnreaped(pid int) error {
	return errors.ErrUnsupported
}

// exitedUnreaped is not implemented: the command is waited as it exits.
func exitedUnreaped(pid int) bool {
	return false
}

// groupHasOtherProcess says if the process group pgid, its leader waited,
// has a process left.
func groupHasOtherProcess(pgid int) bool {
	return !errors.Is(syscall.Kill(-pgid, 0), syscall.ESRCH)
}

// killGroup kills the process group pgid if it has a process left: its
// leader may be waited, and the id free.
func killGroup(pgid int) {
	if groupHasOtherProcess(pgid) {
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
	}
}
