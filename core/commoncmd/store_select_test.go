package commoncmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
)

// The stores are selected as the objects of the store kind: a store of a
// sec by the path of the store object of its namespace, a store of the
// cluster configuration by the one of the system namespace. A name alone is
// a store of the system namespace, <namespace>//<name> one of another.
func TestSelectStores(t *testing.T) {
	refs := []string{"from test/sec/stores store#plakar1", "from test/sec/stores store#tar2", "system/store/tar1", "tar0", "tbk/store/remote"}
	id := func(s string) string { return s }
	sel := func(selector string) []string {
		t.Helper()
		l, err := SelectStores(refs, id, selector)
		require.NoError(t, err)
		return l
	}
	assert.Equal(t, refs, sel(""))
	assert.Equal(t, []string{"from test/sec/stores store#plakar1", "from test/sec/stores store#tar2"}, sel("test//*"))
	assert.Equal(t, []string{"system/store/tar1", "tar0"}, sel("*"))
	assert.Equal(t, []string{"system/store/tar1", "tar0"}, sel("tar*"), "a name alone is of the system namespace")
	assert.Equal(t, []string{"from test/sec/stores store#tar2", "system/store/tar1", "tar0"}, sel("*//tar*"))
	assert.Equal(t, []string{"from test/sec/stores store#tar2"}, sel("test//tar2"))
	assert.Equal(t, []string{"tbk/store/remote"}, sel("tbk/store/*"))
	assert.Equal(t, []string{"tbk/store/remote"}, sel("tbk//remote"))
}

// The pools, networks and arrays a listing shows are selected as the objects
// of their kind, as the path form "om system/pool/default ls" selects: a bare
// name is the one of the system namespace, a pool of another namespace is
// named by its path.
func TestSelectOfKind(t *testing.T) {
	defer func() { SelectorNamespace = "" }()
	names := []string{"default", "shm", "fast", "test/pool/rados1"}
	path := func(s string) naming.Path { return KindPath(naming.KindPool, s) }
	sel := func(selector, ns string) []string {
		t.Helper()
		SelectorNamespace = ns
		l, err := SelectOfKind(names, naming.KindPool, path, selector)
		require.NoError(t, err)
		return l
	}
	assert.Equal(t, names, sel("", ""), "all with no selector")
	assert.Equal(t, []string{"default"}, sel("system/pool/default", ""), "the path form")
	assert.Equal(t, []string{"default"}, sel("default", ""), "a bare name is of the system namespace")
	assert.Equal(t, []string{"test/pool/rados1"}, sel("test/pool/rados1", ""))
	assert.Equal(t, []string{"test/pool/rados1"}, sel("test//rados1", ""), "the namespace and the name, the kind implied")
	_, err := SelectOfKind(names, naming.KindPool, path, "rados1")
	assert.ErrorContains(t, err, "not found", "a name alone is not of another namespace")
	assert.Equal(t, []string{"default", "fast", "test/pool/rados1"}, sel("default,*//*a*", ""))
	assert.Equal(t, []string{"default", "shm", "fast"}, sel("system/pool/*", ""))
	_, err = SelectOfKind(names, naming.KindPool, path, "system/pool/missing")
	assert.Error(t, err, "a pool the selector names and the node has not, as for a store")
	assert.Equal(t, naming.Path{Namespace: naming.NsSys, Kind: naming.KindArray, Name: "freenas"}, KindPath(naming.KindArray, "freenas"))
	assert.Equal(t, naming.Path{Namespace: "test", Kind: naming.KindPool, Name: "rados1"}, KindPath(naming.KindPool, "test/pool/rados1"))
}

// A command acting on one store, as the removal of a snapshot, takes the one
// the selector names, by its path or its name: none, or several, is an
// error naming them.
func TestOneStore(t *testing.T) {
	defer func() { SelectorNamespace = "" }()
	refs := []string{"system/store/tar1", "tar0", "test/store/tar1", "test/store/tar2", "test/store/plakar1"}
	for selector, want := range map[string]string{
		"tar1":              "system/store/tar1",
		"system/store/tar1": "system/store/tar1",
		"tar0":              "tar0",
		"test/store/tar2":   "test/store/tar2",
		"test//tar1":        "test/store/tar1",
	} {
		got, err := OneStore(refs, selector)
		require.NoError(t, err, selector)
		assert.Equal(t, want, got, selector)
	}
	_, err := OneStore(refs, "")
	assert.ErrorContains(t, err, "name the store with -s")
	_, err = OneStore(refs, "test/store/tar*")
	assert.ErrorContains(t, err, "2 stores selected")
	_, err = OneStore(refs, "*//tar1")
	assert.ErrorContains(t, err, "2 stores selected")
	_, err = OneStore(refs, "tar2")
	assert.ErrorContains(t, err, "not found", "a name alone is not of another namespace")
}

// The kind listings name an object of the system namespace by its name
// alone, as a keyword names it, and the others by <namespace>//<name>; an
// array of the cluster configuration by its section name, with no object.
func TestKindRef(t *testing.T) {
	assert.Equal(t, "tar1", KindRef("system/store/tar1"))
	assert.Equal(t, "test//tar2", KindRef("test/store/tar2"))
	assert.Equal(t, "from ns1/sec/s1 store#x", KindRef("from ns1/sec/s1 store#x"))
	assert.Equal(t, ArrayLine{Array: "freenas", Object: "system/array/freenas", Type: "freenas"}, NewArrayLine("freenas", "freenas", "system/array/freenas"))
	assert.Equal(t, ArrayLine{Array: "ns1//ceph1", Object: "ns1/array/ceph1", Type: "ceph"}, NewArrayLine("ceph1", "ceph", "ns1/array/ceph1"))
	assert.Equal(t, ArrayLine{Array: "a1", Type: "pure"}, NewArrayLine("a1", "pure", ""))
}

// A listing selects every object of its kind by default, every object of
// any kind for "om any ls", and says whether the user selected them.
func TestObjectListSelector(t *testing.T) {
	s, selected := ObjectListSelector("", "")
	assert.Equal(t, "**", s)
	assert.False(t, selected)
	s, selected = ObjectListSelector("vol", "")
	assert.Equal(t, "*/vol/*", s)
	assert.False(t, selected)
	s, selected = ObjectListSelector("", "test/**")
	assert.Equal(t, "test/**", s)
	assert.True(t, selected)
	_, selected = ObjectListSelector("vol", "v1")
	assert.True(t, selected)
}
