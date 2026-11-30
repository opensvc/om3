package commoncmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/xconfig"
)

func sourcesOf(t *testing.T, from naming.Path, conf string) []storeSource {
	t.Helper()
	cfg, err := xconfig.NewObject("", []byte(conf))
	require.NoError(t, err)
	l := make([]storeSource, 0)
	for _, section := range cfg.SectionStrings() {
		if name, ok := cutStoreSection(section); ok {
			ns := naming.NsSys
			if !from.IsZero() {
				ns = from.Namespace
			}
			l = append(l, storeSource{from: from, section: section, cfg: cfg, target: naming.Path{Namespace: ns, Kind: naming.KindStore, Name: name}})
		}
	}
	return l
}

// The store object of a section holds its options as written, scopes
// included. One of the cluster configuration is every namespace's, and one
// of a sec is shared as the sec is, the keys it reads from . key copied.
func TestStoreObjectConfig(t *testing.T) {
	cluster := sourcesOf(t, naming.Path{}, "[store#tar1]\ntype = tar\nurl = /srv/backups\nurl@n2 = /srv/backups2\nkeep = 3\n\n[store#shared]\ntype = plakar\nurl = sftp://b@sftp.example/srv\nshare = ns1\n")
	require.Len(t, cluster, 2)
	assert.Equal(t, "[DEFAULT]\ntype = tar\nurl = /srv/backups\nurl@n2 = /srv/backups2\nkeep = 3\nshare = *\n", string(storeObjectConfig(cluster[0])))
	assert.Equal(t, "[DEFAULT]\ntype = plakar\nurl = sftp://b@sftp.example/srv\nshare = ns1\n", string(storeObjectConfig(cluster[1])))
	assert.Empty(t, selfKeys(cluster[0]))

	sec := naming.Path{Namespace: "test", Kind: naming.KindSec, Name: "stores"}
	l := sourcesOf(t, sec, "[DEFAULT]\nshare = tbk dev\n\n[store#plakar1]\ntype = plakar\nurl = sftp://b@sftp.example/p\npassphrase = from . key passphrase\nssh_private_key = from . key ssh\nhost_key = from ./sec/other key host\n")
	require.Len(t, l, 1)
	assert.Equal(t, "test/store/plakar1", l[0].target.String())
	assert.Equal(t, "from test/sec/stores store#plakar1", l[0].ref())
	assert.Equal(t, "[DEFAULT]\ntype = plakar\nurl = sftp://b@sftp.example/p\npassphrase = from . key passphrase\nssh_private_key = from . key ssh\nhost_key = from ./sec/other key host\nshare = tbk dev\n", string(storeObjectConfig(l[0])))
	assert.Equal(t, []string{"passphrase", "ssh"}, selfKeys(l[0]), "the keys of the sec itself, which the store object holds")
}

// The references to the stores migrated are written as the paths of their
// store objects, ./store/<name> in the namespace of the store: the store of
// the sync resources and the restore_from, scopes included, a sec named
// relative to the namespace of the object. Another store is left.
func TestStoreReferenceSets(t *testing.T) {
	migrated := append(sourcesOf(t, naming.Path{}, "[store#tar1]\ntype = tar\nurl = /srv\n"),
		sourcesOf(t, naming.Path{Namespace: "test", Kind: naming.KindSec, Name: "stores"}, "[store#tar2]\ntype = tar\nurl = sftp://b@h/d\n")...)
	cfg, err := xconfig.NewObject("", []byte(`[DEFAULT]
restore_from = tar1 tbk/svc/c1 8f90e6f4
restore_from@n2 = from ./sec/stores store#tar2 test/svc/c1 8f90e6f4

[sync#1]
type = store
store = tar1
store@n2 = tar1

[sync#2]
type = store
store = from ./sec/stores store#tar2

[sync#3]
type = store
store = from other/sec/stores store#tar2

[sync#4]
type = rsync
store = tar1

[sync#5]
type = store
store = other
`))
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{
		"DEFAULT.restore_from=system/store/tar1 tbk/svc/c1 8f90e6f4",
		"DEFAULT.restore_from@n2=./store/tar2 test/svc/c1 8f90e6f4",
		"sync#1.store=system/store/tar1",
		"sync#1.store@n2=system/store/tar1",
		"sync#2.store=./store/tar2",
	}, storeReferenceSets(cfg, naming.Path{Namespace: "test", Kind: naming.KindSvc, Name: "c1"}, migrated))

	assert.Contains(t, storeReferenceSets(cfg, naming.Path{Namespace: "tbk", Kind: naming.KindSvc, Name: "c1"}, migrated), "sync#1.store=system/store/tar1")
}

// A store object is the store of a section when it is the one the migration
// makes of it, its id aside: one shared otherwise, or of another option, is
// not, and the section is kept.
func TestSameStoreOptions(t *testing.T) {
	src := sourcesOf(t, naming.Path{}, "[store#tar1]\ntype = tar\nurl = /srv/backups\n")[0]
	for conf, want := range map[string]bool{
		"[DEFAULT]\nid = 3b5ba0a1-4d0e-4c1b-9c1f-0b7f6c3f2c11\ntype = tar\nurl = /srv/backups\nshare = *\n": true,
		"[DEFAULT]\ntype = tar\nurl = /srv/backups\n":                                                       false,
		"[DEFAULT]\ntype = tar\nurl = /srv/backups\nshare = ns1\n":                                          false,
		"[DEFAULT]\ntype = tar\nurl = /srv/backups\nurl@n2 = /srv/b2\nshare = *\n":                          false,
		"[DEFAULT]\ntype = tar\nurl = /srv/other\nshare = *\n":                                              false,
	} {
		cfg, err := xconfig.NewObject("", []byte(conf))
		require.NoError(t, err)
		assert.Equal(t, want, sameStoreOptions(cfg, src), conf)
	}
}
