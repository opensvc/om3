package output

import (
	"strings"
	"testing"
	"time"

	"github.com/fatih/color"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/util/render/palette"
)

type (
	// tabItem is what most commands hand the renderer: a typed value
	// whose json tags name its fields.
	tabItem struct {
		Name      string    `json:"name"`
		Size      int64     `json:"size"`
		Nested    tabNested `json:"nested"`
		Optional  *string   `json:"optional,omitempty"`
		UpdatedAt time.Time `json:"updated_at"`
	}

	tabNested struct {
		Kind string `json:"kind"`
	}

	// tabComposed is a type whose columns are not its fields.
	tabComposed struct {
		Beating bool
	}

	// tabList is the wrapper the api answers with.
	tabList struct {
		Items []tabItem `json:"items"`
	}
)

func (t tabComposed) Unstructured() map[string]any {
	if t.Beating {
		return map[string]any{"state": "beating"}
	}
	return map[string]any{"state": "stale"}
}

func (t tabList) GetItems() any {
	return t.Items
}

func sprintTab(t *testing.T, data any, spec string) string {
	t.Helper()
	s, err := Renderer{
		Output: "tab=" + spec,
		Color:  "no",
		Data:   data,
	}.Sprint()
	require.NoError(t, err)
	return s
}

// TestTabRendersTypedValues is the point of walking the typed data: a
// field is selectable because of the json tag it already carries, and
// nothing has to restate the type for a column to exist.
func TestTabRendersTypedValues(t *testing.T) {
	optional := "here"
	items := []tabItem{
		{Name: "a", Size: 1152921504606846976, Nested: tabNested{Kind: "svc"}, Optional: &optional},
		{Name: "b", Size: 2, Nested: tabNested{Kind: "vol"}},
	}

	t.Run("a column per json tag", func(t *testing.T) {
		// Several columns are aligned, not joined: the comma in a spec
		// separates columns, and only the values a single path finds
		// are joined with one.
		assert.Equal(t, "a  svc  \nb  vol  \n", sprintTab(t, items, "{.name},{.nested.kind}"))
	})

	t.Run("a large int64 keeps its digits", func(t *testing.T) {
		// The json round trip this renderer used to do parsed numbers
		// into float64, and a size came out in exponent form.
		assert.Contains(t, sprintTab(t, items, "{.size}"), "1152921504606846976")
	})

	t.Run("an optional field is its value, not its address", func(t *testing.T) {
		assert.Equal(t, "here\n-\n", sprintTab(t, items, "{.optional}"))
	})

	t.Run("a single item is a single row", func(t *testing.T) {
		assert.Equal(t, "a\n", sprintTab(t, items[0], "{.name}"))
	})

	t.Run("the items of a list wrapper", func(t *testing.T) {
		assert.Equal(t, "a\nb\n", sprintTab(t, tabList{Items: items}, "{.name}"))
	})

	t.Run("a path that resolves to nothing", func(t *testing.T) {
		assert.Equal(t, "-\n-\n", sprintTab(t, items, "{.nosuchfield}"))
	})
}

// TestTabRendersComposedViews covers the types whose columns are not
// their fields: they compose a map, and the renderer reads it.
func TestTabRendersComposedViews(t *testing.T) {
	l := []tabComposed{{Beating: true}, {Beating: false}}
	assert.Equal(t, "beating\nstale\n", sprintTab(t, l, "{.state}"))
}

// TestTabRendersMaps covers the callers that hand over a map because
// they add a column of their own.
func TestTabRendersMaps(t *testing.T) {
	l := []map[string]any{
		{"name": "a", "bin_size": "1gi"},
		{"name": "b", "bin_size": "2gi"},
	}
	assert.Equal(t, "a  1gi  \nb  2gi  \n", sprintTab(t, l, "{.name},{.bin_size}"))
}

// TestTabHeaders pins the alignment the header form asks for.
func TestTabHeaders(t *testing.T) {
	items := []tabItem{{Name: "a"}, {Name: "bbb"}}
	s := sprintTab(t, items, "NAME:.name,KIND:.nested.kind")
	// An empty field is empty. The dash is for a path that resolves to
	// nothing at all.
	assert.Equal(t, "NAME  KIND  \na           \nbbb         \n", s)
}

type (
	tabEmbedded struct {
		Avail string `json:"avail"`
	}

	tabOther struct {
		Size int `json:"size"`
	}

	tabStatus struct {
		Name string `json:"name"`
		*tabEmbedded
		*tabOther
	}

	tabDigest struct {
		Path   string    `json:"path"`
		Object tabStatus `json:"object"`
	}
)

