package object

import (
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/uri"
)

// replace sets *p to v for the test.
func replace[T any](t *testing.T, p *T, v T) {
	saved := *p
	*p = v
	t.Cleanup(func() { *p = saved })
}

// The owners resolved are kept on the node, root's alone. A daemon that does
// not answer leaves the objects known from before, which a notice says the
// age of, the nodes still read from the configuration. With nothing known
// from before, nothing is told.
func TestEndpointOwnersWhileTheDaemonIsDown(t *testing.T) {
	testhelper.Setup(t)
	var notices []string
	replace(t, &endpointOwnersNotice, func(s string) { notices = append(notices, s) })
	replace(t, &lookupNodeAddrs, func() ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("10.0.0.1")}, nil
	})
	daemonDown := errors.New("the daemon does not answer")
	replace(t, &lookupObjectOwners, func() (map[string][]string, error) { return nil, daemonDown })

	_, err := resolveEndpointOwners()
	assert.ErrorContains(t, err, "none known from before")

	replace(t, &lookupObjectOwners, func() (map[string][]string, error) {
		return map[string][]string{"10.1.0.5": {"ns1"}}, nil
	})
	owners, err := resolveEndpointOwners()
	require.NoError(t, err)
	assert.True(t, owners.nodes[netip.MustParseAddr("10.0.0.1")])
	fi, err := os.Stat(endpointOwnersFile())
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
	assert.Empty(t, notices)

	replace(t, &lookupObjectOwners, func() (map[string][]string, error) { return nil, daemonDown })
	replace(t, &lookupNodeAddrs, func() ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("10.0.0.2")}, nil
	})
	lazy := &lazyOwners{}
	ok, err := lazy.IsObjectOf(netip.MustParseAddr("10.1.0.5"), "ns1")
	require.NoError(t, err)
	assert.True(t, ok, "the objects known from before")
	ok, _ = lazy.IsNode(netip.MustParseAddr("10.0.0.2"))
	assert.True(t, ok, "the nodes of the configuration now")
	ok, _ = lazy.IsNode(netip.MustParseAddr("10.0.0.1"))
	assert.True(t, ok, "and the ones known from before")
	require.Len(t, notices, 1)
	assert.Contains(t, notices[0], "the daemon does not answer")
}

// Owners kept before the map of the objects was named in the singular,
// saying them "objects", are read with their objects while the daemon does
// not answer.
func TestEndpointOwnersKeptUnderTheOldName(t *testing.T) {
	testhelper.Setup(t)
	replace(t, &endpointOwnersNotice, func(string) {})
	replace(t, &lookupNodeAddrs, func() ([]netip.Addr, error) { return nil, nil })
	replace(t, &lookupObjectOwners, func() (map[string][]string, error) {
		return nil, errors.New("the daemon does not answer")
	})
	require.NoError(t, os.MkdirAll(filepath.Dir(endpointOwnersFile()), 0o755))
	require.NoError(t, os.WriteFile(endpointOwnersFile(), []byte(`{"updated_at":"2026-12-01T10:00:00Z","nodes":["10.0.0.1"],"objects":{"10.1.0.5":["ns1"]}}`), 0o600))

	lazy := &lazyOwners{}
	ok, err := lazy.IsObjectOf(netip.MustParseAddr("10.1.0.5"), "ns1")
	require.NoError(t, err)
	assert.True(t, ok)
}

// An endpoint a written rule decides needs no owner: the daemon is not
// asked, and the check holds while it is down.
func TestNamespaceEndpointDecidedByARule(t *testing.T) {
	testhelper.Setup(t)
	asked := 0
	replace(t, &lookupObjectOwners, func() (map[string][]string, error) {
		asked++
		return nil, errors.New("the daemon does not answer")
	})
	replace(t, &lookupNodeAddrs, func() ([]netip.Addr, error) { return nil, nil })
	replace(t, &uri.PolicyRules, func() (string, string) { return "", "allow address 10.200.0.0/16 for sftp" })
	owner := naming.Path{Namespace: "ns1", Kind: naming.KindStore, Name: "s"}
	assert.NoError(t, CheckNamespaceEndpoint("sftp", "10.200.0.9", owner, nil))
	assert.Zero(t, asked, "the daemon is not asked")
	assert.ErrorContains(t, CheckNamespaceEndpoint("sftp", "10.201.0.9", owner, nil), "none known from before")
	assert.Equal(t, 1, asked)
}
