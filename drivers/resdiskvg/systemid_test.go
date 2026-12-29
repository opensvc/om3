//go:build linux

package resdiskvg

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/util/device"
)

// foreignVG is a volume group belonging to the lvm system id id.
type foreignVG struct {
	VGDriver
	id    string
	tags  []string
	err   error
	taken bool
}

func (t *foreignVG) FQN() string                                     { return "data" }
func (t *foreignVG) PVs(context.Context) (device.L, error)           { return device.L{}, nil }
func (t *foreignVG) ForeignSystemID(context.Context) (string, error) { return t.id, nil }
func (t *foreignVG) ForeignTags(context.Context) ([]string, error)   { return t.tags, nil }
func (t *foreignVG) CheckTakeSystemID(context.Context) error         { return t.err }
func (t *foreignVG) ForeignPVs(context.Context) (device.L, error) {
	return device.L{device.New("/dev/vdb")}, nil
}
func (t *foreignVG) TakeSystemID(context.Context) error {
	if t.err == nil {
		t.taken = true
	}
	return t.err
}

// plainVG is a volume group of a driver knowing no system id.
type plainVG struct{ VGDriver }

func (t plainVG) PVs(context.Context) (device.L, error) { return device.L{}, nil }

// A node that can not take the volume group says so before a failover needs
// it, and no resync lifts it.
func TestAVGThisNodeCanNotTakeBlocksTheStart(t *testing.T) {
	ctx := context.Background()
	require.Nil(t, startBlockerOf(ctx, plainVG{}))
	require.Nil(t, startBlockerOf(ctx, &foreignVG{id: "n1"}))
	blocker := startBlockerOf(ctx, &foreignVG{id: "n1", err: errors.New("no lvm system id")})
	require.NotNil(t, blocker)
	require.Equal(t, "no lvm system id", blocker.Reason)
	require.False(t, blocker.Resync)
}

// An unprovision takes the group the last active node left, but not the one
// a node still tags, whose data it would destroy.
func TestAnUnprovisionTakesAnUnusedVGOnly(t *testing.T) {
	ctx := context.Background()
	vg := &foreignVG{id: "n1"}
	require.NoError(t, TakeUnusedVG(ctx, vg))
	require.True(t, vg.taken)

	vg = &foreignVG{id: "n1", tags: []string{"n1"}}
	require.ErrorContains(t, TakeUnusedVG(ctx, vg), "vg data belongs to the lvm system id n1 and is tagged n1")
	require.False(t, vg.taken)

	require.NoError(t, TakeUnusedVG(ctx, plainVG{}))
}

// The physical volumes of a group of another node are listed: a start
// reserves them before it takes the group.
func TestThePVsOfAForeignVGAreListed(t *testing.T) {
	l, err := pvsOf(context.Background(), &foreignVG{id: "n1"})
	require.NoError(t, err)
	require.Len(t, l, 1)
	l, err = pvsOf(context.Background(), plainVG{})
	require.NoError(t, err)
	require.Empty(t, l)
}
