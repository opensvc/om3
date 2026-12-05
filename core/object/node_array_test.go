package object_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/array"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/pool"
	_ "github.com/opensvc/om3/v3/drivers/arrayceph"
	"github.com/opensvc/om3/v3/drivers/arrayfreenas"
	_ "github.com/opensvc/om3/v3/drivers/arraypure"
	_ "github.com/opensvc/om3/v3/drivers/pooldirectory"
	_ "github.com/opensvc/om3/v3/drivers/poolloop"
	_ "github.com/opensvc/om3/v3/drivers/poolrados"
	_ "github.com/opensvc/om3/v3/drivers/poolshm"
	_ "github.com/opensvc/om3/v3/drivers/switchbrocade"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/key"
)

// The arrays of the node are the array#<name> sections of the cluster
// configuration, in their order, an array object of the system namespace
// replacing the section of its name, then the other array objects by name.
// A name alone names the object, or else the section, and the pools bind
// their array the same way.
func TestTheArrayObjectsAreArrays(t *testing.T) {
	env := testhelper.Setup(t)
	clusterConf := "[cluster]\nname = c1\nsecret = 0123456789abcdef0123456789abcdef\n\n" +
		"[array#a1]\ntype = freenas\napi = https://a1.example/api/v2.0\nusername = om\n\n" +
		"[array#a2]\ntype = freenas\napi = https://section.example/api/v2.0\nusername = om\n"
	require.NoError(t, os.WriteFile(filepath.Join(env.Root, "etc", "cluster.conf"), []byte(clusterConf), 0o600))
	_, err := object.SetClusterConfig()
	require.NoError(t, err)
	for _, name := range []string{"a2", "a3"} {
		p := naming.Path{Namespace: naming.NsSys, Kind: naming.KindArray, Name: name}
		o, err := object.NewArray(p, object.WithConfigData([]byte("[DEFAULT]\ntype = freenas\napi = https://"+name+".example/api/v2.0\nusername = om\npassword = from . key password\n")))
		require.NoError(t, err)
		require.NoError(t, o.Config().Commit())
	}
	n, err := object.NewNode(object.WithVolatile(true))
	require.NoError(t, err)
	assert.Equal(t, []object.ArrayItem{
		{Name: "a1", Type: "freenas"},
		{Name: "a2", Type: "freenas", Path: "system/array/a2"},
		{Name: "a3", Type: "freenas", Path: "system/array/a3"},
	}, n.ListArrays())

	a2 := n.Array("a2")
	require.NotNil(t, a2)
	assert.Equal(t, "system/array/a2", a2.Path().String())
	assert.Equal(t, key.New("DEFAULT", "api"), a2.Key("api"))
	assert.Equal(t, "https://a2.example/api/v2.0", a2.Config().GetString(a2.Key("api")), "the object, not the section")
	a1 := n.Array("a1")
	require.NotNil(t, a1)
	assert.True(t, a1.Path().IsZero())
	assert.Equal(t, key.New("array#a1", "api"), a1.Key("api"))
	assert.Nil(t, n.Array("nope"))

	bound := arrayfreenas.New()
	array.Bind(bound, "system/array/a3", n.MergedConfig())
	assert.Equal(t, "https://a3.example/api/v2.0", bound.Config().GetString(bound.Key("api")))
	bound = arrayfreenas.New()
	array.Bind(bound, "a1", n.MergedConfig())
	assert.Equal(t, "https://a1.example/api/v2.0", bound.Config().GetString(bound.Key("api")))
}

// The arrays a command lists or selects among are the arrays of the node,
// then the array objects of the other namespaces by path, those of a driver
// serving a namespace: a ceph array of a namespace is, a freenas one is not.
// The arrays of the node, which the push reads by name, are the system ones.
func TestListAllArraysHasTheArraysOfTheNamespaces(t *testing.T) {
	env := testhelper.Setup(t)
	clusterConf := "[cluster]\nname = c1\nsecret = 0123456789abcdef0123456789abcdef\n"
	require.NoError(t, os.WriteFile(filepath.Join(env.Root, "etc", "cluster.conf"), []byte(clusterConf), 0o600))
	_, err := object.SetClusterConfig()
	require.NoError(t, err)
	for p, conf := range map[string]string{
		"system/array/ceph": "[DEFAULT]\ntype = ceph\nmon_host = 10.0.0.22\nclient_id = admin\n",
		"test/array/ceph":   "[DEFAULT]\ntype = ceph\nmon_host = 10.0.0.22\nclient_id = test\n",
		"test/array/fn":     "[DEFAULT]\ntype = freenas\napi = https://fn.example/api/v2.0\nusername = om\n",
	} {
		path, err := naming.ParsePath(p)
		require.NoError(t, err)
		o, err := object.NewArray(path, object.WithConfigData([]byte(conf)))
		require.NoError(t, err)
		require.NoError(t, o.Config().Commit())
	}
	n, err := object.NewNode(object.WithVolatile(true))
	require.NoError(t, err)
	assert.Equal(t, []object.ArrayItem{
		{Name: "ceph", Type: "ceph", Path: "system/array/ceph"},
	}, n.ListArrays())
	assert.Equal(t, []object.ArrayItem{
		{Name: "ceph", Type: "ceph", Path: "system/array/ceph"},
		{Name: "ceph", Type: "ceph", Path: "test/array/ceph"},
	}, n.ListAllArrays())
}

