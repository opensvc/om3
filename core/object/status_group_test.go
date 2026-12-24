package object

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/status"
)

// The status of each group is the one the agent judges, by the rules of v2
// the clients showing a status per group expect, so they do not judge it
// again with rules of their own.
func TestTheStatusOfAGroupAggregatesItsResources(t *testing.T) {
	type res struct {
		group   driver.Group
		status  status.T
		standby bool
	}
	for name, tc := range map[string]struct {
		avail     status.T
		resources []res
		want      map[string]string
	}{
		"up and down are warn": {
			avail:     status.Warn,
			resources: []res{{driver.GroupApp, status.Up, false}, {driver.GroupApp, status.Down, false}},
			want:      map[string]string{"app": "warn"},
		},
		"a disabled resource is a group n/a": {
			avail:     status.Up,
			resources: []res{{driver.GroupIP, status.NotApplicable, false}, {driver.GroupFS, status.Up, false}},
			want:      map[string]string{"ip": "n/a", "fs": "up"},
		},
		"a sync up is n/a, as in the overall status": {
			avail:     status.Up,
			resources: []res{{driver.GroupSync, status.Up, false}, {driver.GroupFS, status.Up, false}},
			want:      map[string]string{"sync": "n/a", "fs": "up"},
		},
		"a sync down is warn": {
			avail:     status.Down,
			resources: []res{{driver.GroupSync, status.Down, false}},
			want:      map[string]string{"sync": "warn"},
		},
		"a group of standby resources up is up with the instance up": {
			avail:     status.Up,
			resources: []res{{driver.GroupDisk, status.Up, true}, {driver.GroupFS, status.Up, false}},
			want:      map[string]string{"disk": "up", "fs": "up"},
		},
		"and stays standby on an instance down": {
			avail:     status.Standby,
			resources: []res{{driver.GroupDisk, status.Up, true}, {driver.GroupFS, status.Down, false}},
			want:      map[string]string{"disk": "standby", "fs": "down"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			groups := make(statusGroups)
			for _, r := range tc.resources {
				groups.add(r.group, r.status, r.standby)
			}
			got := make(map[string]string)
			for group, s := range groups.statuses(tc.avail) {
				got[group] = s.String()
			}
			assert.Equal(t, tc.want, got)
		})
	}
}

// The status of the groups is encoded as v2 encoded it, a status string by
// group name, in a copy that does not share the map of the original.
func TestTheStatusGroupIsEncodedAsInV2(t *testing.T) {
	data := instance.Status{StatusGroup: map[string]status.T{"app": status.Up, "sync": status.NotApplicable}}
	b, err := json.Marshal(data)
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(b, &m))
	assert.Equal(t, map[string]any{"app": "up", "sync": "n/a"}, m["status_group"])

	c := data.DeepCopy()
	c.StatusGroup["app"] = status.Down
	assert.Equal(t, status.Up, data.StatusGroup["app"], "the copy shares no map with the original")
}
