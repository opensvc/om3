package commoncmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The stores are selected as the objects of the store kind: a store of a
// sec by the path of the store object of its namespace, a store of the
// cluster configuration by the one of the system namespace.
func TestSelectStores(t *testing.T) {
	defer func() { SelectorNamespace = "" }()
	refs := []string{"from test/sec/stores store#plakar1", "from test/sec/stores store#tar2", "system/store/tar1", "tar0", "tbk/store/remote"}
	id := func(s string) string { return s }
	sel := func(selector, ns string) []string {
		t.Helper()
		SelectorNamespace = ns
		l, err := SelectStores(refs, id, selector)
		require.NoError(t, err)
		return l
	}
	assert.Equal(t, refs, sel("", ""))
	assert.Equal(t, []string{"from test/sec/stores store#plakar1", "from test/sec/stores store#tar2"}, sel("", "test"))
	assert.Equal(t, []string{"system/store/tar1", "tar0"}, sel("", "system"))
	assert.Equal(t, []string{"from test/sec/stores store#tar2", "system/store/tar1", "tar0"}, sel("tar*", ""))
	assert.Equal(t, []string{"tbk/store/remote"}, sel("tbk/store/*", ""))
}
