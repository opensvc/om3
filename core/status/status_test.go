package status

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestAdd(t *testing.T) {
	tests := []struct {
		s1 T
		s2 T
		as T
	}{
		{
			s1: Up,
			s2: Down,
			as: Warn,
		},
		{
			s1: Up,
			s2: NotApplicable,
			as: Up,
		},
	}
	for _, test := range tests {
		t.Logf("%s & %s", test.s1, test.s2)
		as := test.s1
		as.Add(test.s2)
		assert.Equal(t, test.as, as)
	}

}

// The status of an instance takes the status of its resources and which of
// them are standby, whatever their order.
func TestAggregate(t *testing.T) {
	type res struct {
		s         T
		isStandby bool
	}
	up, down, passive, warn := res{Up, false}, res{Down, false}, res{Standby, false}, res{Warn, false}
	standbyUp, standbyDown, standbyPassive := res{Up, true}, res{Down, true}, res{Standby, true}
	na, undef := res{NotApplicable, false}, res{Undef, false}
	for name, tc := range map[string]struct {
		l    []res
		want T
	}{
		"nothing":                             {nil, Undef},
		"undef only":                          {[]res{undef}, Undef},
		"n/a only":                            {[]res{na, undef}, NotApplicable},
		"a resource warn":                     {[]res{up, warn, standbyUp}, Warn},
		"all down":                            {[]res{down, na}, Down},
		"all down, a standby one too":         {[]res{down, standbyDown}, Down},
		"standby ones only, down":             {[]res{standbyDown}, Down},
		"all up":                              {[]res{up, na, undef}, Up},
		"all up, a standby one too":           {[]res{up, standbyUp}, Up},
		"standby ones only, up":               {[]res{standbyUp, standbyUp}, Standby},
		"standby one up, the others down":     {[]res{standbyUp, down}, Standby},
		"secondary, the others down":          {[]res{standbyUp, standbyPassive, down}, Standby},
		"secondary not standby, others down":  {[]res{passive, down}, Standby},
		"secondary on an instance started":    {[]res{standbyUp, standbyPassive, up}, Warn},
		"up and down":                         {[]res{up, down}, Warn},
		"standby one up, the others up, down": {[]res{standbyUp, up, down}, Warn},
		"standby one down on a started one":   {[]res{standbyDown, up}, Warn},
		"a standby one down of the two":       {[]res{standbyUp, standbyDown, down}, Warn},
		"a standby one down beside a passive": {[]res{standbyPassive, standbyDown}, Warn},
	} {
		t.Run(name, func(t *testing.T) {
			var forward, backward Aggregate
			for i := range tc.l {
				forward.Add(tc.l[i].s, tc.l[i].isStandby)
				r := tc.l[len(tc.l)-1-i]
				backward.Add(r.s, r.isStandby)
			}
			assert.Equal(t, tc.want.String(), forward.Status().String())
			assert.Equal(t, forward.Status(), backward.Status(), "the order does not matter")
		})
	}
}

// The names of an agent before 3.0.4 are read, and never written.
func TestTheOldStandbyNamesAreRead(t *testing.T) {
	assert.Equal(t, Standby, Parse("stdby up"))
	assert.Equal(t, Down, Parse("stdby down"))
	var s T
	assert.NoError(t, s.UnmarshalText([]byte("stdby up")))
	assert.Equal(t, "standby", s.String())

	assert.Equal(t, List(Up, Standby), ParseList(" stdby up"), "a standby resource up, or a secondary drbd")
	assert.Equal(t, List(Down), ParseList("stdby down"))
	assert.Equal(t, List(Standby), ParseList("standby"))
}
