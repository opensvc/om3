package keywords

import (
	"bytes"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
)

func docHeadings(t *testing.T, store Store, driver, asked string) []string {
	var b bytes.Buffer
	require.NoError(t, store.Doc(&b, naming.KindSvc, driver, asked, 0, nil))
	return regexp.MustCompile("(?m)^#+ (.*)$").FindAllString(b.String(), -1)
}

// The keywords an option named with no section finds belong to several
// drivers, and their headings say which.
func TestDocHeadingsSayTheDriverOfKeywordsOfSeveralDrivers(t *testing.T) {
	store := Store{
		{Section: "task", Option: "schedule", Types: []string{"host"}},
		{Section: "sync", Option: "schedule", Types: []string{"rsync"}},
		{Section: "DEFAULT", Option: "schedule"},
		{Section: "volume", Option: "schedule", Types: []string{""}},
	}
	assert.Equal(t, []string{
		"## Keyword `schedule` of section `DEFAULT`",
		"## Keyword `schedule` of driver `sync.rsync`",
		"## Keyword `schedule` of driver `task.host`",
		"## Keyword `schedule` of driver `volume`",
	}, docHeadings(t, store, "", "sched*"))
}

// The keywords of a resource asked for all belong to its driver.
func TestDocHeadingsOfTheKeywordsOfOneResourceAreTheOptions(t *testing.T) {
	store := Store{
		{Section: "task", Option: "schedule", Types: []string{"host"}},
		{Section: "task", Option: "stat_timeout"},
	}
	assert.Equal(t, []string{
		"## Keyword `schedule`",
		"## Keyword `stat_timeout`",
	}, docHeadings(t, store, "", "task#1.s*"))
}

// A section keyword no driver of the binary registers a type for, as a store
// keyword in ox, which holds no node driver, belongs to the types the other
// keywords of the section name.
func TestDriverKeywordsOfADriverTheBinaryLacks(t *testing.T) {
	store := Store{
		{Section: "store", Option: "type", Candidates: []string{"tar"}},
		{Section: "store", Option: "keep"},
		{Section: "store", Option: "url", Types: []string{"tar"}},
	}
	l, err := store.DriverKeywords("store", "tar", naming.KindSvc)
	require.NoError(t, err)
	options := make([]string, 0, len(l))
	for _, kw := range l {
		options = append(options, kw.Option)
	}
	assert.ElementsMatch(t, []string{"type", "keep", "url"}, options)
}

// The type of a driver may be empty, as the one of the volume driver.
func TestDriverKeywordsOfADriverOfEmptyTypeTheBinaryLacks(t *testing.T) {
	store := Store{
		{Section: "volume", Option: "name", Types: []string{""}},
		{Section: "volume", Option: "comment"},
	}
	l, err := store.DriverKeywords("volume", "", naming.KindSvc)
	require.NoError(t, err)
	options := make([]string, 0, len(l))
	for _, kw := range l {
		options = append(options, kw.Option)
	}
	assert.ElementsMatch(t, []string{"name", "comment"}, options)
}

// The DEFAULT section of a pool takes the keywords of its type: the same
// option of several types is told apart by its type.
func TestDocHeadingsSayTheTypeOfTheDefaultKeywordsOfSeveralTypes(t *testing.T) {
	store := Store{
		{Section: "DEFAULT", Option: "fs_type", Types: []string{"rados", "vg"}},
		{Section: "DEFAULT", Option: "fs_type", Types: []string{"loop"}},
	}
	assert.Equal(t, []string{
		"## Keyword `fs_type` of section `DEFAULT` of type `rados|vg`",
		"## Keyword `fs_type` of section `DEFAULT` of type `loop`",
	}, docHeadings(t, store, "", "fs_type"))
}

// The configlet and the command setting it name the same section.
func TestDocMinimalSetup(t *testing.T) {
	store := Store{
		{Section: "sync", Option: "src", Types: []string{"lv"}, Required: true, Example: "vg1/data"},
		{Section: "sync", Option: "dst", Types: []string{"lv"}},
	}
	var b bytes.Buffer
	require.NoError(t, store.Doc(&b, naming.KindSvc, "sync.lv", "", 0, nil))
	assert.Contains(t, b.String(), "\t[sync#1]\n\ttype = lv\n\tsrc = vg1/data\n")
	assert.Contains(t, b.String(), "\tom test/svc/foo config update \\\n\t\t--set=\"sync#1.type=lv\" \\\n\t\t--set=\"sync#1.src=vg1/data\"\n")
	assert.NotContains(t, b.String(), "dst =")
}
