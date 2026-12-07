//go:build !linux

package proc

import "errors"

// Exited is not implemented out of Linux.
func (t T) Exited() (<-chan struct{}, error) {
	return nil, errors.ErrUnsupported
}
