//go:build linux

package daemonapi

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/xconfig"
)

// writeCaps runs what a write of the administrator of the test namespace
// goes through, for the object test/svc/foo: the keyword policy over what
// the write changes, then the check of the capabilities dropped. An empty
// from is an object being created.
func writeCaps(t *testing.T, from, to string) error {
	t.Helper()
	p, _ := naming.ParsePath("test/svc/foo")
	var fromCfg *xconfig.T
	if from != "" {
		fromCfg = configOf(t, from)
	}
	toCfg := configOf(t, to)
	if err := configRbacChanges(admin, p.Kind, fromCfg, toCfg); err != nil {
		return err
	}
	return errors.Join(capDropRbac(admin, fromCfg, toCfg)...)
}

// The administrator of a namespace adds to the capabilities a container or a
// task drops, and may not take one out, by a set, an unset, a scope, a
// reference or DEFAULT: a drop root wrote is a confinement. cap_add stays
// root's.
func TestTheCapabilitiesDroppedAreNotLiftedByAnAdmin(t *testing.T) {
	knownNodes(t)
	for _, section := range []string{"container#1", "task#1"} {
		head := netNode + "[" + section + "]\ntype = docker\nimage = alpine\n"
		from := head + "cap_drop = ALL\n"
		for _, to := range []string{
			from + "comment = edited\n",
			head + "cap_drop = all NET_RAW\n",
			head + "cap_drop = all\n",
		} {
			assert.NoErrorf(t, writeCaps(t, from, to), "%s", to)
		}
		for _, to := range []string{
			head,
			head + "cap_drop = NET_RAW\n",
			from + "cap_drop@node1 = NET_RAW\n",
			netNode + "[env]\ncaps = NET_RAW\n[" + section + "]\ntype = docker\nimage = alpine\ncap_drop = {env.caps}\n",
		} {
			assert.Errorf(t, writeCaps(t, from, to), "%s", to)
		}
		// A drop of DEFAULT is lifted by a section dropping less.
		fromDefault := "[DEFAULT]\nnodes = *\ncap_drop = ALL\n[" + section + "]\ntype = docker\nimage = alpine\n"
		assert.Error(t, writeCaps(t, fromDefault, fromDefault+"cap_drop = NET_RAW\n"), "DEFAULT")

		// A drop of DEFAULT binds a section created after it.
		other := "[container#9]\ntype = docker\nimage = alpine\n"
		assert.Error(t, writeCaps(t, fromDefault, fromDefault+other+"cap_drop = NET_RAW\n"), "section created dropping less than DEFAULT")
		assert.NoError(t, writeCaps(t, fromDefault, fromDefault+other), "section created dropping what DEFAULT says")
		assert.NoError(t, writeCaps(t, fromDefault, fromDefault+other+"cap_drop = ALL NET_RAW\n"), "section created dropping more")

		// The section taken away runs nothing, and lifts nothing.
		assert.NoError(t, writeCaps(t, from, netNode), "section deleted")
		// A section created drops what it says.
		assert.NoError(t, writeCaps(t, "", head+"cap_drop = NET_RAW\n"), "created")
		assert.NoError(t, writeCaps(t, from, from+"[container#9]\ntype = docker\nimage = alpine\ncap_drop = NET_RAW\n"), "created, no drop in DEFAULT")

		assert.Error(t, writeCaps(t, head, head+"cap_add = NET_BIND_SERVICE\n"), "cap_add")
	}
}

// The DEFAULT drop binds the containers created after it, so an admin does
// not lessen it while no container reads it, nor with the containers taken
// away in the same write, to create them again after: it is judged as a new
// container reads it. Adding to it is still allowed, and so is taking away a
// section holding its own drop.
func TestTheDefaultDropIsNotLiftedWithNoContainer(t *testing.T) {
	knownNodes(t)
	noContainer := netNode + "cap_drop = ALL\n"
	container := "[container#1]\ntype = docker\nimage = alpine\n"
	for _, c := range []struct{ msg, from, to string }{
		{"unset with no container", noContainer, netNode},
		{"lessened with no container", noContainer, netNode + "cap_drop = NET_RAW\n"},
		{"lifted on a node with no container", noContainer, noContainer + "cap_drop@node1 = NET_RAW\n"},
		{"unset with the containers taken away", noContainer + container, netNode},
	} {
		assert.Errorf(t, writeCaps(t, c.from, c.to), "%s", c.msg)
	}
	for _, c := range []struct{ msg, from, to string }{
		{"added to", netNode + "cap_drop = NET_RAW\n", netNode + "cap_drop = NET_RAW MKNOD\n"},
		{"set with no container", netNode, noContainer},
		{"a comment", noContainer, noContainer + "comment = edited\n"},
		{"a section holding its own drop taken away", netNode + container + "cap_drop = ALL\n", netNode},
	} {
		assert.NoErrorf(t, writeCaps(t, c.from, c.to), "%s", c.msg)
	}
}
