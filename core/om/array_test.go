package om

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/object"
)

// The native command parses no option, the ones of the driver of the array
// being known once the array is: the selector is taken out of its words, the
// rest handed to the driver as written.
func TestSelectorFromArgs(t *testing.T) {
	cases := map[string]struct {
		args     []string
		selector string
		rest     []string
		err      string
	}{
		"-s first": {
			args:     []string{"-s", "freenas", "add", "disk", "--size", "1g"},
			selector: "freenas",
			rest:     []string{"add", "disk", "--size", "1g"},
		},
		"--selector= among the options of the driver": {
			args:     []string{"add", "disk", "--selector=system/array/freenas", "--size", "1g"},
			selector: "system/array/freenas",
			rest:     []string{"add", "disk", "--size", "1g"},
		},
		"after --, a word of the driver": {
			args:     []string{"-s", "freenas", "get", "--", "-s", "x"},
			selector: "freenas",
			rest:     []string{"get", "--", "-s", "x"},
		},
		"none": {
			args: []string{"add", "disk"},
			rest: []string{"add", "disk"},
		},
		"twice": {
			args: []string{"-s", "freenas", "add", "-s", "pure"},
			err:  "selected twice",
		},
		"no value": {
			args: []string{"add", "-s"},
			err:  "needs a value",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			selector, rest, err := selectorFromArgs(c.args)
			if c.err != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), c.err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, c.selector, selector)
			assert.Equal(t, c.rest, rest)
		})
	}
}

func TestFirstWord(t *testing.T) {
	assert.Equal(t, "add", firstWord([]string{"add", "disk"}))
	assert.Equal(t, "add", firstWord([]string{"--size", "1g", "add"}), "an option value is no word, as pflag reads it")
	assert.Equal(t, "", firstWord([]string{"--help"}))
	assert.Equal(t, "", firstWord(nil))
}

// The array to act on is selected as every object is, and the commands of
// its driver are under native, apart from the ones every array has.
func TestArrayCommandsResolve(t *testing.T) {
	requireResolves(t, []string{"array", "-s", "freenas", "native", "add", "disk", "--name", "d1", "--size", "1g"})
	requireResolves(t, []string{"array", "native", "-s", "freenas", "add", "disk"})
	requireResolves(t, []string{"array", "-s", "freenas", "push"})
	requireResolves(t, []string{"array", "push"})
	cmd, _, err := root.Find([]string{"array", "-s", "freenas", "native", "add", "disk"})
	require.NoError(t, err)
	assert.Equal(t, "native", cmd.Name())
	assert.Equal(t, cmdArray, cmd.Parent())
}

// The v2 form, the array named with -a before or after the words of its
// driver, which the collector queues, reaches the commands of the driver
// still, and is not offered.
func TestArrayCompatResolves(t *testing.T) {
	requireResolves(t, []string{"array", "-a", "freenas", "add", "disk", "--name", "d1"})
	requireResolves(t, []string{"array", "add", "iscsi", "zvol", "-a", "freenas", "--name", "d1"})
	cmd, _, err := root.Find([]string{"array", "add", "disk", "-a", "freenas"})
	require.NoError(t, err)
	assert.Equal(t, cmdArray, cmd, "no command of om array is a word of a driver")
}

// A command of a driver written without native, and naming no array with
// -a, says where it is.
func TestArrayDriverWordWithoutNative(t *testing.T) {
	err := runArrayCompat(cmdArray, []string{"-s", "freenas", "add", "disk"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "om array -s <array> native add")
}

// The collector queues its array actions as v2 node actions, which the
// proxy node runs as "om node array ...".
func TestNodeArrayResolves(t *testing.T) {
	requireResolves(t, []string{"node", "array", "add", "disk", "-a", "a1", "--name", "d1", "--size", "1g"})
	assert.True(t, cmdNodeArray.Hidden, "a v2 form kept for the collector is not offered")
}

func TestArraySection(t *testing.T) {
	sections := []string{"node", "array#freenas", "array#vmax1", "array#vmax2", "array#dup1", "array#dup2"}
	names := map[string]string{
		"array#vmax1": "000297600001",
		"array#vmax2": "000297600002",
		"array#dup1":  "same",
		"array#dup2":  "same",
	}
	nameOf := func(section string) string { return names[section] }

	got, err := arraySection(sections, "freenas", nameOf, nil)
	require.NoError(t, err)
	assert.Equal(t, "array#freenas", got, "by section name")

	got, err = arraySection(sections, "array#freenas", nameOf, nil)
	require.NoError(t, err)
	assert.Equal(t, "array#freenas", got, "by section name, prefixed")

	got, err = arraySection(sections, "000297600002", nameOf, nil)
	require.NoError(t, err)
	assert.Equal(t, "array#vmax2", got, "by name keyword, as a symmetrix serial")

	_, err = arraySection(sections, "same", nameOf, nil)
	require.Error(t, err, "two sections with that name")
	assert.Contains(t, err.Error(), "ambiguous")

	_, err = arraySection(sections, "nothing", nameOf, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no array object system/array/nothing, no section array#nothing")

	// A section migrated to an object keeps its name keyword, which the
	// collector names the array with: a symmetrix serial, the name a pure
	// or an xtremio array answers to on its api.
	got, err = arraySection([]string{"node"}, "000297600003", nameOf, []string{"system/array/vmax3"})
	require.NoError(t, err)
	assert.Equal(t, "system/array/vmax3", got, "by name keyword, an array object")

	_, err = arraySection(sections, "000297600001", nameOf, []string{"system/array/vmax3"})
	require.Error(t, err, "a section and an object with that name")
	assert.Contains(t, err.Error(), "array#vmax1, system/array/vmax3 all have name=000297600001")

	got, err = arraySection(sections, "freenas", nameOf, []string{"system/array/other"})
	require.NoError(t, err)
	assert.Equal(t, "array#freenas", got, "the section of the name first, as v2")
}

// An array of another namespace is selected by its path, a glob of paths, or
// a name alone when it is the only array of that name; a name alone shared
// with an array of the system namespace names the system one, as in the
// keywords naming an array.
func TestOneArrayOfANamespace(t *testing.T) {
	items := []object.ArrayItem{
		{Name: "ceph", Type: "ceph", Path: "system/array/ceph"},
		{Name: "freenas", Type: "freenas"},
		{Name: "ceph", Type: "ceph", Path: "test/array/ceph"},
		{Name: "rbd", Type: "ceph", Path: "test/array/rbd"},
	}
	for selector, want := range map[string]string{
		"test/array/ceph":   "test/array/ceph",
		"system/array/ceph": "system/array/ceph",
		"ceph":              "system/array/ceph",
		"test/array/r*":     "test/array/rbd",
	} {
		item, err := oneArray(items, selector)
		require.NoError(t, err, selector)
		assert.Equal(t, want, item.Path, selector)
	}
	_, err := oneArray(items, "*/array/ceph")
	require.Error(t, err, "a glob selecting two arrays")
	assert.Contains(t, err.Error(), "2 arrays selected")
}
