package resourcereqs

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/opensvc/om3/v3/core/resourceid"
	"github.com/opensvc/om3/v3/core/status"
)

func TestResourceRequirements(t *testing.T) {
	definition := "ip#1(up) ip#2(up, stdby up) ip#3"
	t.Logf("requirement definition: %s", definition)
	o := New(definition)
	assert.Equal(t, 3, len(o.Requirements()))
	assert.Equal(t, status.List(status.Up), o.Requirements()["ip#1"])
	assert.Equal(t, status.List(status.Up, status.Standby), o.Requirements()["ip#2"])
	assert.Equal(t, status.List(status.Up, status.Standby), o.Requirements()["ip#3"])
}

func TestARequirementNamesAResourceWithAHyphen(t *testing.T) {
	o := New("fs#data-1(up) fs#a.b_c-2")
	assert.Equal(t, 2, len(o.Requirements()))
	assert.Equal(t, status.List(status.Up), o.Requirements()["fs#data-1"])
	assert.Equal(t, []string{"fs#data-1", "fs#a.b_c-2"}, RIDs("fs#data-1(up) fs#a.b_c-2"))
}

func TestARequirementNamesWhateverAResourceIsNamed(t *testing.T) {
	for c := rune(1); c < 128; c++ {
		rid := "fs#a" + string(c) + "b"
		if resourceid.CheckName(rid) == nil {
			assert.Equal(t, []string{rid}, RIDs(rid+"(up)"))
		} else {
			assert.NotContains(t, RIDs(rid+"(up)"), rid)
		}
	}
}

func TestRIDs(t *testing.T) {
	assert.Equal(t, []string{"ip#0", "fs#0", "app#1"}, RIDs("ip#0 fs#0(down,stdby down) app#1(up) ip#0"))
	assert.Nil(t, RIDs(""))
}

// A state is written as the status shows it, n/a too.
func TestARequirementTakesTheNotApplicableState(t *testing.T) {
	o := New("disk#1(up,n/a) fs#1(n/a)")
	assert.Equal(t, 2, len(o.Requirements()))
	assert.Equal(t, status.List(status.Up, status.NotApplicable), o.Requirements()["disk#1"])
	assert.Equal(t, status.List(status.NotApplicable), o.Requirements()["fs#1"])
	assert.Equal(t, []string{"disk#1", "fs#1"}, RIDs("disk#1(up,n/a) fs#1(n/a)"))
}
