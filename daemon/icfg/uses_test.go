package icfg

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/hostname"

	_ "github.com/opensvc/om3/v3/drivers/resappforking"
	_ "github.com/opensvc/om3/v3/drivers/resdiskdisk"
	_ "github.com/opensvc/om3/v3/drivers/resdiskrados"
	_ "github.com/opensvc/om3/v3/drivers/resipnetns"
	_ "github.com/opensvc/om3/v3/drivers/resvol"
)

// Each node publishes the objects the instance uses as it evaluates the
// configuration: a keyword scoped to a node names what is used there, and a
// disabled resource uses nothing.
func TestGetUsesIsEvaluatedPerNode(t *testing.T) {
	p, err := naming.ParsePath("repro/svc/d")
	require.NoError(t, err)
	conf := `
[DEFAULT]
nodes = n1 n2
unprovision = false

[volume#1]
name = {name}-data
configs = d/*:/cfg
secrets = d/*:/sec
install@n2 = /etc/x from ./cfg/n2only key k

[volume#2]
disable = true
name = off

[app#1]
environment = DB_PASSWORD from ./sec/db key password
`
	oc, err := object.NewConfigurer(p, object.WithConfigData([]byte(conf)), object.WithVolatile(true))
	require.NoError(t, err)
	m := &Manager{path: p}

	usesOn := func(node string) []string {
		defer hostname.Impersonate(node)()
		return m.getUses(oc.Config())
	}
	assert.Equal(t, []string{"repro/cfg/d", "repro/sec/d", "repro/sec/db", "repro/vol/d-data"}, usesOn("n1"))
	assert.Equal(t, []string{"repro/cfg/d", "repro/cfg/n2only", "repro/sec/d", "repro/sec/db", "repro/vol/d-data"}, usesOn("n2"))
}

// A reference the node can't resolve leaves no datastore name in the line:
// the instance uses no datastore through it, and the install command,
// reading the same line, installs from none either.
func TestGetUsesOfAnUnresolvedReference(t *testing.T) {
	p, err := naming.ParsePath("repro/svc/d")
	require.NoError(t, err)
	for _, ref := range []string{"{env.missing}", "{missing.kw}"} {
		conf := "[DEFAULT]\nnodes = n1\n\n[volume#1]\nname = data\ninstall = /etc/x from ./cfg/" + ref + " key k\n"
		oc, err := object.NewConfigurer(p, object.WithConfigData([]byte(conf)), object.WithVolatile(true))
		require.NoError(t, err)
		m := &Manager{path: p}
		assert.Equal(t, []string{"repro/vol/data"}, m.getUses(oc.Config()), ref)
	}
}

// Each resource publishes what it uses, as the object does for all of them:
// a resource enabled again says the datastores it starts using even when
// another resource uses them already. A disabled resource uses nothing.
func TestGetResourcesSayWhatEachUses(t *testing.T) {
	p, err := naming.ParsePath("repro/svc/d")
	require.NoError(t, err)
	conf := `
[DEFAULT]
nodes = n1

[volume#1]
name = data
install = /k1.conf from ./cfg/demo key k1.conf

[volume#2]
name = data2
install = /k1.conf from ./cfg/demo key k1.conf
disable = true

[app#1]
environment = DB_PASSWORD from ./sec/db key password
`
	oc, err := object.NewConfigurer(p, object.WithConfigData([]byte(conf)), object.WithVolatile(true))
	require.NoError(t, err)
	m := &Manager{path: p}
	defer hostname.Impersonate("n1")()

	resources := m.getResources(oc.Config())
	assert.Equal(t, []string{"repro/cfg/demo", "repro/vol/data"}, resources["volume#1"].Uses)
	assert.Empty(t, resources["volume#2"].Uses, "a disabled resource uses nothing")
	assert.Equal(t, []string{"repro/sec/db"}, resources["app#1"].Uses)
	assert.Equal(t, []string{"repro/cfg/demo", "repro/sec/db", "repro/vol/data"}, m.getUses(oc.Config()),
		"the object uses what its resources do")

	enabled, err := object.NewConfigurer(p, object.WithConfigData([]byte(strings.Replace(conf, "disable = true", "disable = false", 1))), object.WithVolatile(true))
	require.NoError(t, err)
	assert.Equal(t, []string{"repro/cfg/demo", "repro/vol/data2"}, m.getResources(enabled.Config())["volume#2"].Uses,
		"enabled again, it uses the datastore volume#1 uses already")
	assert.Equal(t, []string{"repro/cfg/demo", "repro/sec/db", "repro/vol/data", "repro/vol/data2"}, m.getUses(enabled.Config()),
		"while the object only starts using the vol, not the datastore")
}

// An ip, a drbd disk or a vm joining a network object uses it, which keeps
// it from a delete while the object leaves its unprovision to the sysadmin.
// A network of the cluster configuration is no object to use.
func TestGetUsesSaysTheNetworkObjectsJoined(t *testing.T) {
	prev := objectExists
	t.Cleanup(func() { objectExists = prev })
	objectExists = func(p naming.Path) bool { return p.Name == "backend" }
	p, err := naming.ParsePath("repro/svc/d")
	require.NoError(t, err)
	conf := "[DEFAULT]\nnodes = n1\n\n[ip#1]\ntype = netns\nnetns = container#1\nnetwork = backend\n\n[ip#2]\ntype = netns\nnetns = container#1\nnetwork = front\n"
	oc, err := object.NewConfigurer(p, object.WithConfigData([]byte(conf)), object.WithVolatile(true))
	require.NoError(t, err)
	m := &Manager{path: p}
	assert.Equal(t, []string{"system/network/backend"}, m.getUses(oc.Config()))
}

