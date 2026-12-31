//go:build linux

package daemonapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/clusternode"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/core/tombstone"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/daemon/rbac"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/file"
	"github.com/opensvc/om3/v3/util/pubsub"
)

// newNamespaceAPI is the api of dev1n1, in a cluster dev1n1 dev1n2 with no
// object, both nodes here.
func newNamespaceAPI(t *testing.T) *DaemonAPI {
	t.Helper()
	env := testhelper.Setup(t)
	env.InstallFile("../../testdata/nodes_info.json", "var/nodes_info.json")
	reset := func() {
		instance.InitData()
		node.InitData()
		tombstone.InitData()
	}
	reset()
	prevNodes := clusternode.Get()
	clusternode.Set([]string{"dev1n1", "dev1n2"})
	for _, n := range clusternode.Get() {
		node.MonitorData.Set(n, &node.Monitor{State: node.MonitorStateIdle})
	}
	bus := pubsub.NewBus(t.Name())
	ctx, cancel := context.WithCancel(context.Background())
	bus.Start(ctx)
	t.Cleanup(func() {
		cancel()
		bus.Wait()
		reset()
		clusternode.Set(prevNodes)
		rawconfig.Load(map[string]string{})
	})
	return &DaemonAPI{localhost: "dev1n1", Bus: bus}
}

