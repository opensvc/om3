package commoncmd

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/env"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/rawconfig"
)

// fakeMigrateAPI is the api a migration talks to: the configurations of the
// objects by path and of the node n1, which a write changes as the daemon
// would, so the next read sees it, and the writes it received.
type fakeMigrateAPI struct {
	mu      sync.Mutex
	objects map[string]string
	node    string
	writes  []string
}

// patch applies the deletes and the sets of a configuration update to the
// configuration s: a section deleted is cut, and a set is noted at the end,
// which is enough for the next read to differ.
func (f *fakeMigrateAPI) patch(s string, r *http.Request) string {
	for _, section := range r.URL.Query()["delete"] {
		head := "[" + section + "]\n"
		i := strings.Index(s, head)
		if i < 0 {
			continue
		}
		rest := s[i+len(head):]
		if j := strings.Index(rest, "\n["); j >= 0 {
			rest = rest[j+1:]
		} else {
			rest = ""
		}
		s = s[:i] + rest
	}
	for _, set := range append(r.URL.Query()["set"], r.URL.Query()["unset"]...) {
		if set != "" {
			s += "# " + set + "\n"
		}
	}
	return s
}

func (f *fakeMigrateAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	const (
		objects    = "/api/object/path/"
		nodeConfig = "/api/node/name/n1/config"
	)
	notFound := func() {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"title": "Not Found", "detail": r.URL.Path, "status": 404})
	}
	if r.Method != http.MethodGet {
		f.writes = append(f.writes, r.Method+" "+r.URL.Path)
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/node":
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"kind":  "NodeList",
			"items": []any{map[string]any{"kind": "NodeItem", "meta": map[string]any{"node": "n1"}, "data": map[string]any{"agent": map[string]any{"config_compat": 99}}}},
		})
	case r.Method == http.MethodGet && r.URL.Path == "/api/object/path":
		paths := make([]string, 0, len(f.objects))
		for p := range f.objects {
			paths = append(paths, p)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"kind": "ObjectPathList", "items": paths})
	case r.Method == http.MethodGet && r.URL.Path == nodeConfig+"/file":
		_, _ = io.WriteString(w, f.node)
	case r.Method == http.MethodPatch && r.URL.Path == nodeConfig:
		f.node = f.patch(f.node, r)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"is_changed": true}`)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, objects) && strings.HasSuffix(r.URL.Path, "/config/file"):
		s, ok := f.objects[strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, objects), "/config/file")]
		if !ok {
			notFound()
			return
		}
		_, _ = io.WriteString(w, s)
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, objects) && strings.HasSuffix(r.URL.Path, "/config/file"):
		b, _ := io.ReadAll(r.Body)
		f.objects[strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, objects), "/config/file")] = string(b)
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, objects) && strings.HasSuffix(r.URL.Path, "/config"):
		name := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, objects), "/config")
		s, ok := f.objects[name]
		if !ok {
			notFound()
			return
		}
		f.objects[name] = f.patch(s, r)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"is_changed": true}`)
	default:
		w.WriteHeader(http.StatusTeapot)
	}
}

// newFakeMigrateAPI returns a client of the fake api, the backup directory
// the one of a root of the test: a migration keeps copies there, which are
// not for the node the test runs on.
func newFakeMigrateAPI(t *testing.T, f *fakeMigrateAPI) *client.T {
	t.Helper()
	t.Cleanup(rawconfig.ReloadForTest(t.TempDir()))
	t.Setenv(env.ContextVar, "")
	srv := httptest.NewUnstartedServer(f)
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)
	c, err := client.New(client.WithURL(srv.URL), client.WithBearer("x"), client.WithInsecureSkipVerify(true))
	require.NoError(t, err)
	return c
}

// keptCopies returns the copies kept under the backup directory, by their
// name relative to it.
func keptCopies(t *testing.T) map[string]string {
	t.Helper()
	m := make(map[string]string)
	err := filepath.WalkDir(rawconfig.Paths.Backup, func(name string, d os.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		b, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(rawconfig.Paths.Backup, name)
		if err != nil {
			return err
		}
		m[rel] = string(b)
		return nil
	})
	require.NoError(t, err)
	return m
}

