package instance

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/status"
)

func TestHasStandbyDown(t *testing.T) {
	of := func(rid string, r resource.Status) Status {
		return Status{Avail: status.Down, Resources: ResourceStatuses{rid: r, "fs#9": {Status: status.Down}}}
	}
	assert.True(t, of("disk#1", resource.Status{Status: status.Down, IsStandby: true}).HasStandbyDown())
	assert.False(t, of("disk#1", resource.Status{Status: status.Down}).HasStandbyDown(), "a resource down that is not standby")
	assert.False(t, of("disk#1", resource.Status{Status: status.Standby, IsStandby: true}).HasStandbyDown())
	assert.False(t, of("disk#1", resource.Status{Status: status.Down, IsStandby: true, IsOptional: true}).HasStandbyDown(), "an optional one")
	assert.False(t, of("sync#1", resource.Status{Status: status.Down, IsStandby: true}).HasStandbyDown(), "one not counting in the avail")

	encap := Status{Encap: EncapMap{"container#1": {Status: of("app#1", resource.Status{Status: status.Down, IsStandby: true})}}}
	assert.True(t, encap.HasStandbyDown(), "one of a container")
}

// A vol of the drbd pool is standby on a passive node, its filesystem not
// mounted: its paths are not there. One of standby resources only is standby
// with everything it holds there.
func TestIsAccessible(t *testing.T) {
	disk := resource.Status{Status: status.Standby, IsStandby: true}
	for name, tc := range map[string]struct {
		st   Status
		want bool
	}{
		"up":                    {Status{Avail: status.Up}, true},
		"n/a":                   {Status{Avail: status.NotApplicable}, true},
		"down":                  {Status{Avail: status.Down}, false},
		"warn":                  {Status{Avail: status.Warn}, false},
		"standby, fs down":      {Status{Avail: status.Standby, Resources: ResourceStatuses{"disk#1": disk, "fs#1": {Status: status.Down}}}, false},
		"standby, nothing down": {Status{Avail: status.Standby, Resources: ResourceStatuses{"disk#1": disk, "fs#1": {Status: status.Up, IsStandby: true}}}, true},
	} {
		assert.Equal(t, tc.want, tc.st.IsAccessible(), name)
	}
}

// The agent of a guest before 3.0.4 says "stdby up" of any standby resource up,
// read as standby: on an instance started, that would be one to restart.
func TestTheStatusOfAnOldEncapAgent(t *testing.T) {
	primary := []resource.StatusLogEntry{{Level: "info", Message: "Primary"}}
	st := EncapStatus{Status: Status{Resources: ResourceStatuses{
		"fs#1":   {Status: status.Standby, IsStandby: true, Type: "fs.ext4"},
		"disk#1": {Status: status.Standby, IsStandby: true, Type: "disk.drbd"},
		"disk#2": {Status: status.Standby, IsStandby: true, Type: "disk.drbd", Log: primary},
		"disk#3": {Status: status.Standby, Type: "disk.drbd"},
		"app#1":  {Status: status.Down},
	}}}
	got := st.FromOldAgent().Resources
	assert.Equal(t, status.Up, got["fs#1"].Status)
	assert.Equal(t, status.Standby, got["disk#1"].Status, "a drbd secondary")
	assert.Equal(t, status.Up, got["disk#2"].Status, "a drbd primary")
	assert.Equal(t, status.Standby, got["disk#3"].Status, "a drbd this agent says standby")
	assert.Equal(t, status.Down, got["app#1"].Status)
	assert.Equal(t, status.Standby, st.Resources["fs#1"].Status, "the original is left as it was")
}

func TestIsRunning(t *testing.T) {
	of := func(l ...resource.Status) Status {
		m := make(ResourceStatuses)
		for i, r := range l {
			m[[]string{"disk#1", "app#1"}[i]] = r
		}
		return Status{Resources: m}
	}
	disk := resource.Status{Status: status.Up, IsStandby: true}
	assert.True(t, of(disk, resource.Status{Status: status.Up}).IsRunning())
	assert.True(t, of(disk, resource.Status{Status: status.Warn}).IsRunning())
	assert.False(t, of(disk, resource.Status{Status: status.Down}).IsRunning(), "only the standby resources up")
	assert.False(t, of(disk, resource.Status{Status: status.Up, IsOptional: true}).IsRunning(), "an optional one")
	assert.False(t, of(resource.Status{Status: status.Standby}).IsRunning(), "a drbd secondary")
}

// A drbd left primary on an instance down is not on standby: no peer can take
// the role meanwhile.
func TestADrbdPrimaryDoesNotStandBy(t *testing.T) {
	zvol := resource.Status{Status: status.Up, IsStandby: true, Type: "disk.zvol"}
	drbd := func(s status.T) resource.Status {
		return resource.Status{Status: s, IsStandby: true, Type: "disk.drbd"}
	}
	fs := func(s status.T) resource.Status {
		return resource.Status{Status: s, Type: "fs.xfs"}
	}
	for name, tc := range map[string]struct {
		resources []resource.Status
		want      status.T
	}{
		"started":                             {[]resource.Status{zvol, drbd(status.Up), fs(status.Up)}, status.Up},
		"on standby":                          {[]resource.Status{zvol, drbd(status.Standby), fs(status.Down)}, status.Standby},
		"down, the drbd left primary":         {[]resource.Status{zvol, drbd(status.Up), fs(status.Down)}, status.Warn},
		"started, the drbd left secondary":    {[]resource.Status{zvol, drbd(status.Standby), fs(status.Up)}, status.Warn},
		"nothing but the drbd, primary":       {[]resource.Status{zvol, drbd(status.Up)}, status.Up},
		"nothing but the drbd, secondary":     {[]resource.Status{zvol, drbd(status.Standby)}, status.Standby},
		"down, the drbd not configured there": {[]resource.Status{zvol, drbd(status.Down), fs(status.Down)}, status.Warn},
	} {
		t.Run(name, func(t *testing.T) {
			var agg status.Aggregate
			for _, rstat := range tc.resources {
				agg.Add(rstat.Status, rstat.StandsBy())
			}
			assert.Equal(t, tc.want, agg.Status())
		})
	}
}
