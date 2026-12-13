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

type fakeListingEvents struct {
	c      chan *event.Event
	closed bool
}

func (t *fakeListingEvents) Read() (*event.Event, error) {
	ev, ok := <-t.c
	if !ok {
		return nil, io.EOF
	}
	return ev, nil
}

func (t *fakeListingEvents) Close() error {
	t.closed = true
	return nil
}

func withDaemonListingEvents(t *testing.T, fn func(context.Context, naming.Path, time.Duration) (event.ReadCloser, error)) {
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
	withDaemonListingEvents(t, func(_ context.Context, p naming.Path, _ time.Duration) (event.ReadCloser, error) {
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

// With no daemon running there is nothing to wait for: the commands select
// from the configuration files then.
func TestDaemonListingDoesNotWaitWithoutDaemon(t *testing.T) {
	p, err := naming.ParsePath("ns1/vol/v1")
	require.NoError(t, err)
	withDaemonListingEvents(t, func(context.Context, naming.Path, time.Duration) (event.ReadCloser, error) {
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
	withDaemonListingEvents(t, func(context.Context, naming.Path, time.Duration) (event.ReadCloser, error) {
		return fake, nil
	})
	err = WatchDaemonListing(context.Background(), p, time.Second).Wait()
	require.ErrorIs(t, err, io.EOF)
	require.ErrorContains(t, err, "ns1/vol/v1")
	require.True(t, fake.closed)

	withDaemonListingEvents(t, func(context.Context, naming.Path, time.Duration) (event.ReadCloser, error) {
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
	withDaemonListingEvents(t, func(context.Context, naming.Path, time.Duration) (event.ReadCloser, error) {
		return fake, nil
	})
	WatchDaemonListing(context.Background(), p, time.Second).Close()
	require.True(t, fake.closed)
}