// The first object of a namespace creates it, which is the squatter's or
// root's to ask: an administrator would leave the limits of its namespace by
// making another one.
func TestTheFirstObjectOfANamespaceCreatesIt(t *testing.T) {
	foo := naming.Path{Namespace: "test", Kind: naming.KindSvc, Name: "foo"}
	bar := naming.Path{Namespace: "test", Kind: naming.KindSvc, Name: "bar"}
	nscfg := naming.NamespaceConfigPath("test")
	body := "[DEFAULT]\nnodes = dev1n1\n"
	create := func(t *testing.T, a *DaemonAPI, p naming.Path, grants rbac.Grants, params api.PostObjectConfigFileParams) *httptest.ResponseRecorder {
		t.Helper()
		c, rec := configRequest(http.MethodPost, "/", body, grants)
		c.Set("uuid", t.Name())
		require.NoError(t, a.PostObjectConfigFile(c, p.Namespace, p.Kind, p.Name, params))
		return rec
	}
	adminOfAll := rbac.Grants{rbac.NewGrant(rbac.RoleAdmin, "")}

	for name, grants := range map[string]rbac.Grants{
		"root":                          {rbac.GrantRoot},
		"a squatter and administrator":  {rbac.GrantSquatter, rbac.NewGrant(rbac.RoleAdmin, "test")},
		"a squatter and global manager": {rbac.GrantSquatter, rbac.NewGrant(rbac.RoleAdmin, "")},
	} {
		t.Run(name+" creates it", func(t *testing.T) {
			rec := create(t, newNamespaceAPI(t), foo, grants, api.PostObjectConfigFileParams{})
			assert.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
			assert.True(t, foo.Exists())
			b, err := os.ReadFile(nscfg.ConfigFile())
			require.NoError(t, err)
			assert.Regexp(t, `^\[DEFAULT\]\nid = [0-9a-f-]{36}\n$`, string(b), "empty but for its id")
		})
	}

	for name, grants := range map[string]rbac.Grants{
		"the administrator of the namespace":      admin,
		"the administrator of all the namespaces": adminOfAll,
		"a squatter alone":                        {rbac.GrantSquatter},
	} {
		t.Run(name+" does not", func(t *testing.T) {
			rec := create(t, newNamespaceAPI(t), foo, grants, api.PostObjectConfigFileParams{})
			assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
			assert.False(t, foo.Exists())
			assert.False(t, file.Exists(nscfg.ConfigFile()))
		})
	}

	t.Run("an administrator creates objects once it exists", func(t *testing.T) {
		a := newNamespaceAPI(t)
		require.Equal(t, http.StatusNoContent, create(t, a, foo, rbac.Grants{rbac.GrantRoot}, api.PostObjectConfigFileParams{}).Code)
		before, err := os.ReadFile(nscfg.ConfigFile())
		require.NoError(t, err)
		rec := create(t, a, bar, admin, api.PostObjectConfigFileParams{})
		assert.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
		after, err := os.ReadFile(nscfg.ConfigFile())
		require.NoError(t, err)
		assert.Equal(t, string(before), string(after), "the configuration is left as it is")
	})

	t.Run("a namespace with objects and no configuration exists", func(t *testing.T) {
		a := newNamespaceAPI(t)
		instance.ConfigData.Set(bar, "dev1n2", &instance.Config{Path: bar})
		rec := create(t, a, foo, admin, api.PostObjectConfigFileParams{})
		assert.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
		assert.False(t, file.Exists(nscfg.ConfigFile()), "a node away may hold it: left to discover")
	})

	t.Run("a dry run and a validation say it is refused", func(t *testing.T) {
		a := newNamespaceAPI(t)
		dryRun := true
		c, validated := configRequest(http.MethodPost, "/", body, adminOfAll)
		require.NoError(t, a.PostObjectConfigValidate(c, "test", naming.KindSvc, "foo"))
		for _, rec := range []*httptest.ResponseRecorder{
			create(t, a, foo, adminOfAll, api.PostObjectConfigFileParams{DryRun: &dryRun}),
			validated,
		} {
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var l api.ConfigAlertList
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &l))
			e, ok := alertOfKind(l.Items, api.ConfigAlertKindDenied)
			require.True(t, ok, "%+v", l)
			assert.Contains(t, e.Comment, "namespace test does not exist")
		}
		create(t, a, foo, rbac.Grants{rbac.GrantRoot}, api.PostObjectConfigFileParams{DryRun: &dryRun})
		assert.False(t, file.Exists(nscfg.ConfigFile()), "a dry run creates no namespace")
	})

	t.Run("a wait holds for the namespace on every node", func(t *testing.T) {
		a := newNamespaceAPI(t)
		wait := "200ms"
		rec := create(t, a, foo, rbac.Grants{rbac.GrantRoot}, api.PostObjectConfigFileParams{Wait: &wait})
		assert.Equal(t, http.StatusRequestTimeout, rec.Code)
		assert.Contains(t, rec.Body.String(), "the configuration of the new namespace test")
		assert.Contains(t, rec.Body.String(), "has not reached dev1n1, dev1n2")
	})

	t.Run("a wait does not hold for a node away", func(t *testing.T) {
		a := newNamespaceAPI(t)
		node.MonitorData.Set("dev1n2", &node.Monitor{State: node.MonitorStateMaintenance})
		wait := "200ms"
		rec := create(t, a, foo, rbac.Grants{rbac.GrantRoot}, api.PostObjectConfigFileParams{Wait: &wait})
		assert.Contains(t, rec.Body.String(), "has not reached dev1n1 before")
	})

	t.Run("a deletion of the namespace in progress refuses it, forced or not", func(t *testing.T) {
		a := newNamespaceAPI(t)
		instance.MonitorData.Set(nscfg, "dev1n2", &instance.Monitor{State: instance.MonitorStateDeleteSuccess, GlobalExpect: instance.MonitorGlobalExpectDeleted})
		for _, force := range []bool{false, true} {
			rec := create(t, a, foo, rbac.Grants{rbac.GrantRoot}, api.PostObjectConfigFileParams{Force: &force})
			assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), "test/ is being deleted")
			assert.False(t, foo.Exists())
			assert.False(t, file.Exists(nscfg.ConfigFile()))
		}
	})

	t.Run("a node away that may hold the namespace deleted refuses it", func(t *testing.T) {
		a := newNamespaceAPI(t)
		tombstone.Data.Set("dev1n1", tombstone.Record{OrchestrationID: "a", Path: nscfg.String(), Kind: tombstone.KindPurged, ObjectID: "o1", Nodes: []string{"dev1n2"}}, true)
		node.MonitorData.Unset("dev1n2")
		root := rbac.Grants{rbac.GrantRoot}
		rec := create(t, a, foo, root, api.PostObjectConfigFileParams{})
		assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
		assert.False(t, foo.Exists())
		force := true
		rec = create(t, a, foo, root, api.PostObjectConfigFileParams{Force: &force})
		assert.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	})
}
