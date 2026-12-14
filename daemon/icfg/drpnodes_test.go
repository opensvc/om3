package icfg

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
)

// The drp nodes are published in the order DEFAULT.drpnodes lists them, and
// not at all when it lists none. They are nodes of the cluster, the ones the
// daemon knows.
func TestGetDRPNodes(t *testing.T) {
	saved := cluster.ConfigData
	t.Cleanup(func() { cluster.ConfigData = saved })
	cluster.InitData()
	cluster.ConfigData.Set(&cluster.Config{Nodes: []string{"n1", "n2", "n3", "n4"}})
	p, err := naming.ParsePath("test/svc/s1")
	require.NoError(t, err)
	m := &Manager{path: p}
	for conf, want := range map[string][]string{
		"[DEFAULT]\nnodes = n1 n2\ndrpnodes = n4 n3\n": {"n4", "n3"},
		"[DEFAULT]\nnodes = n1 n2\n":                   nil,
	} {
		oc, err := object.NewConfigurer(p, object.WithConfigData([]byte(conf)), object.WithVolatile(true))
		require.NoError(t, err)
		assert.Equal(t, want, m.getDRPNodes(oc.Config()), conf)
	}
}
