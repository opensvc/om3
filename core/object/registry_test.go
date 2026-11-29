package object

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/testhelper"
)

// The auth config of a registry names its server alone, with its username
// and its password key, and no auth at all with no username.
func TestRegistryAuthConfig(t *testing.T) {
	env := testhelper.Setup(t)
	env.InstallFile("../../testdata/cluster.conf", "etc/cluster.conf")
	_, err := SetClusterConfig()
	require.NoError(t, err)

	p := naming.Path{Namespace: "ns1", Kind: naming.KindRegistry, Name: "corp"}
	reg, err := NewRegistry(p, WithConfigData([]byte("[DEFAULT]\nserver = registry.example.com:5000\nusername = puller\n")))
	require.NoError(t, err)
	require.NoError(t, reg.AddKey(RegistryPasswordKey, []byte("s3cr3t")))
	assert.Equal(t, "registry.example.com:5000", reg.Server())
	b, err := reg.AuthConfig()
	require.NoError(t, err)
	var cfg map[string]map[string]map[string]string
	require.NoError(t, json.Unmarshal(b, &cfg))
	assert.Equal(t, map[string]map[string]map[string]string{"auths": {"registry.example.com:5000": {"auth": "cHVsbGVyOnMzY3IzdA=="}}}, cfg)

	anonymous, err := NewRegistry(naming.Path{Namespace: "ns1", Kind: naming.KindRegistry, Name: "public"}, WithConfigData([]byte("[DEFAULT]\nserver = ghcr.io\n")))
	require.NoError(t, err)
	b, err = anonymous.AuthConfig()
	require.NoError(t, err)
	assert.JSONEq(t, `{"auths":{}}`, string(b))

	noPassword, err := NewRegistry(naming.Path{Namespace: "ns1", Kind: naming.KindRegistry, Name: "nopass"}, WithConfigData([]byte("[DEFAULT]\nserver = ghcr.io\nusername = u\n")))
	require.NoError(t, err)
	_, err = noPassword.AuthConfig()
	assert.ErrorContains(t, err, "password")
}

func TestValidRegistryServer(t *testing.T) {
	for _, s := range []string{"registry.example.com", "registry.example.com:5000", "127.0.0.1:5055", "[fd00::1]:5000", "ghcr.io"} {
		assert.NoError(t, validRegistryServer(s), s)
	}
	for _, s := range []string{"", "https://ghcr.io", "ghcr.io/org", "user@ghcr.io", "ghcr.io:", "a:b:c", ":5000"} {
		assert.Error(t, validRegistryServer(s), s)
	}
}
