package keywords

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/util/key"
)

// The index of a store answers every lookup as the scan of the store does:
// the first keyword of the option or of an alias, in the order of the store,
// of the kind, the type and the section asked.
func TestAStoreIndexAnswersAsTheScanOfItsStore(t *testing.T) {
	store := Store{
		{Option: "size", Section: "fs", Types: []string{"tmpfs"}},
		{Option: "size", Section: "disk"},
		{Option: "size", Aliases: []string{"sz", "sz"}, Section: "fs"},
		{Option: "nodes", Section: "DEFAULT", Kind: naming.NewKinds(naming.KindSvc)},
		{Option: "nodes", Section: "DEFAULT", Kind: naming.NewKinds(naming.KindVol)},
		{Option: "disable", Aliases: []string{"disable"}},
		{Option: "sz", Section: "app"},
	}
	idx := NewStoreIndex(store)
	sections := []string{"fs#1", "fs", "disk#2", "DEFAULT", "app#1", "*", "ip#1"}
	options := []string{"size", "sz", "size@n1", "nodes", "disable", "disable@nodes", "nosuch"}
	types := []string{"", "tmpfs", "ext4"}
	kinds := []naming.Kind{naming.KindSvc, naming.KindVol, naming.KindInvalid}
	n := 0
	for _, section := range sections {
		for _, option := range options {
			for _, typ := range types {
				for _, kind := range kinds {
					k := key.New(section, option)
					assert.Same(t, store.Lookup(k, kind, typ), idx.Lookup(k, kind, typ), "%s kind=%s type=%q", k, kind, typ)
					n++
				}
			}
		}
	}
	assert.Equal(t, 7*7*3*3, n)
	assert.Equal(t, store[0], idx.Lookup(key.New("fs#1", "size"), naming.KindSvc, "tmpfs"), "the first of the store")
	assert.Equal(t, store[2], idx.Lookup(key.New("fs#1", "sz"), naming.KindSvc, "ext4"), "an alias")
}
