package object

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/core/naming"
)

func options(kws []*keywords.Keyword) []string {
	l := make([]string, len(kws))
	for i, kw := range kws {
		l[i] = kw.Option
	}
	return l
}

// The DEFAULT section of a store object is typed by its keywords: before its
// type is chosen it is the keywords of every type, the type among them, and
// the keywords of a type are the ones of the section of that type. The
// typed keywords of a store object do not type the DEFAULT section of the
// other kinds.
func TestStoreObjectDefaultKeywords(t *testing.T) {
	kws, err := keywordStore.DriverKeywords("DEFAULT", "", naming.KindStore)
	require.NoError(t, err)
	assert.Subset(t, options(kws), []string{"type", "share", "keep", "schedule"})
	assert.NotContains(t, options(kws), "passphrase", "a keyword of the plakar type")
	assert.NotContains(t, options(kws), "url", "the url of each type is its own")

	kws, err = keywordStore.DriverKeywords("DEFAULT", "plakar", naming.KindStore)
	require.NoError(t, err)
	assert.Subset(t, options(kws), []string{"type", "url", "share", "passphrase"})

	for _, kind := range []naming.Kind{naming.KindSvc, naming.KindSec, naming.KindVol} {
		_, err := keywordStore.DriverKeywords("DEFAULT", "", kind)
		assert.NoError(t, err, kind)
		assert.NotContains(t, keywordStore.KeywordsByDriver(kind), keywords.Index{"DEFAULT", "plakar"}, kind)
	}
}
