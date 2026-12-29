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
func (t *foreignVG) Tags(context.Context) ([]string, error)          { return nil, nil }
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
type plainVG struct {
	VGDriver
	tags []string
}

func (t plainVG) FQN() string                            { return "data" }
func (t plainVG) PVs(context.Context) (device.L, error)  { return device.L{}, nil }
func (t plainVG) Tags(context.Context) ([]string, error) { return t.tags, nil }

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
	require.NoError(t, TakeUnusedVG(ctx, vg, nil))
	require.True(t, vg.taken)

	vg = &foreignVG{id: "n1", tags: []string{"n1"}}
	require.ErrorContains(t, TakeUnusedVG(ctx, vg, nil), "vg data belongs to the lvm system id n1 and is tagged n1")
	require.False(t, vg.taken)

	require.NoError(t, TakeUnusedVG(ctx, plainVG{}, nil))
}

// nodesObject is an object with an instance on nodes, drpnodes and encapnodes.
type nodesObject struct{ nodes, drpnodes, encapnodes []string }

func (t nodesObject) Nodes() ([]string, error)      { return t.nodes, nil }
func (t nodesObject) DRPNodes() ([]string, error)   { return t.drpnodes, nil }
func (t nodesObject) EncapNodes() ([]string, error) { return t.encapnodes, nil }

// An unprovision leaves a group this node sees, with no system id, when another
// node of the object has it tagged. The tag of this node, whose vg resource is
// stopped after its volumes are removed, and the tags of the sysadmin do not
// count.
func TestAnUnprovisionLeavesAVGAnotherNodeTags(t *testing.T) {
	ctx := context.Background()
	me := hostTag()
	others, err := OtherNodes(nodesObject{nodes: []string{me, "n1"}, drpnodes: []string{"n2"}, encapnodes: []string{"n3", "n1"}})
	require.NoError(t, err)
	require.Equal(t, []string{"n1", "n2", "n3"}, others)

	for _, tags := range [][]string{{"n1"}, {"local", "n2"}} {
		require.ErrorContains(t, TakeUnusedVG(ctx, plainVG{tags: tags}, others), "vg data is tagged "+tags[len(tags)-1])
	}
	for _, tags := range [][]string{nil, {""}, {me}, {"local"}, {"n10"}} {
		require.NoError(t, TakeUnusedVG(ctx, plainVG{tags: tags}, others), "%v", tags)
	}

	others, err = OtherNodes(nil)
	require.NoError(t, err)
	require.Empty(t, others)
}

// hiddenVG is a volume group a lvm devices file hides until its devices are
// imported: of this node when id is empty, of another one else.
type hiddenVG struct {
	foreignVG
	importErr error
	visible   bool
	imports   int

	// onDisk and listErr are what ExistsHidden answers.
	onDisk  bool
	listErr error
}

func (t *hiddenVG) ExistsHidden(context.Context) (bool, error) { return t.onDisk, t.listErr }

func (t *hiddenVG) Exists(context.Context) (bool, error) { return t.visible && t.id == "", nil }
func (t *hiddenVG) ForeignSystemID(context.Context) (string, error) {
	if !t.visible {
		return "", nil
	}
	return t.id, nil
}
func (t *hiddenVG) ForeignTags(context.Context) ([]string, error) {
	if !t.visible {
		return nil, nil
	}
	return t.tags, nil
}
func (t *hiddenVG) ImportDevices(context.Context) error {
	t.imports++
	t.visible = t.importErr == nil
	return t.importErr
}

// An unprovision looks for a group its node does not see behind the lvm
// devices file, rather than take it as removed. It imports nothing for a group
// it sees. A failed import is not an error for a group that is gone, and is one
// for a group still on its disks, or when that is unknown.
func TestAnUnprovisionImportsAHiddenVG(t *testing.T) {
	ctx := context.Background()

	vg := &hiddenVG{}
	require.NoError(t, TakeUnusedVG(ctx, vg, nil))
	require.True(t, vg.visible)

	vg = &hiddenVG{foreignVG: foreignVG{id: "n1", tags: []string{"n1"}}}
	require.ErrorContains(t, TakeUnusedVG(ctx, vg, nil), "is tagged n1")
	require.Equal(t, 1, vg.imports)
	require.False(t, vg.taken)

	for _, id := range []string{"", "n1"} {
		vg = &hiddenVG{foreignVG: foreignVG{id: id}, visible: true}
		require.NoError(t, TakeUnusedVG(ctx, vg, nil))
		require.Zero(t, vg.imports)
	}

	importErr := errors.New("vgimportdevices data error 5")
	vg = &hiddenVG{importErr: importErr}
	require.NoError(t, TakeUnusedVG(ctx, vg, nil))
	require.Equal(t, 1, vg.imports)

	vg = &hiddenVG{importErr: importErr, onDisk: true}
	err := TakeUnusedVG(ctx, vg, nil)
	require.ErrorIs(t, err, importErr)
	require.ErrorContains(t, err, "vg data is still on its disks")

	vg = &hiddenVG{importErr: importErr, listErr: errors.New("vgs error 5")}
	err = TakeUnusedVG(ctx, vg, nil)
	require.ErrorIs(t, err, importErr)
	require.ErrorContains(t, err, "vgs error 5")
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
