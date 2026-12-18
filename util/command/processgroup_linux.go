//go:build linux

package command

import (
	"bytes"
	"errors"
	"os"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

// exitSeenUnreaped says the exit of a command is seen with the command left
// to be waited, see waitExitUnreaped.
const exitSeenUnreaped = true

// waitExitUnreaped returns once the child process pid exited, and leaves it
// to be waited: it keeps its pid until then.
func waitExitUnreaped(pid int) error {
	for {
		var info unix.Siginfo
		err := unix.Waitid(unix.P_PID, pid, &info, unix.WEXITED|unix.WNOWAIT, nil)
		if !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}

// exitedUnreaped says if the child process pid exited and is not waited.
func exitedUnreaped(pid int) bool {
	for {
		var info unix.Siginfo
		err := unix.Waitid(unix.P_PID, pid, &info, unix.WEXITED|unix.WNOHANG|unix.WNOWAIT, nil)
		if !errors.Is(err, unix.EINTR) {
			// The kernel sets the signal only when it found the
			// child exited.
			return err == nil && info.Signo == int32(unix.SIGCHLD)
		}
	}
}

// groupHasOtherProcess says if the process group pgid has a process other
// than its leader, an exited one not waited yet among them, as /proc shows
// them.
//
// A signal sent to the group can not say so: it reaches the leader, exited
// and not waited, and succeeds. It says true when /proc can not tell, as
// one that is not the one of this pid namespace, where the leader is not
// found: the group is then given the whole stop grace. A process forked
// while the directory is read may be missed, so a group is said empty by
// two readings in a row.
func groupHasOtherProcess(pgid int) bool {
	if id, err := processGroupOf(strconv.Itoa(pgid)); err != nil || id != pgid {
		return true
	}
	leader := strconv.Itoa(pgid)
	for i := 0; i < 2; i++ {
		d, err := os.Open("/proc")
		if err != nil {
			return true
		}
		names, err := d.Readdirnames(-1)
		_ = d.Close()
		if err != nil {
			return true
		}
		for _, name := range names {
			if name == leader || name[0] < '0' || name[0] > '9' {
				continue
			}
			if id, err := processGroupOf(name); err == nil && id == pgid {
				return true
			}
		}
	}
	return false
}

// processGroupOf returns the process group id of the process pid, read from
// its stat file: the third field after the command name, which is between
// parentheses and may contain any character.
func processGroupOf(pid string) (int, error) {
	f, err := os.Open("/proc/" + pid + "/stat")
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	// The fields read are the first ones: the file is not read whole.
	var buf [512]byte
	n, err := f.Read(buf[:])
	if n == 0 {
		return 0, err
	}
	b := buf[:n]
	i := bytes.LastIndexByte(b, ')')
	if i < 0 {
		return 0, errors.New("unexpected stat format")
	}
	fields := bytes.Fields(b[i+1:])
	if len(fields) < 4 {
		// The group is followed by a field at least, so it is whole.
		return 0, errors.New("unexpected stat format")
	}
	return strconv.Atoi(string(fields[2]))
}

// killGroup kills the process group pgid, whose leader is not waited: the
// id is the one of its group.
func killGroup(pgid int) {
	_ = syscall.Kill(-pgid, syscall.SIGKILL)
}
