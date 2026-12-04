package omcmd

import (
	"encoding/json"
	"io"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/core/object"
)

// captureStdout returns what f writes on the standard output.
func captureStdout(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	stdout := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = stdout }()
	f()
	require.NoError(t, w.Close())
	b, err := io.ReadAll(r)
	require.NoError(t, err)
	return string(b)
}

func jsonOpts() OptsGlobal {
	return OptsGlobal{OptsGlobal: commoncmd.OptsGlobal{Output: "json"}}
}

// listOf reads a list the machine formats print, {kind, items}.
func listOf(t *testing.T, s string) (string, []map[string]any) {
	t.Helper()
	var l struct {
		Kind  string           `json:"kind"`
		Items []map[string]any `json:"items"`
	}
	require.NoError(t, json.Unmarshal([]byte(s), &l), s)
	require.NotNil(t, l.Items, s)
	return l.Kind, l.Items
}

// A push failing is said in its row, and in the error the command returns,
// which counts the arrays not pushed, for the exit code: a skipped array is
// no failure.
func TestTheArrayPushesFailedAreCounted(t *testing.T) {
	l := []object.ArrayPush{
		{Name: "a1", Type: "pure", Result: object.ArrayPushPushed, Sections: 12},
		{Name: "a2", Type: "freenas", Result: object.ArrayPushSkipped, Message: "the freenas driver reports nothing to the collector"},
		{Name: "a3", Type: "pure", Result: object.ArrayPushFailed, Message: "401 Unauthorized"},
	}
	err := renderArrayPushes(l, nil, OptsGlobal{})
	assert.EqualError(t, err, "1 of 3 arrays not pushed")
	assert.NoError(t, renderArrayPushes(l[:2], nil, OptsGlobal{}))
}

// The pushes are a list the command builds, printed as every list is in the
// machine formats, {kind, items}, an empty one as items [], and said in no
// row of a table.
func TestThePushesAreAListInTheMachineFormats(t *testing.T) {
	out := captureStdout(t, func() {
		_ = renderArrayPushes([]object.ArrayPush{{Name: "a1", Type: "pure", Result: object.ArrayPushPushed}}, nil, jsonOpts())
	})
	kind, items := listOf(t, out)
	assert.Equal(t, "ArrayPushList", kind)
	assert.Len(t, items, 1)

	out = captureStdout(t, func() { _ = renderArrayPushes(make([]object.ArrayPush, 0), nil, jsonOpts()) })
	kind, items = listOf(t, out)
	assert.Equal(t, "ArrayPushList", kind)
	assert.Empty(t, items)

	out = captureStdout(t, func() { _ = renderSwitchPushes(make([]object.SwitchPush, 0), nil, jsonOpts()) })
	kind, items = listOf(t, out)
	assert.Equal(t, "SwitchPushList", kind)
	assert.Empty(t, items)

	assert.Empty(t, captureStdout(t, func() { _ = renderArrayPushes(make([]object.ArrayPush, 0), nil, OptsGlobal{}) }))
	assert.Empty(t, captureStdout(t, func() { _ = renderSwitchPushes(make([]object.SwitchPush, 0), nil, OptsGlobal{}) }))
}

// om array ls and om switch ls print in the machine formats what the api
// answers, as ox does: an ArrayList, a SwitchList, a section with no path.
func TestTheArrayAndSwitchListsAreTheAPIAnswer(t *testing.T) {
	arrays := APIArrayList([]object.ArrayItem{{Name: "a1", Type: "pure"}, {Name: "ceph", Type: "ceph", Path: "test/array/ceph"}})
	b, err := json.Marshal(arrays)
	require.NoError(t, err)
	assert.JSONEq(t, `{"kind":"ArrayList","items":[{"name":"a1","type":"pure"},{"name":"ceph","type":"ceph","path":"test/array/ceph"}]}`, string(b))

	switches := APISwitchList(nil)
	b, err = json.Marshal(switches)
	require.NoError(t, err)
	assert.JSONEq(t, `{"kind":"SwitchList","items":[]}`, string(b))
}
