//go:build linux

package daemonapi

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/hostname"
)

// drpNodes makes a cluster of this node and node2, the drp node of the
// objects of the test.
func drpNodes(t *testing.T) {
	t.Helper()
	env := testhelper.Setup(t)
	t.Cleanup(func() { rawconfig.Load(map[string]string{}) })
	b, err := os.ReadFile("../../testdata/nodes_info.json")
	require.NoError(t, err)
	var m map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(b, &m))
	info := m["node1"]
	b, err = json.Marshal(map[string]json.RawMessage{hostname.Hostname(): info, "node2": info})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(env.Root, "var", "nodes_info.json"), b, 0o644))
}

// The keywords are judged on the drp nodes of the object too: a write scoped
// to a drp node lifts no drop root wrote, adds no capability, and changes no
// command root wrote, as on a node of nodes.
func TestAWriteIsJudgedOnTheDRPNodes(t *testing.T) {
	drpNodes(t)
	p, _ := naming.ParsePath("test/svc/foo")
	write := func(from, to string) error {
		fromCfg, toCfg := configOf(t, from), configOf(t, to)
		if err := configRbacChanges(admin, p.Kind, fromCfg, toCfg); err != nil {
			return err
		}
		return errors.Join(capDropRbac(admin, fromCfg, toCfg)...)
	}
	head := "[DEFAULT]\nnodes = " + hostname.Hostname() + "\ndrpnodes = node2\n"
	require.Contains(t, rbacScopes(configOf(t, head)), "node2")

	container := head + "[container#1]\ntype = docker\nimage = alpine\n"
	assert.Error(t, write(container+"cap_drop = ALL\n", container+"cap_drop = ALL\ncap_drop@node2 = NET_RAW\n"), "a drop lifted on the drp node")
	assert.Error(t, write(container+"cap_drop@drpnodes = ALL\n", container), "a drop of the drp nodes unset")

	withEnv := head + "[env]\ncaps = NET_BIND_SERVICE\n[container#1]\ntype = docker\nimage = alpine\ncap_add = {env.caps}\n"
	assert.Error(t, write(withEnv, withEnv+"[env]\ncaps@node2 = SYS_ADMIN\n"), "a capability added on the drp node")

	withCmd := head + "[env]\ncmd = /bin/true\n[app#1]\ntype = simple\nstart = /bin/true\npre_start = {env.cmd}\n"
	assert.Error(t, write(withCmd, withCmd+"[env]\ncmd@drpnodes = /bin/evil\n"), "a command root wrote changed on the drp nodes")
}

// The keywords are judged on the encap nodes of the object too, as the agent
// of a guest runs its encapsulated resources with the values scoped to it: a
// write scoped to the guest lifts no drop root wrote, adds no capability,
// and changes no command root wrote.
func TestAWriteIsJudgedOnTheEncapNodes(t *testing.T) {
	drpNodes(t)
	p, _ := naming.ParsePath("test/svc/foo")
	write := func(from, to string) error {
		fromCfg, toCfg := configOf(t, from), configOf(t, to)
		if err := configRbacChanges(admin, p.Kind, fromCfg, toCfg); err != nil {
			return err
		}
		return errors.Join(capDropRbac(admin, fromCfg, toCfg)...)
	}
	head := "[DEFAULT]\nnodes = " + hostname.Hostname() + "\nencapnodes = guest1\n[container#0]\ntype = lxc\nname = guest1\n"
	require.Contains(t, rbacScopes(configOf(t, head)), "guest1")

	container := head + "[container#1]\ntype = docker\nimage = alpine\n"
	for _, tc := range []struct{ msg, from, to string }{
		{"a drop of the encap nodes unset", container + "cap_drop@encapnodes = ALL\n", container},
		{"a drop of the encap nodes narrowed", container + "cap_drop@encapnodes = NET_RAW MKNOD\n", container + "cap_drop@encapnodes = MKNOD\n"},
		{"a drop lifted on the guest", container + "cap_drop = ALL\n", container + "cap_drop = ALL\ncap_drop@guest1 = NET_RAW\n"},
		{"a drop lifted on the encap nodes", container + "cap_drop = ALL\n", container + "cap_drop = ALL\ncap_drop@encapnodes = NET_RAW\n"},
		{"a DEFAULT drop lifted on the encap nodes", head + "cap_drop = ALL\n[container#1]\ntype = docker\nimage = alpine\n", head + "cap_drop = ALL\ncap_drop@encapnodes = NET_RAW\n[container#1]\ntype = docker\nimage = alpine\n"},
	} {
		assert.Error(t, write(tc.from, tc.to), tc.msg)
	}

	withDrop := head + "[env]\nd = ALL\n[container#1]\ntype = docker\nimage = alpine\ncap_drop = {env.d}\n"
	assert.Error(t, write(withDrop, withDrop+"[env]\nd@encapnodes = NET_RAW\n"), "a referenced drop lifted on the encap nodes")

	withEnv := head + "[env]\ncaps = NET_BIND_SERVICE\n[container#1]\ntype = docker\nimage = alpine\ncap_add = {env.caps}\n"
	assert.Error(t, write(withEnv, withEnv+"[env]\ncaps@encapnodes = SYS_ADMIN\n"), "a capability added on the encap nodes")

	withCmd := head + "[env]\ncmd = /bin/true\n[app#1]\ntype = simple\nstart = /bin/true\npre_start = {env.cmd}\n"
	assert.Error(t, write(withCmd, withCmd+"[env]\ncmd@encapnodes = /bin/evil\n"), "a command root wrote changed on the encap nodes")

	assert.NoError(t, write(container+"cap_drop@encapnodes = NET_RAW\n", container+"cap_drop@encapnodes = NET_RAW MKNOD\n"), "a drop added on the encap nodes")
	assert.NoError(t, write(container+"cap_drop = NET_RAW\n", container+"cap_drop = NET_RAW\ncap_drop@encapnodes = ALL\n"), "every capability dropped on the encap nodes")
	assert.NoError(t, write(container, container+"comment = x\n"), "a write changing no rule")
}
