package instance

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// What a volume takes is the most the nodes say of each pool, whatever the
// order their configurations are read in.
func TestVolConfigMost(t *testing.T) {
	type charges = map[string]int64
	for name, c := range map[string]struct {
		l        []VolConfig
		expected VolConfig
	}{
		"alone": {
			l:        []VolConfig{{Pool: "a", Size: 1, Charges: charges{"b": 1}}},
			expected: VolConfig{Pool: "a", Size: 1, Charges: charges{"b": 1}},
		},
		"the same": {
			l:        []VolConfig{{Pool: "a", Size: 1, Charges: charges{"b": 1}}, {Pool: "a", Size: 1, Charges: charges{"b": 1}}},
			expected: VolConfig{Pool: "a", Size: 1, Charges: charges{"b": 1}},
		},
		"a resize": {
			l:        []VolConfig{{Pool: "a", Size: 1}, {Pool: "a", Size: 2}, {Pool: "a", Size: 1}},
			expected: VolConfig{Pool: "a", Size: 2},
		},
		"the largest is the least charged": {
			l:        []VolConfig{{Pool: "a", Size: 2, Charges: charges{"b": 1}}, {Pool: "a", Size: 1, Charges: charges{"b": 5, "c": 3}}},
			expected: VolConfig{Pool: "a", Size: 2, Charges: charges{"b": 5, "c": 3}},
		},
		"other charges of the same sum": {
			l:        []VolConfig{{Pool: "a", Size: 1, Charges: charges{"b": 2, "c": 1}}, {Pool: "a", Size: 1, Charges: charges{"b": 1, "c": 2}}, {Pool: "a", Size: 1, Charges: charges{"d": 3}}},
			expected: VolConfig{Pool: "a", Size: 1, Charges: charges{"b": 2, "c": 2, "d": 3}},
		},
		"moving to another pool": {
			l:        []VolConfig{{Pool: "b", Size: 4}, {Pool: "a", Size: 4}, {Pool: "c", Size: 3, Charges: charges{"b": 5}}},
			expected: VolConfig{Pool: "a", Size: 4, Charges: charges{"b": 5, "c": 3}},
		},
		"its pool charged by another": {
			l:        []VolConfig{{Pool: "a", Size: 2}, {Pool: "b", Size: 1, Charges: charges{"a": 5}}, {Pool: "b", Size: 1}},
			expected: VolConfig{Pool: "a", Size: 2, Charges: charges{"a": 3, "b": 1}},
		},
		"no pool said": {
			l:        []VolConfig{{Size: 2}, {Pool: "a", Size: 2}, {Size: 1}},
			expected: VolConfig{Pool: "a", Size: 2},
		},
	} {
		t.Run(name, func(t *testing.T) {
			permutations(c.l, func(l []VolConfig) {
				var most *VolConfig
				for i := range l {
					before := l[i].DeepCopy()
					most = l[i].Most(most)
					assert.Equal(t, *before, l[i], "not changed")
					assert.NotSame(t, &l[i], most)
				}
				assert.Equal(t, c.expected, *most, "%+v", l)
			})
		})
	}
	var none *VolConfig
	assert.Nil(t, none.Most(nil))
	one := &VolConfig{Pool: "a", Size: 1}
	assert.Same(t, one, none.Most(one))
}

func permutations(l []VolConfig, fn func([]VolConfig)) {
	var permute func(i int)
	permute = func(i int) {
		if i == len(l) {
			fn(l)
			return
		}
		for j := i; j < len(l); j++ {
			l[i], l[j] = l[j], l[i]
			permute(i + 1)
			l[i], l[j] = l[j], l[i]
		}
	}
	permute(0)
}
