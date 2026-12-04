//go:build linux

package resdiskvg

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// importingVG is a volume group importing its devices, recording the calls.
type importingVG struct {
	VGDriver
	calls *[]string
}

func (t importingVG) ImportDevices(context.Context) error {
	*t.calls = append(*t.calls, "import")
	return nil
}

// A start reserving the devices of a volume group rescans them first, the
// lvm hints of the node possibly never having listed the volume group: the
// physical volumes are listed after. A start reserving nothing does not.
func TestTheDevicesOfAReservedVGAreRescannedBeforeTheReservation(t *testing.T) {
	ctx := context.Background()
	var calls []string
	vg := importingVG{calls: &calls}
	rescan := func() error {
		calls = append(calls, "rescan")
		return nil
	}
	require.NoError(t, importDevicesOf(ctx, vg, true, rescan))
	assert.Equal(t, []string{"rescan", "import"}, calls)

	calls = nil
	require.NoError(t, importDevicesOf(ctx, vg, false, rescan))
	assert.Equal(t, []string{"import"}, calls)

	calls = nil
	err := importDevicesOf(ctx, vg, true, func() error { return errors.New("pvscan: exit 5") })
	assert.ErrorContains(t, err, "rescan the physical volumes before reserving them: pvscan: exit 5")
	assert.Empty(t, calls, "no reservation on the word of a failed scan")
}
