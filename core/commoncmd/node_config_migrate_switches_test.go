package commoncmd

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/rawconfig"
)

// fakeSwitchAPI is the api a node switch migration talks to: the nodes and
// their compatibility levels, the switch objects by name, and what the
// migration writes.
type fakeSwitchAPI struct {
	mu       sync.Mutex
	compat   uint64
	objects  map[string]string
	created  map[string]string
	patched  map[string][]string
	nodeDels [][]string
}

func (f *fakeSwitchAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	const objects = "/api/object/path/system/switch/"
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/node":
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"kind":  "NodeList",
			"items": []any{map[string]any{"kind": "NodeItem", "meta": map[string]any{"node": "n1"}, "data": map[string]any{"agent": map[string]any{"config_compat": f.compat}}}},
		})
	case r.Method == http.MethodGet && len(r.URL.Path) > len(objects) && r.URL.Path[:len(objects)] == objects:
		name := r.URL.Path[len(objects) : len(r.URL.Path)-len("/config/file")]
		if s, ok := f.objects[name]; ok {
			_, _ = io.WriteString(w, s)
			return
		}
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"title": "Not Found", "detail": name, "status": 404})
	case r.Method == http.MethodPost:
		name := r.URL.Path[len(objects) : len(r.URL.Path)-len("/config/file")]
		b, _ := io.ReadAll(r.Body)
		f.created[name] = string(b)
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPatch && r.URL.Path == "/api/node/name/n2/config":
		f.nodeDels = append(f.nodeDels, r.URL.Query()["delete"])
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"is_changed": true}`)
	case r.Method == http.MethodPatch:
		name := r.URL.Path[len(objects) : len(r.URL.Path)-len("/config")]
		f.patched[name] = r.URL.Query()["set"]
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"is_changed": true}`)
	default:
		w.WriteHeader(http.StatusTeapot)
	}
}

func newFakeSwitchAPI(t *testing.T, f *fakeSwitchAPI) *client.T {
	t.Helper()
	f.created = make(map[string]string)
	f.patched = make(map[string][]string)
	// The migration keeps the configurations it changes under the backup
	// directory, which is not the one of the node the test runs on.
	t.Cleanup(rawconfig.ReloadForTest(t.TempDir()))
	srv := httptest.NewUnstartedServer(f)
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)
	c, err := client.New(client.WithURL(srv.URL), client.WithBearer("x"), client.WithInsecureSkipVerify(true))
	require.NoError(t, err)
	return c
}

// A switch section of a node configuration becomes a switch object whose
// nodes is the node, or adds the node to the object another node's section
// made with the same keywords, and the section is deleted. A section saying
// other keywords than the object of its name is kept.
func TestNodeSwitchesBecomeObjects(t *testing.T) {
	f := &fakeSwitchAPI{
		compat: 3,
		objects: map[string]string{
			"same":  "[DEFAULT]\nid = 1\ntype = brocade\nusername = admin\nnodes = n1\n",
			"other": "[DEFAULT]\nid = 2\ntype = brocade\nusername = root\nnodes = n1\n",
		},
	}
	c := newFakeSwitchAPI(t, f)
	conf := "[node]\nenv = TST\n\n" +
		"[switch#new]\ntype = brocade\nusername = admin\nkey = /root/.ssh/sw\n\n" +
		"[switch#same]\ntype = brocade\nusername = admin\n\n" +
		"[switch#other]\ntype = brocade\nusername = admin\n"
	cmd := &CmdNodeConfigMigrate{Switches: true}
	changed, err := cmd.migrateNodeSwitches(c, "n2", "", []byte(conf))
	require.NoError(t, err)
	assert.True(t, changed)

	assert.Equal(t, map[string]string{"new": "[DEFAULT]\ntype = brocade\nusername = admin\nkey = /root/.ssh/sw\nnodes = n2\n"}, f.created)
	assert.Equal(t, map[string][]string{"same": {"nodes=n1 n2"}}, f.patched)
	assert.Equal(t, [][]string{{"switch#new", "switch#same"}}, f.nodeDels, "the section saying other keywords is kept")
}

// The switch sections are kept while a node runs an agent not knowing the
// switch kind, and when the user does not opt in.
func TestNodeSwitchesWaitForTheAgentsAndTheOption(t *testing.T) {
	conf := []byte("[switch#sw1]\ntype = brocade\nusername = admin\n")
	f := &fakeSwitchAPI{compat: 2, objects: map[string]string{}}
	c := newFakeSwitchAPI(t, f)
	changed, err := (&CmdNodeConfigMigrate{Switches: true}).migrateNodeSwitches(c, "n2", "", conf)
	require.NoError(t, err)
	assert.False(t, changed, "sections kept are not migrated")
	assert.Empty(t, f.created)
	assert.Empty(t, f.nodeDels)

	changed, err = (&CmdNodeConfigMigrate{}).migrateNodeSwitches(nil, "n2", "", conf)
	require.NoError(t, err)
	assert.False(t, changed, "sections listed are not migrated")
}
