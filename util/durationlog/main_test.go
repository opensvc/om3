package durationlog

import (
	"bytes"
	"context"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"

	"github.com/opensvc/om3/v3/util/plog"
)

type namedCmd struct{}

func (namedCmd) String() string { return "the named command" }

type otherCmd struct{}

func newT() (*T, *bytes.Buffer) {
	var out bytes.Buffer
	return &T{Log: plog.NewLogger(zerolog.New(&out))}, &out
}

// A command running longer than the maximum duration is warned about, with
// its name; a command that ended, or that runs for less, is not.
func TestACommandRunningTooLongIsWarnedAbout(t *testing.T) {
	w, out := newT()
	w.Begin(namedCmd{})
	began := time.Unix(0, w.beganAt.Load())

	w.check(began.Add(time.Second), 2*time.Second, "msg")
	assert.Empty(t, out.String(), "within the maximum duration")

	w.check(began.Add(3*time.Second), 2*time.Second, "msg")
	assert.Contains(t, out.String(), "max duration exceeded 3.00s: msg: the named command")

	out.Reset()
	w.End()
	w.check(began.Add(10*time.Second), 2*time.Second, "msg")
	assert.Empty(t, out.String(), "no command runs")

	w.Begin(otherCmd{})
	w.check(time.Unix(0, w.beganAt.Load()).Add(3*time.Second), 2*time.Second, "data")
	assert.Contains(t, out.String(), "max duration exceeded 3.00s: data: otherCmd")
}

// The warning names the command running, not one that ran before it.
func TestTheWarningNamesTheCommandRunning(t *testing.T) {
	w, out := newT()
	w.Begin(namedCmd{})
	w.End()
	w.Begin(otherCmd{})
	w.check(time.Unix(0, w.beganAt.Load()).Add(time.Hour), time.Second, "msg")
	assert.Contains(t, out.String(), "msg: otherCmd")
	assert.NotContains(t, out.String(), "the named command")
}

// Begin and End do not wait for the watcher, running or not, and Run ends
// with its context.
func TestBeginAndEndDoNotWaitForTheWatcher(t *testing.T) {
	w, _ := newT()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 100000; i++ {
			w.Begin(namedCmd{})
			w.End()
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Begin and End wait for a watcher not running")
	}

	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		w.Run(ctx, time.Second, "msg")
	}()
	w.Begin(namedCmd{})
	w.End()
	cancel()
	select {
	case <-ended:
	case <-time.After(time.Second):
		t.Fatal("Run did not end with its context")
	}
}

// A nil command running too long is warned about as any other, with no
// type to name.
func TestANilCommandRunningTooLongIsWarnedAbout(t *testing.T) {
	w, out := newT()
	w.Begin(nil)
	assert.NotPanics(t, func() {
		w.check(time.Unix(0, w.beganAt.Load()).Add(3*time.Second), 2*time.Second, "msg")
	})
	assert.Contains(t, out.String(), "max duration exceeded 3.00s: msg: nil")
}

// The command that ended is not kept: the last publication of an idle bus
// is not held by its watcher.
func TestTheCommandThatEndedIsNotKept(t *testing.T) {
	w, out := newT()
	w.Begin(namedCmd{})
	assert.NotNil(t, w.cmd.Load())
	w.End()
	assert.Nil(t, w.cmd.Load(), "the command is dropped at its end")
	w.check(time.Now().Add(time.Hour), time.Second, "msg")
	assert.Empty(t, out.String())
}

type longCmd struct{}

func (longCmd) String() string { return "long" }

type shortCmd struct{}

func (shortCmd) String() string { return "short" }

// The watcher checking while the commands begin and end names no short
// command with the start of another: every warning is for the long one.
func TestTheWatcherRacingTheLoopNamesNoOtherCommand(t *testing.T) {
	w, out := newT()
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for ctx.Err() == nil {
			// Only a command that began an hour before now is too long.
			w.check(time.Now().Add(-30*time.Minute), 0, "msg")
		}
	}()
	for i := 0; i < 20000; i++ {
		w.Begin(shortCmd{})
		w.End()
		// The long command began an hour ago.
		w.cmd.Store(&cmdBox{v: longCmd{}})
		w.beganAt.Store(time.Now().Add(-time.Hour).UnixNano())
		w.End()
	}
	cancel()
	wg.Wait()
	assert.NotContains(t, out.String(), "short")
}
