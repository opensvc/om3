package collector

import (
	"context"
	"crypto/md5"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/plog"
)

// The body of a local instance config is the configuration file passed
// through the redaction of its secrets, which leaves a service as written,
// its keywords naming the secs holding its secrets, and the checksum is the
// one of the file, which the cache of the configs sent compares.
func TestObjectConfigBody(t *testing.T) {
	testhelper.Setup(t)
	p := naming.Path{Namespace: "test", Kind: naming.KindSvc, Name: "s1"}
	raw := []byte("[DEFAULT]\nnodes = n1\n\n[env]\nfoo = bar\n")
	require.NoError(t, os.MkdirAll(filepath.Dir(p.ConfigFile()), 0700))
	require.NoError(t, os.WriteFile(p.ConfigFile(), raw, 0600))

	v := &msgbus.InstanceConfigUpdated{Path: p, Node: "n1", Value: instance.Config{Path: p}}
	checksum, b, err := objectConfigBody(context.Background(), "n1", p, v)
	require.NoError(t, err)
	assert.Equal(t, configSentChecksum(fmt.Sprintf("%x", md5.Sum(raw)), v.Value), checksum)
	var pa objectConfigPost
	require.NoError(t, json.Unmarshal(b, &pa))
	assert.Contains(t, string(pa.RawConfig), "foo = bar")
	assert.Contains(t, string(pa.RawConfig), "nodes = n1")
}

// The drp node posted is the first of the drp nodes, as the drpnode of v2
// was put first in them, and none is posted for an object with none.
func TestObjectConfigBodyDRPNodes(t *testing.T) {
	testhelper.Setup(t)
	p := naming.Path{Namespace: "test", Kind: naming.KindSvc, Name: "s1"}
	require.NoError(t, os.MkdirAll(filepath.Dir(p.ConfigFile()), 0700))
	require.NoError(t, os.WriteFile(p.ConfigFile(), []byte("[DEFAULT]\nnodes = n1\n"), 0600))

	for _, c := range []struct {
		drpnodes []string
		drpnode  string
	}{
		{[]string{"n3", "n4"}, "n3"},
		{nil, ""},
	} {
		cfg := instance.Config{Path: p, ActorConfig: &instance.ActorConfig{DRPNodes: c.drpnodes}}
		v := &msgbus.InstanceConfigUpdated{Path: p, Node: "n1", Value: cfg}
		_, b, err := objectConfigBody(context.Background(), "n1", p, v)
		require.NoError(t, err)
		var pa objectConfigPost
		require.NoError(t, json.Unmarshal(b, &pa))
		assert.Equal(t, c.drpnode, pa.DrpNode)
		assert.ElementsMatch(t, c.drpnodes, pa.DrpNodes)
	}
}

// The body of an object config post uses the property names of the
// ObjectConfig schema of the oc3 feeder api.
func TestObjectConfigPostPropertyNames(t *testing.T) {
	b, err := json.Marshal(objectConfigPost{})
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(b, &m))
	for _, name := range []string{
		"path", "orchestrate", "topology", "scope", "drpnode", "drpnodes",
		"flex_min", "flex_max", "flex_target", "monitored_resource_count",
		"app", "env", "comment", "raw_config",
	} {
		assert.Contains(t, m, name)
		delete(m, name)
	}
	assert.Empty(t, m, "property names the schema does not declare")
}

// A config sent is sent again when its scope or its drp nodes change while
// its file does not: a label or the nodes of the cluster select them, and the
// collector is posted them. The same config is not.
func TestInstanceConfigSentAgainOnNewDRPNodes(t *testing.T) {
	testhelper.Setup(t)
	p := naming.Path{Namespace: "test", Kind: naming.KindSvc, Name: "s1"}
	tr := &T{
		log:                plog.NewDefaultLogger(),
		localhost:          "n1",
		objectConfigSent:   make(map[naming.Path]objectConfigSent),
		objectConfigToSend: make(map[naming.Path]*msgbus.InstanceConfigUpdated),
	}
	config := func(scope []string, drpnodes ...string) instance.Config {
		return instance.Config{Path: p, Checksum: "c1", Scope: scope, ActorConfig: &instance.ActorConfig{DRPNodes: drpnodes}}
	}
	sent := config([]string{"n1"}, "n3")
	tr.objectConfigSent[p] = objectConfigSent{path: p, Checksum: configSentChecksum("c1", sent)}

	tr.onInstanceConfigUpdated(&msgbus.InstanceConfigUpdated{Path: p, Node: "n1", Value: sent})
	assert.Empty(t, tr.objectConfigToSend, "the config sent already")

	for _, cfg := range []instance.Config{config([]string{"n1"}, "n4", "n3"), config([]string{"n1", "n2"}, "n3")} {
		clear(tr.objectConfigToSend)
		tr.onInstanceConfigUpdated(&msgbus.InstanceConfigUpdated{Path: p, Node: "n1", Value: cfg})
		assert.Contains(t, tr.objectConfigToSend, p, "%v %v", cfg.Scope, cfg.DRPNodes)
	}
}
