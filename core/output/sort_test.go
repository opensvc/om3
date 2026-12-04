package output

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type sortItem struct {
	Name      string     `json:"name"`
	Rank      int        `json:"rank"`
	StartedAt time.Time  `json:"started_at"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
}

func names(items []sortItem) []string {
	l := make([]string, len(items))
	for i, item := range items {
		l[i] = item.Name
	}
	return l
}

func TestSortDataOrdersOnSeveralFields(t *testing.T) {
	items := []sortItem{
		{Name: "c", Rank: 1},
		{Name: "a", Rank: 2},
		{Name: "b", Rank: 1},
	}
	require.NoError(t, sortData(items, "rank,name", nil))
	assert.Equal(t, []string{"b", "c", "a"}, names(items))
}

func TestSortDataReversesATermPrefixedWithAMinus(t *testing.T) {
	items := []sortItem{
		{Name: "b", Rank: 1},
		{Name: "a", Rank: 2},
	}
	require.NoError(t, sortData(items, "-rank", nil))
	assert.Equal(t, []string{"a", "b"}, names(items))
}

// An instant is ordered as an instant. Two nodes of one cluster can report the
// same moment with different utc offsets, and the text of those does not order
// the way the moments do: "2026-01-01T00:30:00+02:00" sorts after
// "2026-01-01T00:00:00-05:00" as text, and before it as a moment.
func TestSortDataOrdersInstantsAndNotTheirText(t *testing.T) {
	east := time.FixedZone("east", 2*3600)
	west := time.FixedZone("west", -5*3600)
	items := []sortItem{
		{Name: "later", StartedAt: time.Date(2026, 1, 1, 0, 30, 0, 0, east)},
		{Name: "earlier", StartedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, west)},
	}
	require.NoError(t, sortData(items, "started_at", nil))
	assert.Equal(t, []string{"later", "earlier"}, names(items),
		"00:30+02:00 is 22:30 UTC the day before, so it comes first")
}

// A listing puts what it knows first, and reversing the order is not a reason
// to lead with what it does not.
func TestSortDataPutsAbsentValuesLastEitherWay(t *testing.T) {
	ended := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	items := []sortItem{
		{Name: "running"},
		{Name: "ended", EndedAt: &ended},
	}
	require.NoError(t, sortData(items, "ended_at", nil))
	assert.Equal(t, []string{"ended", "running"}, names(items))
	require.NoError(t, sortData(items, "-ended_at", nil))
	assert.Equal(t, []string{"ended", "running"}, names(items))
}

// A sort is stable, so the terms that follow decide and the input order
// decides what they leave equal.
func TestSortDataIsStable(t *testing.T) {
	items := []sortItem{
		{Name: "first", Rank: 1},
		{Name: "second", Rank: 1},
		{Name: "third", Rank: 1},
	}
	require.NoError(t, sortData(items, "rank", nil))
	assert.Equal(t, []string{"first", "second", "third"}, names(items))
}

func TestSortDataRejectsAnUnparsableTerm(t *testing.T) {
	items := []sortItem{{Name: "a"}}
	assert.Error(t, sortData(items, "{.a", nil))
}

// A misspelled field that quietly does nothing is worse than one that says so.
func TestSortDataRejectsAFieldNoItemHas(t *testing.T) {
	items := []sortItem{{Name: "b"}, {Name: "a"}}
	err := sortData(items, "nmae", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no such field")
	assert.Equal(t, []string{"b", "a"}, names(items), "and orders nothing")
}

// A field every item has and none has anything in is absent, not unknown: an
// exec that has not ended has an ended_at, and it is empty.
func TestSortDataAcceptsAFieldEveryItemLeavesEmpty(t *testing.T) {
	items := []sortItem{{Name: "b"}, {Name: "a"}}
	assert.NoError(t, sortData(items, "ended_at", nil))
}

// "." names the item itself, for a listing whose items are bare values.
func TestSortDataOrdersBareValuesOnThemselves(t *testing.T) {
	items := []string{"c", "a", "b"}
	require.NoError(t, sortData(items, ".", nil))
	assert.Equal(t, []string{"a", "b", "c"}, items)
	require.NoError(t, sortData(items, "-.", nil))
	assert.Equal(t, []string{"c", "b", "a"}, items)
}

func TestSortDataLeavesWhatItCannotOrder(t *testing.T) {
	items := []sortItem{{Name: "b"}, {Name: "a"}}
	require.NoError(t, sortData(items, "", nil))
	assert.Equal(t, []string{"b", "a"}, names(items), "no expression, no reordering")
	require.NoError(t, sortData(nil, "name", nil))
	require.NoError(t, sortData(sortItem{Name: "a"}, "name", nil), "one item is already in order")
}

// The default is what the listing comes in, "+" extends it, and anything else
// replaces it.
func TestRendererSortOverridesTheDefault(t *testing.T) {
	for _, tc := range []struct {
		defaultSort string
		sort        string
		expected    []string
	}{
		{"rank", "", []string{"c", "b", "a"}}, // stable: rank 1 in input order
		{"rank", "name", []string{"a", "b", "c"}},
		{"rank", "+name", []string{"b", "c", "a"}},
		{"rank", "-name", []string{"c", "b", "a"}},
		{"", "name", []string{"a", "b", "c"}},
	} {
		items := []sortItem{
			{Name: "c", Rank: 1},
			{Name: "a", Rank: 2},
			{Name: "b", Rank: 1},
		}
		r := Renderer{
			DefaultSort: tc.defaultSort,
			Sort:        tc.sort,
			Output:      "json",
			Data:        items,
		}
		_, err := r.Sprint()
		require.NoErrorf(t, err, "default %q sort %q", tc.defaultSort, tc.sort)
		assert.Equalf(t, tc.expected, names(items), "default %q sort %q", tc.defaultSort, tc.sort)
	}
}

// A reader sees TYPE, not data.status.type, so that is what they must be able
// to sort on.
func TestSortDataOrdersOnAColumnName(t *testing.T) {
	columns := tabColumns("tab=NAME:name,RANK:rank")
	items := []sortItem{
		{Name: "c", Rank: 1},
		{Name: "a", Rank: 2},
		{Name: "b", Rank: 1},
	}
	require.NoError(t, sortData(items, "NAME", columns))
	assert.Equal(t, []string{"a", "b", "c"}, names(items))

	require.NoError(t, sortData(items, "-RANK", columns))
	assert.Equal(t, []string{"a", "b", "c"}, names(items), "rank 2 first, then rank 1 in order")

	// The header is matched whatever its case, because a reader retypes what
	// they saw and a shell is not a place to hold shift.
	require.NoError(t, sortData(items, "name", columns))
	assert.Equal(t, []string{"a", "b", "c"}, names(items))
}

// A listing can carry more than it shows, so a field the table has no column
// for is still a sort key.
func TestSortDataStillOrdersOnAFieldNoColumnShows(t *testing.T) {
	columns := tabColumns("tab=NAME:name")
	items := []sortItem{{Name: "a", Rank: 2}, {Name: "b", Rank: 1}}
	require.NoError(t, sortData(items, "rank", columns))
	assert.Equal(t, []string{"b", "a"}, names(items))
}

// A column shown in a format, as a size, orders on its field: the bytes, not
// the text the table shows.
func TestSortDataOrdersOnAColumnShownInAFormat(t *testing.T) {
	columns := tabColumns("tab=NAME:name,SIZE:rank|size,OBJECT:name|ref")
	assert.Equal(t, "rank", columns["SIZE"])
	assert.Equal(t, "name", columns["OBJECT"])
	items := []sortItem{{Name: "a", Rank: 2048}, {Name: "b", Rank: 606}, {Name: "c", Rank: 1048576}}
	require.NoError(t, sortData(items, "size", columns))
	assert.Equal(t, []string{"b", "a", "c"}, names(items))
	require.NoError(t, sortDataByColumns(items, "tab=SIZE:rank|size,NAME:name"))
	assert.Equal(t, []string{"b", "a", "c"}, names(items))
}

// The error says what the names could have been.
func TestSortDataNamesTheColumnsItRejects(t *testing.T) {
	columns := tabColumns("tab=NAME:name,RANK:rank")
	err := sortData([]sortItem{{Name: "a"}, {Name: "b"}}, "TYPE", columns)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Columns: NAME, RANK")
}

// The columns are read from whichever of the two is the table, so a listing
// asked for as json still sorts on the names its table would have shown.
func TestTabColumnsReadsTheDefaultWhenTheOutputIsNotATable(t *testing.T) {
	assert.Equal(t, map[string]string{"TYPE": "data.status.type"},
		tabColumns("json", "tab=TYPE:data.status.type"))
	assert.Empty(t, tabColumns("json", "yaml"))
}

// The lists the api answers with wrap their rows in an Items field. Ordering
// has to reach through that the way the table renderer does, or it quietly
// does nothing to the listings that most need it.
type sortWrapper struct {
	Kind  string     `json:"kind"`
	Items []sortItem `json:"items"`
}

func (t sortWrapper) GetItems() any { return t.Items }

func TestSortDataReachesThroughAListingWrapper(t *testing.T) {
	w := sortWrapper{Kind: "ItemList", Items: []sortItem{
		{Name: "c", Rank: 1},
		{Name: "a", Rank: 2},
		{Name: "b", Rank: 1},
	}}
	require.NoError(t, sortData(w, "name", nil))
	assert.Equal(t, []string{"a", "b", "c"}, names(w.Items),
		"the slice a wrapper hands back shares its backing array")
}

func TestSortDataRejectsAnUnknownColumnOfAWrappedListing(t *testing.T) {
	w := sortWrapper{Items: []sortItem{{Name: "a"}, {Name: "b"}}}
	assert.Error(t, sortData(w, "nmae", nil))
}

// A listing whose command chose no order, and whose caller asks for none, is
// ordered on its columns, left to right, so it comes the same at each run,
// whether it is read as a table or as json.
func TestRendererOrdersOnTheColumnsByDefault(t *testing.T) {
	for _, output := range []string{"json", "tab=NAME:name,RANK:rank"} {
		items := []sortItem{
			{Name: "b", Rank: 2},
			{Name: "a", Rank: 3},
			{Name: "b", Rank: 1},
		}
		r := Renderer{
			DefaultOutput: "tab=NAME:name,RANK:rank",
			Output:        output,
			Data:          items,
		}
		_, err := r.Sprint()
		require.NoError(t, err, output)
		assert.Equal(t, []string{"a", "b", "b"}, names(items), output)
		assert.Equal(t, []int{3, 1, 2}, []int{items[0].Rank, items[1].Rank, items[2].Rank}, output)
	}
}

// The columns a default order can not read, or no item carries, are passed
// over rather than refused: the caller did not name them.
func TestRendererOrdersOnTheColumnsItCanRead(t *testing.T) {
	items := []sortItem{
		{Name: "b"},
		{Name: "a"},
	}
	r := Renderer{
		DefaultOutput: "tab=GHOST:ghost,BAD:{[,NAME:name",
		Output:        "json",
		Data:          items,
	}
	_, err := r.Sprint()
	require.NoError(t, err)
	assert.Equal(t, []string{"a", "b"}, names(items))
}

// The digit runs of a text compare as the numbers they write: disk#2 comes
// before disk#10, and n2 before n10.
func TestNaturalCompare(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want int
	}{
		{"disk#2", "disk#10", -1},
		{"n10", "n2", 1},
		{"hb#1.rx", "hb#1.tx", -1},
		{"a", "a", 0},
		{"a", "ab", -1},
		{"n02", "n2", -1},
		{"n2a", "n2b", -1},
		{"fs#1", "disk#1", 1},
	} {
		assert.Equal(t, tc.want, naturalCompare(tc.a, tc.b), "%s vs %s", tc.a, tc.b)
	}
}
