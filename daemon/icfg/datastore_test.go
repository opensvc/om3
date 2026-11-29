package icfg

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/testhelper"
)

// The summary of an object holding keys counts its keys and their size as
// stored, says its share, and the server of a registry or the type and url
// of a store. An object of another kind has none.
func TestDataStoreConfig(t *testing.T) {
	env := testhelper.Setup(t)
	env.InstallFile("../../testdata/cluster.conf", "etc/cluster.conf")
	_, err := object.SetClusterConfig()
	require.NoError(t, err)
	configOf := func(p naming.Path, conf string) *xconfig.T {
		t.Helper()
		o, err := object.New(p, object.WithConfigData([]byte(conf)), object.WithVolatile(true))
		require.NoError(t, err)
		return o.(object.Configurer).Config()
	}
	cf := configOf(naming.Path{Namespace: "ns1", Kind: naming.KindRegistry, Name: "corp"}, "[DEFAULT]\nshare = ns1 ns2\nserver = registry.example.com:5000\nusername = puller\n\n[data]\na = abc\npassword = crypt:xxxxx\n")
	ds := dataStoreConfig(naming.KindRegistry, cf)
	require.NotNil(t, ds)
	assert.Equal(t, 2, ds.Keys)
	assert.Equal(t, int64(len("abc")+len("crypt:xxxxx")), ds.Size)
	assert.Equal(t, []string{"ns1", "ns2"}, ds.Share)
	assert.Equal(t, "registry.example.com:5000", ds.Server)
	assert.Equal(t, "puller", ds.Username)

	cf = configOf(naming.Path{Namespace: "ns1", Kind: naming.KindStore, Name: "b"}, "[DEFAULT]\ntype = tar\nurl = /srv/b\n")
	ds = dataStoreConfig(naming.KindStore, cf)
	require.NotNil(t, ds)
	assert.Equal(t, 0, ds.Keys)
	assert.Nil(t, ds.Share, "no share written")
	assert.Equal(t, "tar", ds.Type)
	assert.Equal(t, "/srv/b", ds.URL)
	assert.Empty(t, ds.Server)

	assert.Nil(t, dataStoreConfig(naming.KindSvc, cf))
}
