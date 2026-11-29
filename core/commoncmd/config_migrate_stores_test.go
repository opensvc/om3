package commoncmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/xconfig"
)

// The store object of a section holds its options as written, scopes
// included, and share = * unless the section says a share.
func TestStoreObjectConfig(t *testing.T) {
	cfg, err := xconfig.NewObject("", []byte(`[store#tar1]
type = tar
url = /srv/backups
url@n2 = /srv/backups2
keep = 3

[store#shared]
type = plakar
url = sftp://b@sftp.example/srv
share = ns1
`))
	require.NoError(t, err)
	assert.Equal(t, "[DEFAULT]\ntype = tar\nurl = /srv/backups\nurl@n2 = /srv/backups2\nkeep = 3\nshare = *\n", string(storeObjectConfig(cfg, "tar1")))
	assert.Equal(t, "[DEFAULT]\ntype = plakar\nurl = sftp://b@sftp.example/srv\nshare = ns1\n", string(storeObjectConfig(cfg, "shared")))
}

// The references to a store named bare are written as the path of its store
// object: the store of the sync resources and the restore_from, scopes
// included. A store of a sec, and a store not migrated, are left.
func TestStoreReferenceSets(t *testing.T) {
	cfg, err := xconfig.NewObject("", []byte(`[DEFAULT]
restore_from = tar1 tbk/svc/c1 8f90e6f4
restore_from@n2 = other tbk/svc/c1 8f90e6f4

[sync#1]
type = store
store = tar1
store@n2 = tar1

[sync#2]
type = store
store = from ./sec/stores store#remote

[sync#3]
type = rsync
store = tar1

[sync#4]
type = store
store = other
`))
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{
		"DEFAULT.restore_from=system/store/tar1 tbk/svc/c1 8f90e6f4",
		"sync#1.store=system/store/tar1",
		"sync#1.store@n2=system/store/tar1",
	}, storeReferenceSets(cfg, []string{"tar1"}))
}
