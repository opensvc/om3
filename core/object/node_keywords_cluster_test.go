package object

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/keyop"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/key"
)

// The nodes read node.oci in their configuration merged over the cluster
// one, so the cluster configuration takes the keyword: its validation has
// nothing to say of the engine a site sets for all its nodes, and a node
// sets its own in its configuration.
func TestTheClusterConfigSetsTheOCIEngineOfTheNodes(t *testing.T) {
	// The engine of a node with none set, and no engine found, is docker.
	const clusterConf = "[cluster]\nname = cluster1\n\n[node]\noci = podman\n"
	for name, tc := range map[string]struct {
		node string
		want string
	}{
		"a node setting none runs the engine of the cluster": {node: "", want: "podman"},
		"a node sets its own":                                {node: "[node]\noci = docker\n", want: "docker"},
	} {
		t.Run(name, func(t *testing.T) {
			testhelper.Setup(t)
			require.NoError(t, os.MkdirAll(rawconfig.Paths.Etc, 0o755))
			require.NoError(t, os.WriteFile(rawconfig.NodeConfigFile(), []byte(tc.node), 0o600))
			require.NoError(t, os.WriteFile(rawconfig.ClusterConfigFile(), []byte(clusterConf), 0o600))
			c, err := NewCluster(WithVolatile(true))
			require.NoError(t, err)
			alerts, err := c.Config().Validate()
			require.NoError(t, err)
			assert.Empty(t, alerts, "the validation of the cluster configuration")

			n, err := NewNode(WithVolatile(true))
			require.NoError(t, err)
			assert.Equal(t, tc.want, n.OCIEngine())
		})
	}
}

// An engine no node has is refused in the cluster configuration as it is in
// a node one: accepted, every node would ignore it for the engine it
// prefers, podman on a node with both.
func TestTheClusterConfigRefusesAnUnknownOCIEngine(t *testing.T) {
	testhelper.Setup(t)
	c, err := NewCluster(WithVolatile(true), WithConfigData([]byte("[cluster]\nname = cluster1\n")))
	require.NoError(t, err)
	op := func(v string) keyop.T {
		return keyop.T{Key: key.New("node", "oci"), Op: keyop.Set, Value: v}
	}
	require.Error(t, c.Config().Set(op("dokcer")))

	c, err = NewCluster(WithVolatile(true), WithConfigData([]byte("[cluster]\nname = cluster1\n")))
	require.NoError(t, err)
	require.NoError(t, c.Config().Set(op("docker")))
}

// The keywords the nodes read in the cluster configuration are keywords of
// the cluster configuration, which documents them: the engine of the oci
// resources, and the schedule of a switch#<name> section, which each node
// reading the section runs the push on, as it does for an array#<name> one.
func TestTheClusterStoreHasTheKeywordsTheNodesReadThere(t *testing.T) {
	for _, tc := range []struct {
		key         string
		sectionType string
	}{
		{key: "node.oci"},
		{key: "switch#sw1.schedule", sectionType: "brocade"},
		{key: "array#a1.schedule", sectionType: "hds"},
	} {
		t.Run(tc.key, func(t *testing.T) {
			k := key.Parse(tc.key)
			require.NotNil(t, keywordLookup(ccfgKeywordStore, k, naming.KindCcfg, tc.sectionType), "the cluster store")
			require.NotNil(t, keywordLookup(NodeKeywordStore, k, naming.KindInvalid, tc.sectionType), "the node store")
		})
	}
	// What "om cluster config doc --kw node.oci" looks up: the keyword of
	// the referrer of a volatile cluster configuration.
	testhelper.Setup(t)
	c, err := NewCluster(WithVolatile(true))
	require.NoError(t, err)
	require.NotNil(t, c.Config().Referrer.KeywordLookup(key.New("node", "oci"), ""))
}

// The keywords left private are the ones of a node alone, which the cluster
// configuration does not take: the uuid the collector gave the node, and
// its prkey, are read in the node configuration only, and the asset values
// describe one node. node.cpu_cores, read by the asset push, was in no store.
func TestTheClusterStoreHasNoKeywordOfANodeAlone(t *testing.T) {
	for _, s := range []string{"node.uuid", "node.prkey", "node.serial", "node.cpu_cores"} {
		k := key.Parse(s)
		require.Nil(t, keywordLookup(ccfgKeywordStore, k, naming.KindCcfg, ""), s)
		require.NotNil(t, keywordLookup(NodeKeywordStore, k, naming.KindInvalid, ""), s)
	}
}
