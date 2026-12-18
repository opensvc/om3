//go:build linux

package resdiskdrbd

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

// fakeDRBD records the calls of the driver methods the unprovision uses.
// The other methods are not implemented: a call panics.
type fakeDRBD struct {
	DRBDDriver
	calls   []string
	downErr error
}

func (f *fakeDRBD) IsDefined(context.Context) (bool, error) {
	f.calls = append(f.calls, "IsDefined")
	return true, nil
}

func (f *fakeDRBD) Down(context.Context) error {
	f.calls = append(f.calls, "Down")
	return f.downErr
}

// The unprovision of a resource that is up runs a plain down. When the
// kernel refuses that down, as when a process holds the device open, the
// unprovision stops there and keeps the metadata and the configuration
// for a next attempt.
func TestUnprovisionStopsOnARefusedDown(t *testing.T) {
	fake := &fakeDRBD{downErr: errors.New("drbd r: down: exit status 17: open_cnt:1")}
	testDRBD = fake
	t.Cleanup(func() { testDRBD = nil })
	r := &T{Res: "r"}
	err := r.unprovisionCommon(context.Background())
	require.ErrorContains(t, err, "open_cnt:1")
	require.Equal(t, []string{"IsDefined", "Down"}, fake.calls, "no metadata wipe, no forced detach")
}
