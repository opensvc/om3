package object

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/event"
	"github.com/opensvc/om3/v3/core/naming"
)

// DaemonListingTimeout bounds how long an action waits for the daemon of the
// node to list an object the action made, counted from the wait, which
// follows the write of the configuration file. The daemon lists it once it
// has discovered the configuration file, a watcher event away: a wait longer
// than that is a daemon that has more urgent things to do, and the action
// does not fail for it.
const DaemonListingTimeout = 10 * time.Second

// DaemonListing is the wait of an action for the daemon of the node to list
// an object the action makes, by writing its configuration file itself.
//
// The daemon learns of a configuration file it did not write from its
// filesystem watcher, which debounces the events of a file for 200ms. An
// action that makes an object and ends before that leaves a moment where
// the next command, which selects its objects through the daemon, is told
// the object does not exist: the provision of a service making the vol of
// a volume resource, then a command on the vol.
//
// The listing is what a selection needs. The instance monitor of the object,
// which an action is asked of, is not waited for: it is published after the
// first status of the instance, which waits for a slot of the runner the
// action waiting here may hold, and the daemon holds a request for an
// orchestration of an object it knows the configuration of until it is.
type DaemonListing struct {
	path    naming.Path
	timeout time.Duration
	reader  event.ReadCloser
	cancel  context.CancelFunc
	err     error
}

// daemonListingEvents opens the stream of the events saying the daemon of
// the node lists p. The daemon is asked for no duration: the stream is ended
// by the cancel of ctx, as the time the action takes to write the
// configuration file is not known when the stream is opened. It is replaced
// by the tests.
var daemonListingEvents = func(ctx context.Context, p naming.Path) (event.ReadCloser, error) {
	c, err := client.New(client.WithTimeout(0))
	if err != nil {
		return nil, err
	}
	return c.NewGetEvents().
		SetFilters([]string{"ObjectStatusUpdated,path=" + p.String()}).
		SetLimit(1).
		GetReader(ctx)
}

// WatchDaemonListing starts watching for the daemon of the node to list p.
// It is called before the configuration file of p is written, so that
// nothing happens between the write and the wait. The caller ends it with
// Wait, or with Close when it made nothing.
//
// The watch lasts as long as the action takes to write the configuration
// file: a lock to wait for, a pool to pick. The timeout is the one of Wait,
// and starts there.
//
// With no daemon running, there is nothing to wait for: the commands select
// their objects from the configuration files then.
func WatchDaemonListing(ctx context.Context, p naming.Path, timeout time.Duration) *DaemonListing {
	t := &DaemonListing{path: p, timeout: timeout}
	ctx, t.cancel = context.WithCancel(ctx)
	reader, err := daemonListingEvents(ctx, p)
	switch {
	case errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED):
		// The daemon is not running.
	case err != nil:
		t.err = err
	default:
		t.reader = reader
	}
	return t
}

// Wait holds until the daemon lists the object, for the timeout of the watch
// at most, and ends the watch. It is called once the configuration file is
// written. The error says the daemon does not list the object yet: the
// object is made all the same.
func (t *DaemonListing) Wait() error {
	defer t.Close()
	if t.err != nil {
		return fmt.Errorf("wait for the daemon to list %s: %w", t.path, t.err)
	}
	if t.reader == nil {
		return nil
	}
	var timedOut atomic.Bool
	timer := time.AfterFunc(t.timeout, func() {
		timedOut.Store(true)
		t.cancel()
	})
	defer timer.Stop()
	_, err := t.reader.Read()
	switch {
	case err == nil:
		return nil
	case timedOut.Load():
		return fmt.Errorf("wait for the daemon to list %s: not listed after %s", t.path, t.timeout)
	default:
		return fmt.Errorf("wait for the daemon to list %s: %w", t.path, err)
	}
}

// Close ends the watch, with no wait.
func (t *DaemonListing) Close() {
	if t.reader != nil {
		_ = t.reader.Close()
		t.reader = nil
	}
	t.cancel()
}
