//go:build linux

package resdisklv

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

type filteredLV struct {
	LVDriver
	active bool
	calls  []string
}

func (t *filteredLV) IsActive(context.Context) (bool, error) { return t.active, nil }

func (t *filteredLV) Activate(context.Context) error {
	t.calls = append(t.calls, "activate")
	return nil
}

func (t *filteredLV) ActivateToWipe(context.Context) error {
	t.calls = append(t.calls, "activate to wipe")
	return nil
}

// The volume of a stopped instance is activated around the activation filter
// of the node, which its volume group, no longer tagged, does not pass: it
// would be removed unwiped. An active one is left as it is.
func TestAVolumeIsActivatedAroundTheFilterToWipeIt(t *testing.T) {
	lv := &filteredLV{}
	(&T{}).activateToWipe(context.Background(), lv)
	require.Equal(t, []string{"activate to wipe"}, lv.calls)

	lv = &filteredLV{active: true}
	(&T{}).activateToWipe(context.Background(), lv)
	require.Empty(t, lv.calls)
}
