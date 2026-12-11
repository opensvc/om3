package object

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/xconfig"
)

func clusterConfigOf(t *testing.T, config string) *xconfig.T {
	t.Helper()
	o, err := newCcfg(naming.Cluster, WithConfigData([]byte(config)), WithVolatile(true))
	require.NoError(t, err)
	return o.Config()
}

func nodeConfigOf(t *testing.T, config string) *xconfig.T {
	t.Helper()
	n, err := NewNode(WithConfigData([]byte(config)), WithVolatile(true))
	require.NoError(t, err)
	return n.Config()
}

// The actions of the collector an earlier agent ran are kept when a
// collector is configured, in the cluster or the node configuration, for
// every node or for one, and collector.actions is set nowhere.
func TestKeepCollectorActions(t *testing.T) {
	for _, c := range []struct {
		name, cluster, node string
		keep                bool
	}{
		{"cluster url", "[collector]\nurl = https://c\n", "", true},
		{"cluster feeder", "[collector]\nfeeder = https://c/feeder\n", "", true},
		{"cluster v2 node.collector", "[node]\ncollector = https://c\n", "", true},
		{"cluster url of a node", "[collector]\nurl@n1 = https://c\n", "", true},
		{"node url", "", "[collector]\nurl = https://c\n", true},
		{"node v2 node.collector", "", "[node]\ncollector = https://c\n", true},
		{"actions true", "[collector]\nurl = https://c\nactions = true\n", "", false},
		{"actions false", "[collector]\nurl = https://c\nactions = false\n", "", false},
		{"actions of a node", "[collector]\nurl = https://c\nactions@n1 = true\n", "", false},
		{"actions in the node config", "[collector]\nurl = https://c\n", "[collector]\nactions = false\n", false},
		{"v2 dbopensvc only", "[node]\ndbopensvc = https://c\n", "", false},
		{"no collector", "[cluster]\nname = c1\n", "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			keep, reason := KeepCollectorActions(clusterConfigOf(t, c.cluster), nodeConfigOf(t, c.node))
			assert.Equal(t, c.keep, keep, reason)
			assert.NotEmpty(t, reason)
		})
	}
}
