package rescontainer

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestStableDrbdPaths(t *testing.T) {
	const a, b = "/dev/drbd/by-res/a/0", "/dev/drbd/by-res/b/0"
	// a has the minor 996 on this node, and 990 on the peer.
	va := DrbdVolume{Path: a, Minor: "996", Minors: []string{"990", "996"}}
	vb := DrbdVolume{Path: b, Minor: "997", Minors: []string{"997", "997"}}
	swapped := DrbdVolume{Path: b, Minor: "990", Minors: []string{"996", "990"}}
	held := va
	held.Held = true

	for name, tc := range map[string]struct {
		paths     []string
		volumes   []DrbdVolume
		stable    map[string]string
		ambiguous []string
	}{
		"written on this node":                 {[]string{"/dev/drbd996"}, []DrbdVolume{va, vb}, map[string]string{"/dev/drbd996": a}, nil},
		"written on the peer":                  {[]string{"/dev/drbd990"}, []DrbdVolume{va, vb}, map[string]string{"/dev/drbd990": a}, nil},
		"two disks":                            {[]string{"/dev/drbd990", "/dev/drbd997"}, []DrbdVolume{va, vb}, map[string]string{"/dev/drbd990": a, "/dev/drbd997": b}, nil},
		"a drbd given by hand, over its own":   {[]string{"/dev/drbd996", "/dev/drbd990"}, []DrbdVolume{va}, map[string]string{"/dev/drbd996": a}, nil},
		"the peer has the minors swapped":      {[]string{"/dev/drbd996", "/dev/drbd990"}, []DrbdVolume{va, swapped}, map[string]string{}, []string{"/dev/drbd996", "/dev/drbd990"}},
		"a filesystem is on it, on this node":  {[]string{"/dev/drbd996"}, []DrbdVolume{held}, map[string]string{"/dev/drbd996": a}, nil},
		"a filesystem is on it, on the peer":   {[]string{"/dev/drbd990"}, []DrbdVolume{held}, map[string]string{}, nil},
		"stable already":                       {[]string{a, "/dev/dm-3"}, []DrbdVolume{va}, map[string]string{}, nil},
		"not of the object":                    {[]string{"/dev/drbd980"}, []DrbdVolume{va}, map[string]string{}, nil},
		"no link on this node, from the peer":  {[]string{"/dev/drbd990"}, []DrbdVolume{{Path: "/dev/drbd996", Minor: "996", Minors: []string{"990", "996"}}}, map[string]string{"/dev/drbd990": "/dev/drbd996"}, nil},
		"no link on this node, from this node": {[]string{"/dev/drbd996"}, []DrbdVolume{{Path: "/dev/drbd996", Minor: "996", Minors: []string{"990", "996"}}}, map[string]string{}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			stable, ambiguous := StableDrbdPaths(tc.paths, tc.volumes)
			assert.Equal(t, tc.stable, stable)
			assert.ElementsMatch(t, tc.ambiguous, ambiguous)
		})
	}
}
