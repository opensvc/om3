//go:build linux

package pollwake

import (
	"context"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// pollUntil polls until the file or the Waker is signalled, as the watchers do
// in their loop: a signal, as the ones the Go runtime preempts its goroutines
// with, ends a poll before anything is, with nothing to say.
func pollUntil(fd int, w *Waker) (fired, woken bool, err error) {
	for !fired && !woken && err == nil {
		fired, woken, err = PollPri(fd, w, -1)
	}
	return fired, woken, err
}

// A poll with no timeout ends as its context does, and one with a timeout
// ends at it with nothing to say.
func TestAPollEndsWithItsContext(t *testing.T) {
	r, wr, err := os.Pipe()
	require.NoError(t, err)
	defer func() { _ = r.Close(); _ = wr.Close() }()

	ctx, cancel := context.WithCancel(context.Background())
	w, err := New(ctx)
	require.NoError(t, err)
	defer w.Close()

	fired, woken, err := PollPri(int(r.Fd()), w, 20*time.Millisecond)
	require.NoError(t, err)
	assert.False(t, fired)
	assert.False(t, woken)

	time.AfterFunc(50*time.Millisecond, cancel)
	begin := time.Now()
	fired, woken, err = pollUntil(int(r.Fd()), w)
	require.NoError(t, err)
	assert.False(t, fired)
	assert.True(t, woken)
	assert.Less(t, time.Since(begin), 2*time.Second)
}

// A signal ends a poll with no timeout, with nothing to say and no error: its
// caller polls again, where an error would end the watch of the file.
func TestASignalEndsAPollWithNothingToSay(t *testing.T) {
	r, wr, err := os.Pipe()
	require.NoError(t, err)
	defer func() { _ = r.Close(); _ = wr.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	w, err := New(ctx)
	require.NoError(t, err)
	defer w.Close()

	// The signal goes to the thread polling, the goroutine staying on it,
	// again until the poll ends: one sent before the poll starts ends none.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	tid := unix.Gettid()
	polled := make(chan struct{})
	signaled := make(chan struct{})
	go func() {
		defer close(signaled)
		for {
			select {
			case <-polled:
				return
			case <-time.After(5 * time.Millisecond):
				_ = unix.Tgkill(unix.Getpid(), tid, unix.SIGURG)
			}
		}
	}()
	fired, woken, err := PollPri(int(r.Fd()), w, -1)
	close(polled)
	<-signaled
	require.NoError(t, err)
	assert.False(t, fired)
	assert.False(t, woken, "the signal ends the poll, not the end of the context")
}

// A context ended before the poll starts ends it at once.
func TestAPollStartedAfterItsContextEndsReturnsAtOnce(t *testing.T) {
	r, wr, err := os.Pipe()
	require.NoError(t, err)
	defer func() { _ = r.Close(); _ = wr.Close() }()

	ctx, cancel := context.WithCancel(context.Background())
	w, err := New(ctx)
	require.NoError(t, err)
	defer w.Close()
	cancel()
	require.Eventually(t, func() bool {
		_, woken, err := PollPri(int(r.Fd()), w, -1)
		return err == nil && woken
	}, 2*time.Second, time.Millisecond)
}

// A Waker closed before its context ends writes nothing later.
func TestAWakerClosedFirstWritesNothing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	w, err := New(ctx)
	require.NoError(t, err)
	w.Close()
	cancel()
}

// With no Waker, a poll waits for the file up to the fallback timeout.
func TestAPollWithNoWakerReturnsAtTheFallback(t *testing.T) {
	r, wr, err := os.Pipe()
	require.NoError(t, err)
	defer func() { _ = r.Close(); _ = wr.Close() }()

	begin := time.Now()
	fired, woken, err := PollPri(int(r.Fd()), nil, -1)
	require.NoError(t, err)
	assert.False(t, fired)
	assert.False(t, woken)
	assert.Less(t, time.Since(begin), 2*Fallback)
	assert.Equal(t, 10*time.Second, Timeout(&Waker{}, 10*time.Second))
	assert.Equal(t, Fallback, Timeout(nil, 10*time.Second))
	assert.Equal(t, 20*time.Millisecond, Timeout(nil, 20*time.Millisecond))
}
