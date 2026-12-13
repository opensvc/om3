package object

import (
	"context"
	"fmt"
	"io"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/event"
	"github.com/opensvc/om3/v3/core/naming"
)

// fakeListingEvents is a stream of events ended, as the one of the daemon,
// by the cancel of the context it was opened with.
type fakeListingEvents struct {
	ctx    context.Context
	c      chan *event.Event
	closed bool
}

func (t *fakeListingEvents) Read() (*event.Event, error) {
	ctx := t.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case ev, ok := <-t.c:
		if !ok {
			return nil, io.EOF
		}
		return ev, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (t *fakeListingEvents) Close() error {
	t.closed = true
	return nil
}

func withDaemonListingEvents(t *testing.T, fn func(context.Context, naming.Path) (event.ReadCloser, error)) {
	t.Helper()
	orig := daemonListingEvents
	daemonListingEvents = fn
	t.Cleanup(func() { daemonListingEvents = orig })
}

// An action that makes an object holds until the daemon lists it: watched
// before the configuration is written, the event of the listing is not
// missed, and the wait ends on it.
func TestDaemonListingWaitsForTheEvent(t *testing.T) {
	p, err := naming.ParsePath("ns1/vol/v1")
	require.NoError(t, err)
	fake := &fakeListingEvents{c: make(chan *event.Event, 1)}
	var watched naming.Path
	withDaemonListingEvents(t, func(_ context.Context, p naming.Path) (event.ReadCloser, error) {
		watched = p
		return fake, nil
	})
	listing := WatchDaemonListing(context.Background(), p, time.Second)
	require.Equal(t, p, watched)

	done := make(chan error, 1)
	go func() { done <- listing.Wait() }()
	select {
	case err := <-done:
		t.Fatalf("the wait ended before the daemon listed the object: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	fake.c <- &event.Event{Kind: "ObjectStatusUpdated"}
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("the wait did not end on the listing of the object")
	}
	require.True(t, fake.closed, "the stream is closed once waited")
}

// The timeout bounds the wait, not the watch: an action that takes longer
// than it to write the configuration, as when it waits for a lock or for a
// pool to say its usage, still waits for the daemon to list the object.
func TestDaemonListingTimeoutStartsAtTheWait(t *testing.T) {
	p, err := naming.ParsePath("ns1/vol/v1")
	require.NoError(t, err)
	timeout := 200 * time.Millisecond
	fake := &fakeListingEvents{c: make(chan *event.Event, 1)}
	withDaemonListingEvents(t, func(ctx context.Context, _ naming.Path) (event.ReadCloser, error) {
		_, bounded := ctx.Deadline()
		require.False(t, bounded, "the stream is not bounded before the wait")
		fake.ctx = ctx
		return fake, nil
	})
	listing := WatchDaemonListing(context.Background(), p, timeout)

	// The write of the configuration, late.
	time.Sleep(2 * timeout)

	done := make(chan error, 1)
	go func() { done <- listing.Wait() }()
	select {
	case err := <-done:
		t.Fatalf("the wait ended before the daemon listed the object: %v", err)
	case <-time.After(timeout / 4):
	}
	fake.c <- &event.Event{Kind: "ObjectStatusUpdated"}
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("the wait did not end on the listing of the object")
	}
}

// The daemon listing the object while the action is still busy, as when
// another action wrote the same configuration first, is not missed: the
// wait ends at once.
func TestDaemonListingKeepsTheEventOfBeforeTheWait(t *testing.T) {
	p, err := naming.ParsePath("ns1/vol/v1")
	require.NoError(t, err)
	fake := &fakeListingEvents{c: make(chan *event.Event, 1)}
	withDaemonListingEvents(t, func(ctx context.Context, _ naming.Path) (event.ReadCloser, error) {
		fake.ctx = ctx
		return fake, nil
	})
	listing := WatchDaemonListing(context.Background(), p, 50*time.Millisecond)
	fake.c <- &event.Event{Kind: "ObjectStatusUpdated"}
	time.Sleep(100 * time.Millisecond)
	require.NoError(t, listing.Wait())
}

// A daemon that does not list the object within the timeout of the wait is
// told, naming the object and the time waited, and the stream is ended.
func TestDaemonListingWaitIsBounded(t *testing.T) {
	p, err := naming.ParsePath("ns1/vol/v1")
	require.NoError(t, err)
	fake := &fakeListingEvents{c: make(chan *event.Event)}
	withDaemonListingEvents(t, func(ctx context.Context, _ naming.Path) (event.ReadCloser, error) {
		fake.ctx = ctx
		return fake, nil
	})
	listing := WatchDaemonListing(context.Background(), p, 50*time.Millisecond)
	done := make(chan error, 1)
	go func() { done <- listing.Wait() }()
	select {
	case err := <-done:
		require.ErrorContains(t, err, "ns1/vol/v1")
		require.ErrorContains(t, err, "not listed after 50ms")
	case <-time.After(5 * time.Second):
		t.Fatal("the wait is not bounded")
	}
	require.True(t, fake.closed)
	require.Error(t, fake.ctx.Err(), "the stream is ended")
}

// With no daemon running there is nothing to wait for: the commands select
// from the configuration files then.
func TestDaemonListingDoesNotWaitWithoutDaemon(t *testing.T) {
	p, err := naming.ParsePath("ns1/vol/v1")
	require.NoError(t, err)
	withDaemonListingEvents(t, func(context.Context, naming.Path) (event.ReadCloser, error) {
		return nil, fmt.Errorf("dial unix lsnr.sock: %w", os.ErrNotExist)
	})
	require.NoError(t, WatchDaemonListing(context.Background(), p, time.Second).Wait())
}

// A stream the daemon ends before it lists the object is told, naming the
// object, for the action to warn of it: the object is made all the same.
func TestDaemonListingSaysTheObjectIsNotListed(t *testing.T) {
	p, err := naming.ParsePath("ns1/vol/v1")
	require.NoError(t, err)
	fake := &fakeListingEvents{c: make(chan *event.Event)}
	close(fake.c)
	withDaemonListingEvents(t, func(context.Context, naming.Path) (event.ReadCloser, error) {
		return fake, nil
	})
	err = WatchDaemonListing(context.Background(), p, time.Second).Wait()
	require.ErrorIs(t, err, io.EOF)
	require.ErrorContains(t, err, "ns1/vol/v1")
	require.True(t, fake.closed)

	withDaemonListingEvents(t, func(context.Context, naming.Path) (event.ReadCloser, error) {
		return nil, fmt.Errorf("401 Unauthorized")
	})
	err = WatchDaemonListing(context.Background(), p, time.Second).Wait()
	require.ErrorContains(t, err, "401")
}

// A watch closed with no wait, as when the action made nothing, closes the
// stream.
func TestDaemonListingClose(t *testing.T) {
	p, err := naming.ParsePath("ns1/vol/v1")
	require.NoError(t, err)
	fake := &fakeListingEvents{c: make(chan *event.Event)}
	withDaemonListingEvents(t, func(context.Context, naming.Path) (event.ReadCloser, error) {
		return fake, nil
	})
	WatchDaemonListing(context.Background(), p, time.Second).Close()
	require.True(t, fake.closed)
}
