//go:build linux

package pollwake

import (
	"context"
	"errors"
	"time"

	"golang.org/x/sys/unix"
)

// Waker is an eventfd written when its context ends.
type Waker struct {
	fd   int
	stop func()
}

// New returns a Waker of ctx. Its Close releases it.
func New(ctx context.Context) (*Waker, error) {
	fd, err := unix.Eventfd(0, unix.EFD_CLOEXEC|unix.EFD_NONBLOCK)
	if err != nil {
		return nil, err
	}
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(done)
		one := [8]byte{1}
		_, _ = unix.Write(fd, one[:])
	})
	w := &Waker{fd: fd}
	w.stop = func() {
		if !stop() {
			// The write runs or ran: wait for it, as the number of
			// the descriptor can be given again once it is closed.
			<-done
		}
	}
	return w, nil
}

// Close releases the Waker. Its context ending later writes nothing.
func (w *Waker) Close() {
	if w == nil {
		return
	}
	w.stop()
	_ = unix.Close(w.fd)
}

// PollPri waits up to timeout, for ever when negative, for the file of fd
// to signal a priority or an error condition, or for the Waker w to be
// written, and says which. With no Waker, it waits for the file only, up to
// Timeout(nil, timeout).
//
// A signal ends the wait early, with neither said and no error, as the ones
// the Go runtime preempts its goroutines with: the caller polls again.
func PollPri(fd int, w *Waker, timeout time.Duration) (fired, woken bool, err error) {
	timeout = Timeout(w, timeout)
	ms := -1
	if timeout >= 0 {
		ms = int(timeout.Milliseconds())
	}
	pfd := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLPRI}}
	if w != nil {
		pfd = append(pfd, unix.PollFd{Fd: int32(w.fd), Events: unix.POLLIN})
	}
	n, err := unix.Poll(pfd, ms)
	if errors.Is(err, unix.EINTR) {
		return false, false, nil
	}
	if err != nil || n == 0 {
		return false, false, err
	}
	fired = pfd[0].Revents&(unix.POLLPRI|unix.POLLERR) != 0
	woken = w != nil && pfd[1].Revents != 0
	return fired, woken, nil
}
