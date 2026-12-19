//go:build linux

package resdiskdrbd

import (
	"context"

	"github.com/opensvc/om3/v3/util/drbd"
)

// testDRBD, when a test sets it, replaces the driver that t.drbd returns.
var testDRBD DRBDDriver

func (t *T) drbd(ctx context.Context) DRBDDriver {
	if testDRBD != nil {
		return testDRBD
	}
	d := drbd.New(
		t.Res,
		drbd.WithLogger(t.Log()),
	)
	_ = d.ModProbe(ctx)
	return d
}
