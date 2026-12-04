package commoncmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A name alone in the selector of a kind command is a name of the kind, in
// the namespace given, any when none is: a path, a filter and the operators
// are kept as written. A name alone of a svc stays the svc of the root
// namespace, unless a namespace is given.
func TestKindRelativeSelector(t *testing.T) {
	for _, tc := range []struct {
		s, kind, ns, want string
	}{
		{"tb*", "vol", "", "*/vol/tb*"},
		{"tb*", "vol", "tbk", "tbk/vol/tb*"},
		{"tb*+!*volatile", "vol", "", "*/vol/tb*+!*/vol/*volatile"},
		{"a,b", "sec", "ns1", "ns1/sec/a,ns1/sec/b"},
		{"tbk/vol/c2*", "vol", "ns1", "tbk/vol/c2*"},
		{"tbk/*", "vol", "", "tbk/*"},
		{"env=prod", "vol", "", "env=prod"},
		{"tb*+env=prod", "vol", "tbk", "tbk/vol/tb*+env=prod"},
		{"web", "svc", "", "web"},
		{"web", "svc", "prod", "prod/svc/web"},
		{"", "vol", "tbk", ""},
		{"-", "vol", "tbk", "-"},
		// <namespace>//<name>, the kind implied, in every kind.
		{"tbk//c2*", "vol", "", "tbk/vol/c2*"},
		{"tbk//c2*", "vol", "ns1", "tbk/vol/c2*"},
		{"*//data", "sec", "", "*/sec/data"},
		{"prod//web", "svc", "", "prod/svc/web"},
		{"!test//tar1+*//tar*", "store", "", "!test/store/tar1+*/store/tar*"},
		// A name alone of a kind the system namespace offers is the
		// one of the system namespace, as a keyword reads it.
		{"tar1", "store", "", "system/store/tar1"},
		{"ce*,test//ceph", "array", "", "system/array/ce*,test/array/ceph"},
		{"bob", "usr", "", "system/usr/bob"},
		{"mirror", "registry", "", "system/registry/mirror"},
		{"default", "pool", "", "system/pool/default"},
		{"lan", "network", "", "system/network/lan"},
		{"sansw1", "switch", "", "system/switch/sansw1"},
		{"test/store/tar1", "store", "", "test/store/tar1"},
		// Not a <namespace>//<name>: kept as written.
		{"a//b/c", "store", "", "a//b/c"},
		// A filter whose value holds a //.
		{"env=https://x", "registry", "", "env=https://x"},
		{"tb*+!env=https://x", "store", "", "system/store/tb*+!env=https://x"},
		{"url:https://x", "vol", "tbk", "url:https://x"},
	} {
		assert.Equal(t, tc.want, KindRelativeSelector(tc.s, tc.kind, tc.ns), "%q %s -n %q", tc.s, tc.kind, tc.ns)
	}
}

// The namespace alone selects its objects of the kind, and a name alone is
// one of the namespace.
func TestMergeSelectorWithANamespace(t *testing.T) {
	defer func() { SelectorNamespace = "" }()
	SelectorNamespace = "tbk"
	assert.Equal(t, "tbk/vol/*+*/vol/*", MergeSelector("", "", "vol", "*/vol/*"))
	assert.Equal(t, "tbk/vol/c2*+*/vol/*", MergeSelector("", "c2*", "vol", ""))
	SelectorNamespace = ""
	assert.Equal(t, "*/vol/tb*+*/vol/*", MergeSelector("", "tb*", "vol", ""))
	assert.Equal(t, "*/vol/*", MergeSelector("", "", "vol", "*/vol/*"))
}