// lines returns the lines of an output.
func lines(s string) []string {
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

const (
	clusterWithPool = "[cluster]\nname = c1\n\n[pool#data]\ntype = directory\npath = /srv/data\n"
	clusterOfPool   = "[cluster]\nname = c1\n\n"
)

// A cluster configuration whose rules change nothing and whose pool section
// becomes an object has something to migrate: "nothing to migrate" is not
// said above the migration of the section, and --dry-run says what a run
// does, writing nothing and keeping no copy.
func TestClusterMigrateOfSectionsAloneDoesNotSayNothingToMigrate(t *testing.T) {
	for _, dryRun := range []bool{true, false} {
		f := &fakeMigrateAPI{objects: map[string]string{"root/ccfg/cluster": clusterWithPool}}
		c := newFakeMigrateAPI(t, f)
		cmd := &CmdObjectConfigMigrate{DryRun: dryRun, Pools: true}
		out := captureStdout(t, func() {
			require.NoError(t, cmd.migratePath(c, naming.Cluster, false))
		})
		assert.NotContains(t, out, "nothing to migrate", "dry run %v", dryRun)
		assert.Contains(t, out, "system/pool/data: create from the pool#data section of the cluster configuration:\n", "dry run %v", dryRun)
		assert.Contains(t, out, "cluster: delete pool#data\n", "dry run %v", dryRun)
		if dryRun {
			assert.Empty(t, f.writes)
			assert.Empty(t, keptCopies(t))
			assert.Equal(t, "cluster: delete pool#data", lines(out)[len(lines(out))-1])
			continue
		}
		assert.Equal(t, []string{"POST /api/object/path/system/pool/data/config/file", "PATCH /api/object/path/root/ccfg/cluster/config"}, f.writes)
		assert.Equal(t, clusterOfPool, f.objects["root/ccfg/cluster"])
	}
}

// The cluster configuration is kept as it was before a section is deleted
// from it, as it is before a rule changes it, and where is said before the
// commit.
func TestClusterMigrateKeepsACopyBeforeDeletingASection(t *testing.T) {
	f := &fakeMigrateAPI{objects: map[string]string{"root/ccfg/cluster": clusterWithPool}}
	c := newFakeMigrateAPI(t, f)
	cmd := &CmdObjectConfigMigrate{Pools: true}
	out := captureStdout(t, func() {
		require.NoError(t, cmd.migratePath(c, naming.Cluster, false))
	})
	copies := keptCopies(t)
	require.Len(t, copies, 1)
	for name, content := range copies {
		assert.True(t, strings.HasPrefix(name, "cluster.conf."), name)
		assert.Equal(t, clusterWithPool, content)
		l := lines(out)
		require.GreaterOrEqual(t, len(l), 3)
		assert.Equal(t, []string{
			"cluster: delete pool#data",
			"cluster: the configuration as it was is kept in " + filepath.Join(rawconfig.Paths.Backup, name),
			"cluster: committed",
		}, l[len(l)-3:])
	}
}

// A run with no change to make says so once, as its last word, after the
// sections it lists and keeps, and keeps no copy: nothing was changed.
func TestClusterMigrateSaysNothingToMigrateLast(t *testing.T) {
	cases := map[string]struct {
		cluster string
		want    []string
	}{
		"nothing": {
			cluster: clusterOfPool,
			want:    []string{"nothing to migrate"},
		},
		"a pool not asked": {
			cluster: clusterWithPool,
			want: []string{
				"the pools data are kept as sections of the cluster configuration: --pools makes them system/pool objects",
				"nothing to migrate",
			},
		},
	}
	for name, tc := range cases {
		for _, dryRun := range []bool{true, false} {
			f := &fakeMigrateAPI{objects: map[string]string{"root/ccfg/cluster": tc.cluster}}
			c := newFakeMigrateAPI(t, f)
			cmd := &CmdObjectConfigMigrate{DryRun: dryRun}
			out := captureStdout(t, func() {
				require.NoError(t, cmd.migratePath(c, naming.Cluster, false))
			})
			assert.Equal(t, tc.want, lines(out), "%s, dry run %v", name, dryRun)
			assert.Empty(t, f.writes, "%s, dry run %v", name, dryRun)
			assert.Empty(t, keptCopies(t), "%s, dry run %v", name, dryRun)
		}
	}
}

// A cluster configuration changed twice in a run, by the rules and for the
// listener certificate of v2, has one copy kept: the configuration as it was
// before the migration, not as the rules left it, which a second copy taken
// in the same second would replace the first with.
func TestClusterMigrateKeepsTheConfigurationAsItWasOnce(t *testing.T) {
	cluster := "[cluster]\nname = c1\n\n[node]\ndbopensvc = https://collector.example.com\n"
	f := &fakeMigrateAPI{objects: map[string]string{
		"root/ccfg/cluster":      cluster,
		"system/sec/cert-c1":     "[DEFAULT]\nca = system/sec/ca\n",
		"system/sec/unrelated-1": "[DEFAULT]\n",
	}}
	c := newFakeMigrateAPI(t, f)
	cmd := &CmdObjectConfigMigrate{}
	out := captureStdout(t, func() {
		require.NoError(t, cmd.migratePath(c, naming.Cluster, false))
	})
	assert.NotContains(t, out, "nothing to migrate")
	assert.Equal(t, []string{"PATCH /api/object/path/root/ccfg/cluster/config", "PATCH /api/object/path/root/ccfg/cluster/config"}, f.writes)
	copies := keptCopies(t)
	require.Len(t, copies, 1)
	for _, content := range copies {
		assert.Equal(t, cluster, content)
	}
	assert.Equal(t, 1, strings.Count(out, "the configuration as it was is kept in "))
}

// A node configuration whose rules change nothing and whose switch section
// becomes an object has something to migrate, and is kept as it was before
// the section is deleted from it. With no change to make, the run says so
// last, after the switches it lists, and keeps no copy.
func TestNodeMigrateOfSwitchesAlone(t *testing.T) {
	node := "[node]\nenv = TST\n\n[switch#sw1]\ntype = brocade\nusername = admin\n"
	f := &fakeMigrateAPI{objects: map[string]string{}, node: node}
	c := newFakeMigrateAPI(t, f)
	out := captureStdout(t, func() {
		require.NoError(t, (&CmdNodeConfigMigrate{Switches: true, DryRun: true}).migrate(c, "n1", false))
	})
	assert.NotContains(t, out, "nothing to migrate")
	assert.Empty(t, f.writes)
	assert.Empty(t, keptCopies(t))

	out = captureStdout(t, func() {
		require.NoError(t, (&CmdNodeConfigMigrate{}).migrate(c, "n1", false))
	})
	assert.Equal(t, []string{
		"the switches sw1 are kept as sections of the node configuration: --switches makes them system/switch objects",
		"nothing to migrate",
	}, lines(out))
	assert.Empty(t, keptCopies(t))

	out = captureStdout(t, func() {
		require.NoError(t, (&CmdNodeConfigMigrate{Switches: true}).migrate(c, "n1", false))
	})
	assert.NotContains(t, out, "nothing to migrate")
	assert.Equal(t, "[node]\nenv = TST\n\n", f.node)
	copies := keptCopies(t)
	require.Len(t, copies, 1)
	for name, content := range copies {
		assert.True(t, strings.HasPrefix(name, "node.conf.n1."), name)
		assert.Equal(t, node, content)
	}
}

// A node configuration is migrated beside the cluster one: its
// node.collector, which the collector.url of the cluster configuration
// shadows, is dropped, not written as a collector.url overriding it.
func TestNodeMigrateBesideTheClusterConfiguration(t *testing.T) {
	node := "[node]\ncollector = https://stale.example.com\n"
	f := &fakeMigrateAPI{objects: map[string]string{
		"root/ccfg/cluster": "[cluster]\nname = c1\n\n[collector]\nurl = https://good.example.com\n",
	}, node: node}
	c := newFakeMigrateAPI(t, f)
	out := captureStdout(t, func() {
		require.NoError(t, (&CmdNodeConfigMigrate{DryRun: true}).migrate(c, "n1", false))
	})
	assert.Contains(t, out, "node.collector is dropped: om reads collector.url of the cluster configuration")
	assert.NotContains(t, out, "becomes collector.url")
	assert.Empty(t, f.writes)
}