// The pools of the node are the pool#<name> sections of the cluster
// configuration, in their order, a pool object of the system namespace
// replacing the section of its name, then the other pool objects by name,
// and the implicit shm and default pools when nothing names them. A volume
// names a pool object by its name or by its path, which count as one pool.
func TestThePoolObjectsArePools(t *testing.T) {
	env := testhelper.Setup(t)
	clusterConf := "[cluster]\nname = c1\nsecret = 0123456789abcdef0123456789abcdef\n\n" +
		"[pool#p0]\ntype = directory\npath = /srv/p0\n\n" +
		"[pool#p1]\ntype = directory\npath = /srv/section\n"
	require.NoError(t, os.WriteFile(filepath.Join(env.Root, "etc", "cluster.conf"), []byte(clusterConf), 0o600))
	_, err := object.SetClusterConfig()
	require.NoError(t, err)
	for name, conf := range map[string]string{
		"p1":      "[DEFAULT]\ntype = directory\npath = /srv/p1\n",
		"default": "[DEFAULT]\ntype = directory\npath = /srv/default\n",
	} {
		p := naming.Path{Namespace: naming.NsSys, Kind: naming.KindPool, Name: name}
		o, err := object.NewPool(p, object.WithConfigData([]byte(conf)))
		require.NoError(t, err)
		require.NoError(t, o.Config().Commit())
	}
	n, err := object.NewNode(object.WithVolatile(true))
	require.NoError(t, err)
	assert.Equal(t, []string{"p0", "p1", "default", "shm"}, n.ListPools())
	pools := make(map[string]pool.Pooler)
	names := make([]string, 0)
	for _, p := range n.Pools() {
		pools[p.Name()] = p
		names = append(names, p.Name())
	}
	assert.Equal(t, []string{"p0", "p1", "default", "shm"}, names)
	assert.True(t, pools["p0"].Path().IsZero())
	assert.Equal(t, "system/pool/p1", pools["p1"].Path().String())
	assert.Equal(t, "/srv/p1", pools["p1"].Config().GetString(pools["p1"].Key("path")), "the object, not the section")
	assert.Equal(t, "directory", pools["default"].Type(), "an object of the name of an implicit pool replaces it")
	assert.Equal(t, "shm", pools["shm"].Type())

	assert.Equal(t, "p1", pool.RefName("system/pool/p1", "ns1"))
	assert.Equal(t, "p1", pool.RefName("p1", "ns1"))
	assert.Equal(t, "ns1/pool/p1", pool.RefName("ns1/pool/p1", "ns2"), "a pool of a namespace is named by its path")
	assert.Equal(t, "ns1/pool/p1", pool.RefName("./pool/p1", "ns1"))
}

