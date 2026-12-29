package vpath

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/status"
)

// A resource in a passive role holds its device, as a secondary drbd. A volume
// is standby with its filesystem not mounted: its paths are not there.
func TestAccessible(t *testing.T) {
	for avail, want := range map[status.T]bool{
		status.Up:            true,
		status.NotApplicable: true,
		status.Standby:       true,
		status.Down:          false,
		status.Warn:          false,
		status.Undef:         false,
	} {
		assert.Equal(t, want, accessible(fakeResource{}, avail), avail.String())
	}
	assert.False(t, accessible(fakeVolume{}, status.Standby), "a volume standby")
	assert.True(t, accessible(fakeVolume{}, status.Up), "a volume up")
}

func TestErrAccessSaysTheAvail(t *testing.T) {
	assert.Equal(t, "resource is not accessible: volume#0 is avail standby",
		ErrAccess{RID: "volume#0", Avail: status.Standby}.Error())
	assert.Equal(t, "vol is not accessible: test/vol/data is avail down",
		ErrAccess{Path: naming.Path{Namespace: "test", Kind: naming.KindVol, Name: "data"}, Avail: status.Down}.Error())
}

type fakeVolume struct{ fakeResource }

func (fakeVolume) Volume() (object.Vol, error) { return nil, errors.New("no vol") }

// A container mounts a path in a volume up, and refuses one in a volume
// standby, as the one of a drbd pool on a passive node: its filesystem is not
// mounted.
func TestResolveAVolumeOnStandbyDisks(t *testing.T) {
	ctx := context.Background()
	o := fakeObject{
		"volume#0": fakeVolume{fakeResource{head: "/srv/vm-data.test.vol.c1", avail: status.Up}},
		"volume#1": fakeVolume{fakeResource{head: "/srv/vm-cfg.test.vol.c1", avail: status.Standby}},
	}
	got, err := Resolve(ctx, "volume#0:/d", "test", o)
	require.NoError(t, err)
	assert.Equal(t, "/srv/vm-data.test.vol.c1/d", got.HostPath)

	_, err = Resolve(ctx, "volume#1:/d", "test", o)
	var errAccess ErrAccess
	require.True(t, errors.As(err, &errAccess), "the filesystem is not mounted: %v", err)
	assert.ErrorContains(t, err, "is avail standby")
}
