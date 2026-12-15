package durationlog

import (
	"bytes"
	"context"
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
