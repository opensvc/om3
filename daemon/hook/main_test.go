package hook

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/pubsub"
)

type hookRun struct {
	t       *testing.T
	m       *Manager
	ctx     context.Context
	out     string
	args    []string
	running atomic.Bool
}

// newHookRun returns a hook whose command appends a line to a file, then
// runs as long as the command given.
func newHookRun(t *testing.T, ctx context.Context, then string) *hookRun {
	out := filepath.Join(t.TempDir(), "out")
	return &hookRun{
		t:    t,
		m:    &Manager{log: plog.NewDefaultLogger()},
		ctx:  ctx,
		out:  out,
		args: []string{"/bin/sh", "-c", "echo run >>" + out + "; " + then},
	}
}

func (h *hookRun) runs() int {
	b, _ := os.ReadFile(h.out)
	return strings.Count(string(b), "run")
}

// listen runs the hook loop on a subscription of its own, whose channel is
// not buffered: a send returns once the loop took the event.
func (h *hookRun) listen() (chan any, chan bool) {
	c := make(chan any)
	done := make(chan bool, 1)
	go func() {
		done <- h.m.hookLoop(h.ctx, &pubsub.Subscription{C: c}, &h.running, "test", []string{"NodeFrozen"}, h.args)
	}()
	return c, done
}

func (h *hookRun) waitRuns(n int) {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for h.runs() != n {
		if time.Now().After(deadline) {
			h.t.Fatalf("the command ran %d times, expected %d", h.runs(), n)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A command still running when the bus closes the subscription is not
// doubled by the first event of the next subscription, and is killed with
// the hook.
func TestACommandRunningIsNotDoubledWhenTheHookListensAgain(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := newHookRun(t, ctx, "exec sleep 30")

	c, done := h.listen()
	c <- &msgbus.NodeFrozen{}
	h.waitRuns(1)
	close(c)
	if closed := <-done; !closed {
		t.Fatalf("hookLoop returned false on a closed subscription")
	}

	c, done = h.listen()
	c <- &msgbus.NodeFrozen{}
	// taken: the first event is handled
	c <- &msgbus.NodeFrozen{}
	time.Sleep(200 * time.Millisecond)
	if n := h.runs(); n != 1 {
		t.Fatalf("the command ran %d times at once, expected 1", n)
	}
	cancel()
	if closed := <-done; closed {
		t.Fatalf("hookLoop returned true on a done context")
	}
	deadline := time.Now().Add(5 * time.Second)
	for h.running.Load() {
		if time.Now().After(deadline) {
			t.Fatalf("the command was not killed with the hook context")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// The audit events the hook subscribes to for its own log run no command.
func TestTheAuditEventsRunNoCommand(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := newHookRun(t, ctx, "true")

	c, done := h.listen()
	for _, ev := range []any{&msgbus.AuditStart{}, &msgbus.AuditStop{}} {
		c <- ev
		// a command started has written its line by then
		time.Sleep(300 * time.Millisecond)
		if n := h.runs(); n != 0 {
			t.Fatalf("the command ran on %T", ev)
		}
	}
	c <- &msgbus.NodeFrozen{}
	h.waitRuns(1)
	cancel()
	<-done
}
