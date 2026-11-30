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
