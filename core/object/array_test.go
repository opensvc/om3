package object

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/key"
)

// An array object holds the keywords of an array section of the cluster
// configuration in its DEFAULT section, the ones of its type, and keys, as
// a sec does; a pool object the ones of a pool section, and no key.
func TestTheArrayAndPoolObjectsHoldTheKeywordsOfTheirSection(t *testing.T) {
	env := testhelper.Setup(t)
	env.InstallFile("../../testdata/cluster.conf", "etc/cluster.conf")
	_, err := SetClusterConfig()
	require.NoError(t, err)

	p := naming.Path{Namespace: naming.NsSys, Kind: naming.KindArray, Name: "san1"}
	a, err := NewArray(p, WithConfigData([]byte("[DEFAULT]\ntype = freenas\napi = https://san1.example/api/v2.0\nusername = om\npassword = from . key password\ninsecure = true\n")))
	require.NoError(t, err)
	alerts, err := a.ValidateConfig(context.Background())
	require.NoError(t, err)
	assert.Empty(t, alerts)
	assert.Equal(t, "om", a.Config().GetString(key.New("DEFAULT", "username")))
	var ds DataStore = a
	assert.NotNil(t, ds, "an array holds keys")

	other, err := NewArray(p, WithConfigData([]byte("[DEFAULT]\ntype = freenas\napi = https://san1.example/api/v2.0\nclient_id = x\n")))
	require.NoError(t, err)
	alerts, err = other.ValidateConfig(context.Background())
	require.NoError(t, err)
	assert.NotEmpty(t, alerts, "a keyword of another type")

	pp := naming.Path{Namespace: naming.NsSys, Kind: naming.KindPool, Name: "fast"}
	pl, err := NewPool(pp, WithConfigData([]byte("[DEFAULT]\ntype = freenas\narray = san1\ndiskgroup = data\n")))
	require.NoError(t, err)
	alerts, err = pl.ValidateConfig(context.Background())
	require.NoError(t, err)
	assert.Empty(t, alerts)
	assert.Equal(t, "san1", pl.Config().GetString(key.New("DEFAULT", "array")))
}
