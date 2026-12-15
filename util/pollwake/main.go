// Package pollwake ends a poll of a file as a context ends.
//
// A file of /proc, as /proc/self/mountinfo or /proc/mdstat, signals its
// changes with POLLPRI, which the Go runtime poller does not wait for: the
// watcher of such a file makes the poll system call itself, which a context
// can not end. A poll with a short timeout, to see the context end, wakes
// its thread several times a second for nothing. A Waker is written when
// the context ends, and a poll waits for the file and for the Waker, with no
// timeout to see the context by.
package pollwake

import "time"

// Fallback is the poll timeout a watcher with no Waker uses, to see its
// context end.
const Fallback = 300 * time.Millisecond

// Timeout returns timeout when w is a Waker, and when not the shortest of
// timeout and Fallback: a poll with no Waker returns in time to see the
// context end. A negative timeout means no timeout.
func Timeout(w *Waker, timeout time.Duration) time.Duration {
	if w != nil {
		return timeout
	}
	if timeout < 0 || timeout > Fallback {
		return Fallback
	}
	return timeout
}
