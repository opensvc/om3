//go:build !linux

package resdiskdisk

import (
	"context"

	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/util/device"
)

func (t *T) Status(ctx context.Context) status.T {
	return status.NotApplicable
}

func (t *T) ExposedDevices(ctx context.Context) device.L {
	l := make(device.L, 0)
	return l
}

func (t *T) kernelDevices() device.L {
	return device.L{}
}

func (t *T) unconfigure(_ context.Context) error {
	return nil
}
func (t *T) configure(_ context.Context, force forceMode) error {
	return nil
}
