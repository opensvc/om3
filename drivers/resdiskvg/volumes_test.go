//go:build linux

package resdiskvg

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/util/lvm2"
	"github.com/opensvc/om3/v3/util/plog"
)

// fakeObject is the object of a resource under test: its other resources.
type fakeObject struct {
	resources resource.Drivers
}

func (o fakeObject) Log() *plog.Logger                   { return plog.NewDefaultLogger() }
func (o fakeObject) VarDir() string                      { return "" }
func (o fakeObject) ResourceByID(string) resource.Driver { return nil }
func (o fakeObject) ResourcesByDrivergroups([]driver.Group) resource.Drivers {
	return o.resources
}

// fakeLV is a resource activating a logical volume.
type fakeLV struct {
	T
	vg, name string
}

func (t *fakeLV) LogicalVolume() (string, string) { return t.vg, t.name }

// fakeActivatedVG records what is activated.
type fakeActivatedVG struct {
	VGDriver
	except, names []string
	isAll         bool
}

func (vg *fakeActivatedVG) Activate(context.Context) error {
	vg.isAll = true
	return nil
}

func (vg *fakeActivatedVG) ActivateLVs(_ context.Context, names []string) error {
	vg.names = names
	return nil
}

func (vg *fakeActivatedVG) GetLVSummary(_ context.Context, except ...string) (lvm2.LVSummary, error) {
	vg.except = except
	return lvm2.LVSummary{Total: 2, Activated: 1, Inactive: []string{"logs"}}, nil
}

// The volumes other resources activate are left to them: a standby group is
// started on every node, and the volumes of a service on one.
func TestVolumesOfOthers(t *testing.T) {
	lv := func(vg, name string) *fakeLV {
		return &fakeLV{vg: vg, name: name}
	}
	disabled := lv("vg1", "disabled")
	disabled.Disable = true
	encap := lv("vg1", "encap")
	encap.Encap = true
	o := &T{VGName: "vg1"}
	require.NoError(t, o.SetRID("disk#1"))
	o.SetObject(fakeObject{resources: resource.Drivers{o, lv("vg1", "data"), lv("vg2", "other"), disabled, encap}})
	require.Equal(t, []string{"data"}, o.volumesOfOthers())
}

func TestActivate(t *testing.T) {
	ctx := context.Background()
	vg := &fakeActivatedVG{}
	require.NoError(t, activate(ctx, vg, nil))
	require.True(t, vg.isAll)

	vg = &fakeActivatedVG{}
	require.NoError(t, activate(ctx, vg, []string{"data"}))
	require.False(t, vg.isAll)
	require.Equal(t, []string{"data"}, vg.except)
	require.Equal(t, []string{"logs"}, vg.names)
}
