package arrayceph

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/testhelper"
)

func arrayConfig(t *testing.T, p naming.Path, conf string) *xconfig.T {
	t.Helper()
	o, err := object.NewArray(p, object.WithConfigData([]byte(conf)), object.WithVolatile(true))
	require.NoError(t, err)
	return o.Config()
}

// The rbd and ceph commands reach the monitors at the addresses om resolved,
// and checked for an array of a namespace, as the client of the array with
// its keyring, and no configuration of the node.
func TestConnect(t *testing.T) {
	env := testhelper.Setup(t)
	require.NoError(t, os.WriteFile(filepath.Join(env.Root, "etc", "cluster.conf"), []byte("[cluster]\nname = c1\nsecret = 0123456789abcdef0123456789abcdef\n"), 0o600))
	_, err := object.SetClusterConfig()
	require.NoError(t, err)

	prevResolve, prevKeyring := resolveMonitor, keyringFile
	t.Cleanup(func() { resolveMonitor, keyringFile = prevResolve, prevKeyring })
	type resolved struct {
		host  string
		owner naming.Path
		share []string
	}
	var asked []resolved
	resolveMonitor = func(host string, p naming.Path, share []string) ([]net.IP, error) {
		asked = append(asked, resolved{host, p, share})
		switch host {
		case "mon1":
			return []net.IP{net.ParseIP("10.0.0.1"), net.ParseIP("fd00::1")}, nil
		case "mon2":
			return []net.IP{net.ParseIP("10.0.0.2")}, nil
		}
		return nil, fmt.Errorf("address of %s refused by node.endpoint_rules", host)
	}
	keyringFile = func(s string, p naming.Path) (string, error) {
		return "/run/" + p.String() + "/" + s, nil
	}

	p := naming.Path{Namespace: "ns1", Kind: naming.KindArray, Name: "ceph1"}
	cfg := arrayConfig(t, p, "[DEFAULT]\ntype = ceph\nmon_host = mon1 mon2:6789\nclient_id = tenant1\nkeyring = from . key keyring\nshare = ns2\n")
	c, err := connect(p, cfg, []string{"ns2", "ns1"})
	require.NoError(t, err)
	assert.Equal(t, []string{
		"--conf", "/dev/null",
		"--mon_host", "10.0.0.1,[fd00::1],10.0.0.2:6789",
		"--id", "tenant1",
		"--keyring", "/run/ns1/array/ceph1/from . key keyring",
	}, c.Args())
	require.Len(t, asked, 2)
	assert.Equal(t, resolved{"mon1", p, []string{"ns2", "ns1"}}, asked[0], "the share of the array is the one its endpoints are judged with")

	_, err = connect(p, arrayConfig(t, p, "[DEFAULT]\ntype = ceph\nmon_host = mon3\nclient_id = tenant1\nkeyring = from . key keyring\n"), nil)
	assert.ErrorContains(t, err, "refused by node.endpoint_rules")
	_, err = connect(p, arrayConfig(t, p, "[DEFAULT]\ntype = ceph\nmon_host = mon1\nclient_id = --admin-socket=/tmp/x\nkeyring = from . key keyring\n"), nil)
	assert.ErrorContains(t, err, "client_id", "no option passed as the client")
	_, err = connect(p, arrayConfig(t, p, "[DEFAULT]\ntype = ceph\nmon_host = mon1,mon2\nclient_id = tenant1\nkeyring = from . key keyring\n"), nil)
	assert.ErrorContains(t, err, "a monitor is <host> or <host>:<port>")
	_, err = connect(p, arrayConfig(t, p, "[DEFAULT]\ntype = freenas\n"), nil)
	assert.ErrorContains(t, err, "a freenas array, not a ceph one")
}

// The key holding the keyring names the file root installs it to.
func TestKeyringKeyName(t *testing.T) {
	p := naming.Path{Namespace: "ns1", Kind: naming.KindArray, Name: "ceph1"}
	for _, s := range []string{"from . key ../../etc/cron.d/x", "from . key k*", "from . key a/b"} {
		_, err := keyringFile(s, p)
		assert.ErrorContains(t, err, "a key of a keyring is named with", s)
	}
}

func TestSplitMonitor(t *testing.T) {
	for s, want := range map[string][2]string{
		"mon1":           {"mon1", ""},
		"mon1:6789":      {"mon1", "6789"},
		"10.0.0.1":       {"10.0.0.1", ""},
		"[fd00::1]":      {"fd00::1", ""},
		"[fd00::1]:3300": {"fd00::1", "3300"},
		"fd00::1":        {"fd00::1", ""},
	} {
		host, port, err := splitMonitor(s)
		require.NoError(t, err, s)
		assert.Equal(t, want, [2]string{host, port}, s)
	}
	for _, s := range []string{"", "mon1:x", "v2:10.0.0.1:3300/0", "[v2:10.0.0.1:3300]", "a b"} {
		_, _, err := splitMonitor(s)
		assert.Error(t, err, s)
	}
}