// A pool object of a namespace is one of a namespaced driver, a rados pool on
// a ceph array, named by its path. A volume of the namespace takes it first,
// then a pool of the system namespace whose share admits the namespace, or a
// pool of the cluster configuration. Its filesystems are mounted nosuid and
// nodev, whatever the pool says.
func TestTheNamespacePools(t *testing.T) {
	env := testhelper.Setup(t)
	clusterConf := "[cluster]\nname = c1\nsecret = 0123456789abcdef0123456789abcdef\n\n" +
		"[pool#p0]\ntype = directory\npath = /srv/p0\n"
	require.NoError(t, os.WriteFile(filepath.Join(env.Root, "etc", "cluster.conf"), []byte(clusterConf), 0o600))
	_, err := object.SetClusterConfig()
	require.NoError(t, err)
	for s, conf := range map[string]string{
		"system/pool/shared":  "[DEFAULT]\ntype = loop\npath = /srv/shared\nshare = ns1\n",
		"system/pool/private": "[DEFAULT]\ntype = directory\npath = /srv/private\n",
		"ns1/pool/fast":       "[DEFAULT]\ntype = rados\nrbd_pool = rbd\narray = ./array/ceph1\nmnt_opt = suid\n",
		"ns1/pool/dir":        "[DEFAULT]\ntype = directory\npath = /srv/ns1\n",
	} {
		p, err := naming.ParsePath(s)
		require.NoError(t, err)
		o, err := object.NewPool(p, object.WithConfigData([]byte(conf)))
		require.NoError(t, err)
		require.NoError(t, o.Config().Commit())
	}
	n, err := object.NewNode(object.WithVolatile(true))
	require.NoError(t, err)
	assert.Equal(t, []string{"p0", "private", "shared", "ns1/pool/dir", "ns1/pool/fast", "shm", "default"}, n.ListPools())
	pools := make(map[string]pool.Pooler)
	for _, p := range n.Pools() {
		pools[p.Name()] = p
	}
	assert.NotContains(t, pools, "ns1/pool/dir", "a directory pool is the system namespace's alone")
	require.Contains(t, pools, "ns1/pool/fast")
	fast := pools["ns1/pool/fast"]

	usable := func(namespace string) []string {
		l := make([]string, 0)
		for _, p := range n.Pools() {
			if pool.Usable(p, namespace) {
				l = append(l, p.Name())
			}
		}
		return l
	}
	assert.Equal(t, []string{"p0", "shared", "ns1/pool/fast", "shm", "default"}, usable("ns1"))
	assert.Equal(t, []string{"p0", "shm", "default"}, usable("ns2"))
	assert.Equal(t, []string{"p0", "private", "shared", "shm", "default"}, usable("system"))

	type fsPooler interface {
		pool.Pooler
		FSType() string
		MntOptions() string
		MkblkOptions() string
		MkfsOptions() string
	}
	fs := pool.FS{Pool: fast.(fsPooler), Name: "v1", FsIndex: 1, OnDisk: "disk#0"}
	assert.Contains(t, fs.Keywords(), "fs#1.mnt_opt=suid,nosuid,nodev", "the options of the pool, then the ones of a namespace")
	fs = pool.FS{Pool: pools["shared"].(fsPooler), Name: "v1", FsIndex: 1, OnDisk: "disk#0"}
	for _, s := range fs.Keywords() {
		assert.NotContains(t, s, "nosuid", "a pool of the system namespace says its options")
	}
}

// The array objects of the system namespace a name keyword names, as the
// sections migrated to objects keep it: the collector names an array with the
// name it answers to on its api, or the serial of a symmetrix.
func TestArrayObjectsNamed(t *testing.T) {
	env := testhelper.Setup(t)
	clusterConf := "[cluster]\nname = c1\nsecret = 0123456789abcdef0123456789abcdef\n"
	require.NoError(t, os.WriteFile(filepath.Join(env.Root, "etc", "cluster.conf"), []byte(clusterConf), 0o600))
	_, err := object.SetClusterConfig()
	require.NoError(t, err)
	for name, conf := range map[string]string{
		"x1":   "[DEFAULT]\ntype = xtremio\nname = xio-prod\napi = https://x1.example/api/json/v3\nusername = om\n",
		"x2":   "[DEFAULT]\ntype = xtremio\napi = https://x2.example/api/json/v3\nusername = om\n",
		"vmax": "[DEFAULT]\ntype = symmetrix\nname = 000297600001\n",
	} {
		p := naming.Path{Namespace: naming.NsSys, Kind: naming.KindArray, Name: name}
		o, err := object.NewArray(p, object.WithConfigData([]byte(conf)))
		require.NoError(t, err)
		require.NoError(t, o.Config().Commit())
	}
	assert.Equal(t, []string{"system/array/x1"}, object.ArrayObjectsNamed("xio-prod").StrSlice())
	assert.Equal(t, []string{"system/array/vmax"}, object.ArrayObjectsNamed("000297600001").StrSlice())
	assert.Empty(t, object.ArrayObjectsNamed("x2"), "the object name is not its name keyword")
	assert.Empty(t, object.ArrayObjectsNamed(""))
}

