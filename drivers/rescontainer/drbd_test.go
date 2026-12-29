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

func TestForeignDrbdError(t *testing.T) {
	v := DrbdVolume{Path: "/dev/drbd996", Minor: "996", Minors: []string{"990", "996"}}
	held := v
	held.Held = true
	for name, tc := range map[string]struct {
		paths   []string
		volumes []DrbdVolume
		refused bool
	}{
		"of another object":                    {[]string{"/dev/drbd980"}, []DrbdVolume{v}, true},
		"its own":                              {[]string{"/dev/drbd996"}, []DrbdVolume{v}, false},
		"given by hand, over its own":          {[]string{"/dev/drbd996", "/dev/drbd980"}, []DrbdVolume{v}, false},
		"given by hand, by its resource":       {[]string{"/dev/drbd/by-res/other/0"}, []DrbdVolume{v}, false},
		"given by hand, its own under a fs":    {[]string{"/dev/drbd980"}, []DrbdVolume{held}, false},
		"given by hand to an object with none": {[]string{"/dev/drbd980"}, nil, false},
		"no drbd given":                        {[]string{"/dev/dm-3"}, []DrbdVolume{v}, false},
	} {
		t.Run(name, func(t *testing.T) {
			err := ForeignDrbdError(tc.paths, tc.volumes)
			if tc.refused {
				assert.ErrorContains(t, err, "/dev/drbd980 is not a drbd of the service, which does not use its own /dev/drbd996")
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestAmbiguousDrbdError(t *testing.T) {
	volumes := []DrbdVolume{
		{Path: "/dev/drbd/by-res/a/0", Minor: "997", Minors: []string{"995", "997"}},
		{Path: "/dev/drbd/by-res/b/0", Minor: "995", Minors: []string{"996", "995"}},
		{Path: "/dev/drbd/by-res/c/0", Minor: "998", Minors: []string{"998", "998"}},
	}
	assert.NoError(t, AmbiguousDrbdError(nil, volumes))
	err := AmbiguousDrbdError([]string{"/dev/drbd995"}, volumes)
	assert.ErrorContains(t, err, "among /dev/drbd/by-res/a/0, /dev/drbd/by-res/b/0")
	assert.NotContains(t, err.Error(), "by-res/c")
}
