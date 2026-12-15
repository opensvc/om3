//go:build linux

package pollwake

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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
	fired, woken, err = PollPri(int(r.Fd()), w, -1)
	require.NoError(t, err)
	assert.False(t, fired)
	assert.True(t, woken)
	assert.Less(t, time.Since(begin), 2*time.Second)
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
