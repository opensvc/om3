package ipampeers

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/ipam"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/plog"
)

// newTestManager returns a manager of n1 drawing from networks every node
// draws from, in a root of its own, with no status held.
func newTestManager(t testing.TB, networks int) *Manager {
	t.Helper()
	testhelper.SetupEnv(testhelper.Env{Root: t.TempDir(), ClusterName: "cluster1"})
	instance.InitData()
	node.InitData()
	m := &Manager{
		localhost: "n1",
		log:       plog.NewDefaultLogger(),
	}
	for i := 0; i < networks; i++ {
		_, ipnet, err := net.ParseCIDR(fmt.Sprintf("10.%d.0.0/16", i))
		require.NoError(t, err)
		m.allocators = append(m.allocators, &ipam.T{Name: fmt.Sprintf("lan%d", i), Range: ipnet, ClusterWide: true})
	}
	return m
}

func testPath(i int) naming.Path {
	return naming.Path{Namespace: "ns1", Kind: naming.KindSvc, Name: fmt.Sprintf("svc%d", i)}
}

// statusWithAddrs returns an instance status whose ip#0 reports addrs.
func statusWithAddrs(addrs ...string) *instance.Status {
	st := &instance.Status{Resources: instance.ResourceStatuses{
		"fs#0": resource.Status{},
	}}
	if len(addrs) > 0 {
		st.Resources["ip#0"] = resource.Status{Info: map[string]any{
			resource.IPAddrInfoKey:  addrs[0],
			resource.IPAddrsInfoKey: addrs,
		}}
	}
	return st
}

// recorded returns what the peer directories hold, as sorted
// "network ip node key" lines.
func recorded(t testing.TB, m *Manager) []string {
	t.Helper()
	l := make([]string, 0)
	for _, i := range m.allocators {
		records, err := ipam.ReadPeerRecords(ipam.PeerDir(i.Name))
		require.NoError(t, err)
		for _, r := range records {
			l = append(l, fmt.Sprintf("%s %s %s %s", i.Name, r.IP, r.Node, r.Key))
		}
	}
	sort.Strings(l)
	return l
}

func removeRecord(t testing.TB, network, ip string) {
	t.Helper()
	require.NoError(t, os.Remove(filepath.Join(ipam.PeerDir(network), ip)))
}