// A vol taking its storage from a pool object uses it, named by its name
// or by its path. A pool of the cluster configuration is no object to use.
func TestGetUsesSaysThePoolObjectOfAVol(t *testing.T) {
	prev := objectExists
	t.Cleanup(func() { objectExists = prev })
	objectExists = func(p naming.Path) bool { return p.Name == "fast" }
	p, err := naming.ParsePath("repro/vol/d")
	require.NoError(t, err)
	for conf, want := range map[string][]string{
		"[DEFAULT]\nnodes = n1\npool = fast\n":             {"system/pool/fast"},
		"[DEFAULT]\nnodes = n1\npool = system/pool/fast\n": {"system/pool/fast"},
		"[DEFAULT]\nnodes = n1\npool = slow\n":             {},
		"[DEFAULT]\nnodes = n1\npool = ./pool/fast\n":      {"repro/pool/fast"},
	} {
		oc, err := object.NewConfigurer(p, object.WithConfigData([]byte(conf)), object.WithVolatile(true))
		require.NoError(t, err)
		m := &Manager{path: p}
		assert.Equal(t, want, m.getUses(oc.Config()), conf)
	}
}

// A disk uses the array object it is made on, as a vol of a rados pool maps
// its image with the keyring of its array at each start: a bare name is the
// one the cluster offers, an array of the cluster configuration being none.
func TestGetUsesSaysTheArrayObjectOfADisk(t *testing.T) {
	prev := objectExists
	t.Cleanup(func() { objectExists = prev })
	objectExists = func(p naming.Path) bool { return p.Name == "ceph1" }
	p, err := naming.ParsePath("repro/vol/d")
	require.NoError(t, err)
	for conf, want := range map[string][]string{
		"[DEFAULT]\nnodes = n1\n[disk#0]\ntype = rados\narray = repro/array/ceph1\n":                      {"repro/array/ceph1"},
		"[DEFAULT]\nnodes = n1\n[disk#0]\ntype = rados\narray = ./array/ceph1\n":                          {"repro/array/ceph1"},
		"[DEFAULT]\nnodes = n1\n[disk#0]\ntype = disk\narray = ceph1\n":                                   {"system/array/ceph1"},
		"[DEFAULT]\nnodes = n1\n[disk#0]\ntype = disk\narray = san1\n":                                    {},
		"[DEFAULT]\nnodes = n1\n[disk#0]\ntype = rados\narray = other/array/ceph1\n":                      {},
		"[DEFAULT]\nnodes = n1\n[disk#0]\ntype = rados\narray = ceph1\ndisable = true\n":                  {},
		"[DEFAULT]\nnodes = n1\n[disk#0]\ntype = rados\narray = repro/array/ceph1\n[fs#0]\ntype = flag\n": {"repro/array/ceph1"},
	} {
		oc, err := object.NewConfigurer(p, object.WithConfigData([]byte(conf)), object.WithVolatile(true))
		require.NoError(t, err)
		m := &Manager{path: p}
		assert.Equal(t, want, m.getUses(oc.Config()), conf)
	}
}

// An array of another namespace is a use of an object only when its share
// admits the namespace of the object, as arrayceph.Connect judges it at each
// start: one its namespace may not use holds nothing from its owner's
// purge, and the uses the object publishes say nothing of it, not even
// whether it exists. An array of the namespace of the object, or of the
// system namespace, is one on existence.
func TestArrayUsableChecksTheShareOfAnotherNamespace(t *testing.T) {
	env := testhelper.Setup(t)
	env.InstallFile("../../testdata/cluster.conf", "etc/cluster.conf")
	_, err := object.SetClusterConfig()
	require.NoError(t, err)
	for path, conf := range map[string]string{
		"ns1/array/shared":   "[DEFAULT]\ntype = ceph\nmon_host = mon1\nclient_id = c\nshare = ns2\n",
		"ns1/array/unshared": "[DEFAULT]\ntype = ceph\nmon_host = mon1\nclient_id = c\n",
		"ns1/array/all":      "[DEFAULT]\ntype = ceph\nmon_host = mon1\nclient_id = c\nshare = *\n",
		"ns2/array/own":      "[DEFAULT]\ntype = ceph\nmon_host = mon1\nclient_id = c\n",
		"system/array/san1":  "[DEFAULT]\ntype = freenas\napi = https://san1.example\nusername = u\n",
	} {
		p, err := naming.ParsePath(path)
		require.NoError(t, err)
		o, err := object.NewArray(p, object.WithConfigData([]byte(conf)))
		require.NoError(t, err)
		require.NoError(t, o.Config().Commit())
	}
	for path, want := range map[string]bool{
		"ns1/array/shared":   true,
		"ns1/array/unshared": false,
		"ns1/array/all":      true,
		"ns1/array/missing":  false,
		"ns2/array/own":      true,
		"system/array/san1":  true,
	} {
		p, err := naming.ParsePath(path)
		require.NoError(t, err)
		assert.Equal(t, want, arrayUsable(p, "ns2"), path)
	}
}