// The push of an array is a job of the array object, on its schedule
// keyword: the node schedules the one of an array#<name> section only, an
// array object replacing the section of its name pushing it itself. An array
// whose driver reports nothing, as freenas, has no job.
func TestTheArrayObjectSchedulesItsPush(t *testing.T) {
	env := testhelper.Setup(t)
	clusterConf := "[cluster]\nname = c1\nsecret = 0123456789abcdef0123456789abcdef\n\n" +
		"[array#a1]\ntype = pure\nclient_id = om\nschedule = @1d\n\n" +
		"[array#a2]\ntype = pure\nclient_id = section\nschedule = @1d\n\n" +
		"[array#f1]\ntype = freenas\napi = https://f1.example/api/v2.0\nusername = om\nschedule = @1d\n"
	require.NoError(t, os.WriteFile(filepath.Join(env.Root, "etc", "cluster.conf"), []byte(clusterConf), 0o600))
	_, err := object.SetClusterConfig()
	require.NoError(t, err)
	p := naming.Path{Namespace: naming.NsSys, Kind: naming.KindArray, Name: "a2"}
	o, err := object.NewArray(p, object.WithConfigData([]byte("[DEFAULT]\ntype = pure\nclient_id = om\nschedule = @2d\n")))
	require.NoError(t, err)
	require.NoError(t, o.Config().Commit())
	f2, err := object.NewArray(naming.Path{Namespace: naming.NsSys, Kind: naming.KindArray, Name: "f2"}, object.WithConfigData([]byte("[DEFAULT]\ntype = freenas\napi = https://f2.example/api/v2.0\nusername = om\nschedule = @2d\n")))
	require.NoError(t, err)
	require.NoError(t, f2.Config().Commit())
	assert.Empty(t, f2.Schedules(), "freenas reports nothing: no push job")

	table := o.Schedules()
	require.Len(t, table, 1)
	assert.Equal(t, "pusharray", table[0].Action)
	assert.Equal(t, "@2d", table[0].Schedule)
	assert.Equal(t, p, table[0].Path)
	assert.True(t, table[0].RequireCollector)

	n, err := object.NewNode(object.WithVolatile(true))
	require.NoError(t, err)
	keys := make([]string, 0)
	for _, e := range n.Schedules() {
		if e.Action == "pusharray" {
			keys = append(keys, e.Key)
		}
	}
	assert.Equal(t, []string{"array#a1.schedule"}, keys, "the section a2 is replaced by the object, f1 reports nothing")
}

// The switches of the node are the switch#<name> sections of the node and
// cluster configuration, in their order, a switch object of the system
// namespace replacing the section of its name, then the other switch objects
// by name. A name alone names the object, or else the section. The push of
// a switch object is its own job, which one of its nodes runs, the node
// scheduling the one of a section the object does not replace.
func TestTheSwitchObjectsAreSwitches(t *testing.T) {
	env := testhelper.Setup(t)
	clusterConf := "[cluster]\nname = c1\nsecret = 0123456789abcdef0123456789abcdef\n\n" +
		"[switch#s1]\ntype = brocade\nname = s1.example\nusername = admin\nschedule = @1d\n\n" +
		"[switch#s2]\ntype = brocade\nname = section.example\nusername = admin\nschedule = @1d\n"
	require.NoError(t, os.WriteFile(filepath.Join(env.Root, "etc", "cluster.conf"), []byte(clusterConf), 0o600))
	_, err := object.SetClusterConfig()
	require.NoError(t, err)
	for _, name := range []string{"s2", "s3"} {
		p := naming.Path{Namespace: naming.NsSys, Kind: naming.KindSwitch, Name: name}
		o, err := object.NewSwitch(p, object.WithConfigData([]byte("[DEFAULT]\ntype = brocade\nname = "+name+".example\nusername = admin\npassword = from . key password\nschedule = @2d\n")))
		require.NoError(t, err)
		require.NoError(t, o.Config().Commit())
		if name == "s2" {
			table := o.Schedules()
			require.Len(t, table, 1)
			assert.Equal(t, "pushswitch", table[0].Action)
			assert.Equal(t, "@2d", table[0].Schedule)
			assert.Equal(t, p, table[0].Path)
			assert.True(t, table[0].RequireCollector)
			assert.True(t, table[0].OneInstance)
		}
	}
	n, err := object.NewNode(object.WithVolatile(true))
	require.NoError(t, err)
	assert.Equal(t, []object.SwitchItem{
		{Name: "s1", Type: "brocade"},
		{Name: "s2", Type: "brocade", Path: "system/switch/s2"},
		{Name: "s3", Type: "brocade", Path: "system/switch/s3"},
	}, n.ListSwitches())

	s2 := n.Switch("s2")
	require.NotNil(t, s2)
	assert.Equal(t, "system/switch/s2", s2.Path().String())
	assert.Equal(t, "s2.example", s2.Config().GetString(key.New("DEFAULT", "name")), "the object, not the section")
	s1 := n.Switch("switch#s1")
	require.NotNil(t, s1)
	assert.True(t, s1.Path().IsZero())
	assert.Equal(t, "switch#s1", s1.Name())
	assert.Nil(t, n.Switch("nope"))

	keys := make([]string, 0)
	for _, e := range n.Schedules() {
		if e.Action == "pushswitch" {
			keys = append(keys, e.Key)
		}
	}
	assert.Equal(t, []string{"switch#s1.schedule"}, keys, "the section s2 is replaced by the object")
}
