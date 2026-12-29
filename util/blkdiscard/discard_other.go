//go:build !linux

package blkdiscard

import (
	"context"
	"errors"
)

// Discard is not supported on this system.
func Discard(_ context.Context, _ string, _ []Extent) error {
	return errors.ErrUnsupported
}
