//go:build !linux

package pollwake

import (
	"context"
	"errors"
	"time"
)

// Waker is not implemented on this system: New fails, and a watcher polls
// with the Fallback timeout.
type Waker struct{}

// New fails on this system.
func New(context.Context) (*Waker, error) {
	return nil, errors.ErrUnsupported
}

// Close does nothing.
func (w *Waker) Close() {}

// PollPri is not implemented on this system.
func PollPri(int, *Waker, time.Duration) (fired, woken bool, err error) {
	return false, false, errors.ErrUnsupported
}
