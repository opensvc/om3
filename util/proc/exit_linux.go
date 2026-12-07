//go:build linux

package proc

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

var (
	// pidfdOpen is unix.PidfdOpen, which a test replaces to stand for a
	// kernel without it.
	pidfdOpen = unix.PidfdOpen

	// exitPollInterval is how often a process is looked for where the
	// kernel has no pidfd to tell its end.
	exitPollInterval = time.Second
)

// Exited returns a channel closed when the process ends, at once for a
// process that ended already. It is for a process that is not a child of the
// caller, whose end no wait tells.
//
// The process is held by a pidfd, which the kernel makes readable when the
// process ends: nothing is polled, and a pid given to another process after
// the end is not taken for the process still running. The kernels before
// Linux 5.3 have no pidfd: the process, named by its pid and its start time,
// is then looked for every second.
//
// The caller makes sure the pid is the one of the process it means when it
// calls, as the peer of a connection is while it waits for its answer.
func (t T) Exited() (<-chan struct{}, error) {
	done := make(chan struct{})
	fd, err := pidfdOpen(t.pid, 0)
	switch {
	case err == nil:
		f, err := pollablePidfd(fd)
		if err != nil {
			return nil, err
		}
		go func() {
			defer close(done)
			defer func() { _ = f.Close() }()
			waitReadable(f)
		}()
		return done, nil
	case errors.Is(err, unix.ESRCH):
		close(done)
		return done, nil
	case !errors.Is(err, unix.ENOSYS):
		return nil, err
	}
	startTime, err := t.StartTime()
	if errors.Is(err, os.ErrNotExist) {
		close(done)
		return done, nil
	} else if err != nil {
		return nil, err
	}
	go func() {
		defer close(done)
		for t.RunsSince(startTime) {
			time.Sleep(exitPollInterval)
		}
	}()
	return done, nil
}

// pollablePidfd returns the pidfd as a file the runtime poller waits on, so
// a process watched costs a goroutine parked, not a thread blocked in poll.
func pollablePidfd(fd int) (*os.File, error) {
	if err := unix.SetNonblock(fd, true); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	return os.NewFile(uintptr(fd), "pidfd"), nil
}

// waitReadable returns when f is readable, which is when the process of a
// pidfd ends.
//
// A file the runtime poller does not take is waited on in poll, a thread
// blocked: the error of the poller returned as the end of the process would
// tell ended a process still running.
func waitReadable(f *os.File) {
	readable := func(fd uintptr, timeout int) bool {
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		for {
			n, err := unix.Poll(fds, timeout)
			if errors.Is(err, unix.EINTR) {
				continue
			}
			return n > 0
		}
	}
	rc, err := f.SyscallConn()
	if err != nil {
		return
	}
	if err := rc.Read(func(fd uintptr) bool { return readable(fd, 0) }); err != nil {
		_ = rc.Control(func(fd uintptr) { readable(fd, -1) })
	}
}
