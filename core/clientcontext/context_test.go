package clientcontext

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The first cluster added on an account is saved, the configuration directory
// made for it.
func TestSaveMakesTheConfigDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	cfg, err := Load()
	require.NoError(t, err)
	require.NoError(t, cfg.AddCluster("c1", Cluster{Server: "https://n1:1215"}))
	require.NoError(t, cfg.Save())
	st, err := os.Stat(filepath.Join(home, ".config", "opensvc"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), st.Mode().Perm())

	cfg, err = Load()
	require.NoError(t, err)
	assert.Contains(t, cfg.Clusters, "c1")
}

// A context can be connected with when its cluster is defined, and its user,
// when it names one: a context naming no user logs in at the openid issuer of
// its cluster.
func TestSelectable(t *testing.T) {
	cfg := config{
		Clusters: map[string]Cluster{"c1": {Server: "https://n1:1215"}},
		Users:    map[string]User{"u1": {}},
	}
	assert.True(t, cfg.Selectable(Relation{ClusterRefName: "c1", UserRefName: "u1"}))
	assert.True(t, cfg.Selectable(Relation{ClusterRefName: "c1"}), "no user")
	assert.False(t, cfg.Selectable(Relation{ClusterRefName: "c1", UserRefName: "nobody"}), "a user not defined")
	assert.False(t, cfg.Selectable(Relation{ClusterRefName: "c2"}), "a cluster not defined")
}

// A context naming no user resolves, with no user name.
func TestNewWithoutUser(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfg, err := Load()
	require.NoError(t, err)
	require.NoError(t, cfg.AddCluster("c1", Cluster{Server: "https://n1:1215"}))
	require.NoError(t, cfg.AddContext("x", Relation{ClusterRefName: "c1"}))
	require.NoError(t, cfg.Save())

	t.Setenv("OSVC_CONTEXT", "x")
	c, err := New()
	require.NoError(t, err)
	assert.Equal(t, "https://n1:1215", c.Cluster.Server)
	assert.Equal(t, "", *c.User.Name)
}

// A configuration saved before its maps were named in the singular says
// them contexts, clusters and users: it is read with them, and saved again
// under the new names, in the file a save writes.
func TestLoadReadsTheOldNames(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".config", "opensvc")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	p := filepath.Join(dir, "contexts")
	require.NoError(t, os.WriteFile(p, []byte(`{
  "contexts": {"ctx1": {"cluster": "c1", "user": "u1"}},
  "clusters": {"c1": {"server": "https://n1:1215"}},
  "users": {"u1": {}}
}`), 0o600))

	cfg, err := Load()
	require.NoError(t, err)
	assert.Contains(t, cfg.Contexts, "ctx1")
	assert.Contains(t, cfg.Clusters, "c1")
	assert.Contains(t, cfg.Users, "u1")

	require.NoError(t, cfg.Save())
	b, err := os.ReadFile(p + ".json")
	require.NoError(t, err)
	assert.Contains(t, string(b), `"context"`)
	assert.NotContains(t, string(b), `"contexts"`)

	cfg, err = Load()
	require.NoError(t, err)
	assert.Contains(t, cfg.Contexts, "ctx1")
}
