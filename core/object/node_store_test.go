package object_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/testhelper"

	_ "github.com/opensvc/om3/v3/drivers/storetar"
)

// A store of a sec is named from <sec> store#<name>, a ./ path naming a sec
// of the namespace of the object using it, which the sec must share with,
// and is reached over the network. A bare name is a store of the cluster
// configuration, never one of a sec.
func TestStoreOfASec(t *testing.T) {
	env := testhelper.Setup(t)
	env.InstallFile("../../testdata/nodes_info.json", "var/nodes_info.json")
	env.InstallFile("../../testdata/cluster.conf", "etc/cluster.conf")
	_, err := object.SetClusterConfig()
	require.NoError(t, err)

	stores := naming.Path{Namespace: "backup", Kind: naming.KindSec, Name: "stores"}
	sec, err := object.NewSec(stores, object.WithConfigData([]byte(`[DEFAULT]
share = prd1

[store#remote]
type = tar
url = sftp://backup@sftp.example/srv/backups

[store#local]
type = tar
url = /srv/backups
`)))
	require.NoError(t, err)
	require.NoError(t, sec.Config().Commit())

	n, err := object.NewNode(object.WithVolatile(true))
	require.NoError(t, err)
	reader := func(ns string) naming.Path { return naming.Path{Namespace: ns, Kind: naming.KindSvc, Name: "web"} }

	s, err := n.Store("from ./sec/stores store#remote", reader("backup"))
	require.NoError(t, err, "a ./ path of the namespace of the reader")
	assert.Equal(t, "from backup/sec/stores store#remote", s.Ref())

	_, err = n.Store("from backup/sec/stores store#remote", reader("prd1"))
	assert.NoError(t, err, "a namespace the sec shares with")

	// A namespace the sec does not share with learns nothing of it: the
	// same refusal whether the sec, or the store, exists or not, and no
	// word of the namespaces it shares with.
	refused := `store "from backup/sec/stores store#remote": not usable from the prd2 namespace`
	_, err = n.Store("from backup/sec/stores store#remote", reader("prd2"))
	assert.ErrorIs(t, err, object.ErrStoreNotUsable)
	assert.EqualError(t, err, refused)
	_, err = n.Store("from backup/sec/stores store#nope", reader("prd2"))
	assert.EqualError(t, err, `store "from backup/sec/stores store#nope": not usable from the prd2 namespace`, "a store the sec does not declare")
	_, err = n.Store("from backup/sec/nope store#remote", reader("prd2"))
	assert.EqualError(t, err, `store "from backup/sec/nope store#remote": not usable from the prd2 namespace`, "a sec that does not exist")
	_, err = n.Store("from ./sec/nope store#remote", reader("backup"))
	assert.ErrorContains(t, err, "does not exist", "the namespace of the sec is told")

	_, err = n.Store("from ./sec/stores store#local", reader("backup"))
	assert.ErrorContains(t, err, "reached over the network")

	_, err = n.Store("from ./sec/stores store#nope", reader("backup"))
	assert.ErrorContains(t, err, "no store#nope section")

	_, err = n.Store("remote", reader("backup"))
	assert.ErrorContains(t, err, "no system/store/remote object, nor store#remote section in the cluster configuration", "a bare name is a store the cluster offers")
	_, err = n.Store("DEFAULT", reader("backup"))
	assert.ErrorContains(t, err, "nor store#DEFAULT section in the cluster configuration", "the DEFAULT section is no store")

	items := n.ListStores()
	refs := make([]string, len(items))
	for i, item := range items {
		refs[i] = item.Store
	}
	assert.Contains(t, refs, "from backup/sec/stores store#remote")
}