func TestTabRendersEmbeddedPointerFields(t *testing.T) {
	// The fields an embedded pointer to a struct promotes are at the top
	// of the json object, as the avail of an object status: the jsonpath
	// does not resolve them on the typed value, and the json form of the
	// row has them.
	items := []tabDigest{
		{Path: "svc1", Object: tabStatus{Name: "a", tabEmbedded: &tabEmbedded{Avail: "up"}}},
		{Path: "vol1", Object: tabStatus{Name: "b", tabOther: &tabOther{Size: 3}}},
	}
	assert.Equal(t, "up\n-\n", sprintTab(t, items, "{.object.avail}"))
	assert.Equal(t, "-\n3\n", sprintTab(t, items, "{.object.size}"))
	assert.Equal(t, "svc1  up  \nvol1  -   \n", sprintTab(t, items, "{.path},{.object.avail}"))
	assert.Equal(t, "missing\n-\n-\n", sprintTab(t, items, "missing:{.object.nothing}"))

	t.Run("a sort key", func(t *testing.T) {
		l := []tabDigest{
			{Path: "svc1", Object: tabStatus{tabEmbedded: &tabEmbedded{Avail: "up"}}},
			{Path: "svc2", Object: tabStatus{tabEmbedded: &tabEmbedded{Avail: "down"}}},
		}
		r := Renderer{Output: "tab={.path}", Data: l, Sort: "{.object.avail}"}
		s, err := r.Sprint()
		require.NoError(t, err)
		assert.Equal(t, "svc2\nsvc1\n", s)
	})
}

// A column naming the size format prints a number of bytes in the compact
// binary units, and a value that is no number as it is.
func TestRenderTabSizeFormat(t *testing.T) {
	data := []map[string]any{
		{"name": "a", "size": int64(4294967296)},
		{"name": "b", "size": "n/a"},
		{"name": "c"},
	}
	s, err := Renderer{Output: "tab=NAME:name,SIZE:size|size", Data: data}.Sprint()
	if err != nil {
		t.Fatal(err)
	}
	t.Log("\n" + s)
	for _, want := range []string{"a     4gi", "b     n/a", "c     -"} {
		if !strings.Contains(s, want) {
			t.Errorf("want %q in\n%s", want, s)
		}
	}
}

// A column naming the ref format prints an object path as a keyword names
// an object of its kind, its kind implied: its name alone in the system
// namespace, <namespace>//<name> otherwise, the root namespace named. A
// value naming no object path is printed as it is.
func TestRenderTabRefFormat(t *testing.T) {
	data := []map[string]any{
		{"object": "system/store/tar1"},
		{"object": "test/store/tar2"},
		{"object": "tar3"},
		{"object": "registry/corp"},
		{"object": "10.0.0.0/24"},
	}
	s, err := Renderer{Output: "tab=REF:object|ref,OBJECT:object", Data: data}.Sprint()
	if err != nil {
		t.Fatal(err)
	}
	t.Log("\n" + s)
	for _, want := range []string{"tar1         system/store/tar1", "test//tar2   test/store/tar2", "tar3         tar3", "root//corp   registry/corp", "10.0.0.0/24  10.0.0.0/24"} {
		if !strings.Contains(s, want) {
			t.Errorf("want %q in\n%s", want, s)
		}
	}
}

// The status and error formats color the cells saying a state or an issue. The
// columns stay aligned, and nothing is colored with the colors off, as in a
// pipe.
func TestRenderTabColorFormats(t *testing.T) {
	prev := color.NoColor
	t.Cleanup(func() { color.NoColor = prev })
	data := []map[string]any{
		{"name": "a", "state": "up", "failed": 0, "error": ""},
		{"name": "b", "state": "start failed", "failed": 2, "error": "no space"},
		{"name": "c", "state": "idle", "error": []string{}},
		{"name": "d", "state": "warn"},
	}
	render := func(mode string) string {
		s, err := Renderer{Output: "tab=NAME:name,STATE:state|status,FAILED:failed|error,ERROR:error|error", Color: mode, Data: data}.Sprint()
		require.NoError(t, err)
		return s
	}
	plain := render("no")
	assert.NotContains(t, plain, "\x1b")
	assert.Contains(t, plain, "b     start failed  2       no space")

	colored := render("yes")
	assert.Equal(t, plain, regexpANSI.ReplaceAllString(colored, ""), "aligned the same")
	c := palette.DefaultFuncPalette()
	for _, want := range []string{c.Optimal("up"), c.Error("start failed"), c.Error("2"), c.Error("no space"), c.Warning("warn")} {
		assert.Contains(t, colored, want)
	}
	assert.Contains(t, colored, " idle ", "neither good nor bad")
	assert.Contains(t, colored, " 0 ", "no failure")
}
