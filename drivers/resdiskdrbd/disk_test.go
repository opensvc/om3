//go:build linux

package resdiskdrbd

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeDisks makes numbers the block devices there, and named the disks the
// configuration of the resource names for this node.
func fakeDisks(t *testing.T, numbers map[string]uint64, named ...string) {
	t.Helper()
	savedDisks, savedNumber := configuredDisks, blockDeviceNumber
	t.Cleanup(func() { configuredDisks, blockDeviceNumber = savedDisks, savedNumber })
	configuredDisks = func(string) ([]string, error) { return named, nil }
	blockDeviceNumber = func(p string) (uint64, error) {
		if n, ok := numbers[p]; ok {
			return n, nil
		}
		return 0, &os.PathError{Op: "stat", Path: p, Err: os.ErrNotExist}
	}
}

// upDRBD records whether the resource is brought up.
type upDRBD struct {
	DRBDDriver
	up bool
}

func (f *upDRBD) Up(context.Context) error {
	f.up = true
	return fmt.Errorf("up")
}

// The resource is brought up on the disk of this node, whatever the path
// naming it, not on another device.
func TestUpOnAnotherDisk(t *testing.T) {
	numbers := map[string]uint64{"/dev/vg/lv": 1, "/dev/mapper/vg-lv": 1, "/dev/loop1": 2, "/dev/loop2": 3}
	cases := map[string]struct {
		disk    string
		named   []string
		refused bool
	}{
		"same path":                     {"/dev/vg/lv", []string{"/dev/vg/lv"}, false},
		"same device":                   {"/dev/vg/lv", []string{"/dev/mapper/vg-lv"}, false},
		"other device":                  {"/dev/vg/lv", []string{"/dev/loop1"}, true},
		"no such device":                {"/dev/vg/lv", []string{"/dev/loop9"}, true},
		"one of the volumes":            {"/dev/vg/lv", []string{"/dev/loop1", "/dev/vg/lv"}, false},
		"none of the volumes":           {"/dev/vg/lv", []string{"/dev/loop1", "/dev/loop2"}, true},
		"no disk keyword":               {"", []string{"/dev/loop1"}, false},
		"the device of the keyword out": {"/dev/vg/gone", []string{"/dev/loop1"}, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			fakeDisks(t, numbers, tc.named...)
			fake := &upDRBD{}
			testDRBD = fake
			t.Cleanup(func() { testDRBD = nil })
			r := &T{Res: "r", Disk: tc.disk}
			err := r.Up(context.Background())
			require.Error(t, err)
			assert.Equal(t, !tc.refused, fake.up)
			if tc.refused {
				assert.ErrorContains(t, err, tc.named[0])
				assert.ErrorContains(t, err, tc.disk)
			}
		})
	}
}

// The metadata of a device that is not the disk of this node, or can not be
// told it, is not wiped.
func TestWipeOnlyTheOwnDisk(t *testing.T) {
	ctx := context.Background()
	fakeDisks(t, map[string]uint64{"/dev/vg/lv": 1, "/dev/loop1": 2}, "/dev/loop1")
	assert.True(t, (&T{Res: "r", Disk: "/dev/loop1"}).isDiskToWipe(ctx))
	assert.True(t, (&T{Res: "r"}).isDiskToWipe(ctx), "nothing says another")
	assert.False(t, (&T{Res: "r", Disk: "/dev/vg/lv"}).isDiskToWipe(ctx))
	assert.False(t, (&T{Res: "r", Disk: "/dev/vg/gone"}).isDiskToWipe(ctx))
}

// A provision does not go on with the disk of the configuration when the one
// of this node is not known, nor in a configuration made from a template.
func TestCorrectDiskRefusals(t *testing.T) {
	ctx := context.Background()
	numbers := map[string]uint64{"/dev/vg/lv": 1, "/dev/loop1": 2}
	fakeDisks(t, numbers, "/dev/loop1")
	require.NoError(t, (&T{Res: "r", Disk: "/dev/loop1"}).correctDisk(ctx), "nothing to correct")
	require.ErrorContains(t, (&T{Res: "r", Disk: "/dev/vg/gone"}).correctDisk(ctx), "/dev/vg/gone")
	require.ErrorContains(t, (&T{Res: "r", Disk: "/dev/vg/lv", Template: "mine"}).correctDisk(ctx), "template mine")
	fakeDisks(t, numbers)
	require.ErrorContains(t, (&T{Res: "r", Disk: "/dev/loop1"}).correctDisk(ctx), "names no disk")
}