// A store object is named by its path, ./store/<name> for one of the
// namespace of the object using it, and is used by the namespaces its share
// admits. One of a namespace is reached over the network, its url held to
// the endpoint rules. One of the system namespace is root's: it may be a
// directory of each node, and its url is not held to the rules.
func TestStoreObject(t *testing.T) {
	env := testhelper.Setup(t)
	env.InstallFile("../../testdata/nodes_info.json", "var/nodes_info.json")
	env.InstallFile("../../testdata/cluster.conf", "etc/cluster.conf")
	_, err := object.SetClusterConfig()
	require.NoError(t, err)
	var checked []string
	t.Cleanup(object.SetCheckStoreEndpoint(func(url string) error {
		checked = append(checked, url)
		return nil
	}))
	mk := func(p naming.Path, conf string) {
		t.Helper()
		s, err := object.NewStore(p, object.WithConfigData([]byte(conf)))
		require.NoError(t, err)
		require.NoError(t, s.Config().Commit())
	}
	mk(naming.Path{Namespace: "backup", Kind: naming.KindStore, Name: "remote"}, "[DEFAULT]\ntype = tar\nurl = sftp://backup@sftp.example/srv/backups\nshare = prd1\n")
	mk(naming.Path{Namespace: "backup", Kind: naming.KindStore, Name: "local"}, "[DEFAULT]\ntype = tar\nurl = /srv/backups\n")
	mk(naming.Path{Namespace: "system", Kind: naming.KindStore, Name: "main"}, "[DEFAULT]\ntype = tar\nurl = /srv/backups\nshared = true\nshare = *\n")

	n, err := object.NewNode(object.WithVolatile(true))
	require.NoError(t, err)
	reader := func(ns string) naming.Path { return naming.Path{Namespace: ns, Kind: naming.KindSvc, Name: "web"} }

	s, err := n.Store("./store/remote", reader("backup"))
	require.NoError(t, err)
	assert.Equal(t, "backup/store/remote", s.Ref())
	assert.Equal(t, []string{"sftp://backup@sftp.example/srv/backups"}, checked)

	_, err = n.Store("backup/store/remote", reader("prd1"))
	assert.NoError(t, err, "a namespace the store shares with")
	_, err = n.Store("backup/store/remote", reader("prd2"))
	assert.EqualError(t, err, `store "backup/store/remote": not usable from the prd2 namespace`)
	_, err = n.Store("backup/store/nope", reader("prd2"))
	assert.EqualError(t, err, `store "backup/store/nope": not usable from the prd2 namespace`, "a store that does not exist")
	_, err = n.Store("./store/nope", reader("backup"))
	assert.ErrorContains(t, err, "does not exist")
	_, err = n.Store("./store/local", reader("backup"))
	assert.ErrorContains(t, err, "reached over the network")
	_, err = n.Store("./sec/remote", reader("backup"))
	assert.ErrorContains(t, err, "is not a store")

	checked = nil
	s, err = n.Store("system/store/main", reader("prd2"))
	require.NoError(t, err, "a store of the system namespace may be a directory of the node")
	assert.Equal(t, "system/store/main", s.Ref())
	assert.Empty(t, checked, "its url is root's")

	s, err = n.Store("main", reader("prd2"))
	require.NoError(t, err, "a bare name is the store the cluster offers")
	assert.Equal(t, "system/store/main", s.Ref())
	mk(naming.Path{Namespace: "system", Kind: naming.KindStore, Name: "prd1only"}, "[DEFAULT]\ntype = tar\nurl = /srv/backups\nshare = prd1\n")
	_, err = n.Store("prd1only", reader("prd1"))
	assert.NoError(t, err, "a bare name of a store sharing with the namespace")
	_, err = n.Store("prd1only", reader("prd2"))
	assert.EqualError(t, err, `store "prd1only": not usable from the prd2 namespace`, "the share is the one of the object a bare name names")

	items := n.ListStores()
	refs := make([]string, len(items))
	for i, item := range items {
		refs[i] = item.Store
	}
	assert.Contains(t, refs, "backup/store/remote")
	assert.Contains(t, refs, "system/store/main")
}
