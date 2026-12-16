// Package durationlog provides a helper to log a warning when a command runs
// longer than expected.
package durationlog

import (
	"context"
	"reflect"
	"sync/atomic"
	"time"

	"github.com/opensvc/om3/v3/util/plog"
)

type (
	// T logs a warning when the command of a loop, from its Begin to its
	// End, runs longer than a maximum duration. Its Run checks it once a
	// second.
	//
	// Begin and End are atomic stores: the loop does not wait for the
	// watcher, which reads them on its ticker. A watcher receiving the
	// command and its end on two unbuffered channels had the loop wait for
	// it twice a command, and woke it twice, for a check once a second.
	T struct {
		Log *plog.Logger

		// beganAt is the time the current command began, in unix
		// nanoseconds, and 0 when no command runs.
		beganAt atomic.Int64

		// cmd is the current command, for the warning to name it.
		cmd atomic.Pointer[cmdBox]
	}

	// cmdBox holds a command for the atomic pointer.
	cmdBox struct {
		v any
	}

	stringer interface {
		String() string
	}
)

// Begin records cmd as the command running, from now.
func (t *T) Begin(cmd any) {
	t.cmd.Store(&cmdBox{v: cmd})
	t.beganAt.Store(time.Now().UnixNano())
}

// End records that no command runs, and drops the command: the watcher of
// an idle loop would keep the last one, and what it refers to, from the
// garbage collector until the next.
func (t *T) End() {
	t.beganAt.Store(0)
	t.cmd.Store(nil)
}

// Run logs a warning, once a second until ctx ends, while the command
// running began more than maxDuration ago. desc says what the commands are.
func (t *T) Run(ctx context.Context, maxDuration time.Duration, desc string) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			t.check(now, maxDuration, desc)
		}
	}
}

// check logs the warning when the command running at now began more than
// maxDuration ago.
func (t *T) check(now time.Time, maxDuration time.Duration, desc string) {
	began := t.beganAt.Load()
	if began == 0 {
		return
	}
	box := t.cmd.Load()
	if t.beganAt.Load() != began || box == nil {
		// The command ended, or another began, while the command was
		// read: it is not the one that began at began.
		return
	}
	duration := now.Sub(time.Unix(0, began))
	if duration <= maxDuration {
		return
	}
	switch c := box.v.(type) {
	case stringer:
		t.Log.Warnf("max duration exceeded %.02fs: %s: %s", duration.Seconds(), desc, c.String())
	default:
		// A nil command has no type to name.
		name := "nil"
		if typ := reflect.TypeOf(box.v); typ != nil {
			name = typ.Name()
		}
		t.Log.Warnf("max duration exceeded %.02fs: %s: %s", duration.Seconds(), desc, name)
	}
}
