package object_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/util/hostname"

	_ "github.com/opensvc/om3/v3/drivers/resdiskdrbd"
	_ "github.com/opensvc/om3/v3/drivers/resdiskloop"
	_ "github.com/opensvc/om3/v3/drivers/resdisklv"
	_ "github.com/opensvc/om3/v3/drivers/resdiskraw"
	_ "github.com/opensvc/om3/v3/drivers/resdiskvg"
	_ "github.com/opensvc/om3/v3/drivers/resdiskzpool"
	_ "github.com/opensvc/om3/v3/drivers/resdiskzvol"
	_ "github.com/opensvc/om3/v3/drivers/resfshost"
	_ "github.com/opensvc/om3/v3/drivers/resvol"
)

// standbyStack is a drbd on a logical volume, its volume group and a loop,
// under the filesystem of the service.
const standbyStack = `
[disk#0]
type = loop
file = /srv/web.img

[disk#1]
type = vg
name = web
pvs = disk#0

[disk#2]
type = lv
vg = {disk#1.name}
name = lv1

[disk#3]
type = drbd
res = web
disk = {disk#2.exposed_devs[0]}

[fs#1]
type = ext4
dev = disk#3
mnt = /srv/web
`

func standbyOf(t *testing.T, conf, node string) map[string]string {
	t.Helper()
	p, err := naming.ParsePath("ns1/svc/web")
	require.NoError(t, err)
	oc, err := object.NewConfigurer(p, object.WithConfigData([]byte("[DEFAULT]\nnodes = n1 n2 n3\n"+conf)), object.WithVolatile(true))
	require.NoError(t, err)
	m := make(map[string]string)
	for rid, s := range object.StandbyOf(oc.Config(), node) {
		m[rid] = s.For
	}
	return m
}

func TestStandbyOf(t *testing.T) {
	cases := map[string]struct {
		conf string
		node string
		want map[string]string
	}{
		"a drbd is standby, and all it is built on": {
			conf: standbyStack,
			want: map[string]string{"disk#3": "", "disk#2": "disk#3", "disk#1": "disk#2", "disk#0": "disk#1"},
		},
		"nothing is standby with no standby resource": {
			conf: standbyStack + "\n[disk#3]\nstandby = false\n",
			want: map[string]string{},
		},
		"a replica left down on a node leaves its stack down there": {
			conf: standbyStack + "\n[disk#3]\nstandby@n2 = false\n",
			node: "n2",
			want: map[string]string{},
		},
		"and up on the others": {
			conf: standbyStack + "\n[disk#3]\nstandby@n2 = false\n",
			node: "n1",
			want: map[string]string{"disk#3": "", "disk#2": "disk#3", "disk#1": "disk#2", "disk#0": "disk#1"},
		},
		"a resource saying no is right, and what is below it with it": {
			conf: standbyStack + "\n[disk#1]\nstandby = false\n",
			want: map[string]string{"disk#3": "", "disk#2": "disk#3"},
		},
		"a resource saying yes needs no other": {
			conf: standbyStack + "\n[disk#1]\nstandby = true\n",
			want: map[string]string{"disk#3": "", "disk#2": "disk#3", "disk#1": "", "disk#0": "disk#1"},
		},
		"a standby filesystem needs its disks too": {
			conf: "[disk#1]\ntype = lv\nvg = data\nname = a\n[fs#1]\ntype = ext4\ndev = {disk#1.exposed_devs[0]}\nmnt = /srv/a\nstandby = true\n",
			want: map[string]string{"fs#1": "", "disk#1": "fs#1"},
		},
		"a bind mount needs the filesystem it is made from": {
			conf: "[fs#1]\ntype = ext4\ndev = /dev/sdb\nmnt = /srv/a\n[fs#2]\ntype = bind\ndev = {fs#1.mnt}/sub\nmnt = /srv/b\nstandby = true\n",
			want: map[string]string{"fs#2": "", "fs#1": "fs#2"},
		},
		"a device path or a name leads to no resource": {
			conf: "[disk#1]\ntype = lv\nvg = data\nname = a\n[disk#2]\ntype = drbd\nres = a\ndisk = /dev/data/a\n",
			want: map[string]string{"disk#2": ""},
		},
		"a reference is followed through the env": {
			conf: "[env]\ndev = {disk#1.exposed_devs[0]}\n[disk#1]\ntype = lv\nvg = data\nname = a\n[disk#2]\ntype = drbd\nres = a\ndisk = {env.dev}\n",
			want: map[string]string{"disk#2": "", "disk#1": "disk#2"},
		},
		"several devices, the parity words, the mappings": {
			conf: "[disk#1]\ntype = loop\nfile = /a\n[disk#2]\ntype = loop\nfile = /b\n[disk#3]\ntype = loop\nfile = /c\n[disk#4]\ntype = zpool\nname = tank\nvdev = mirror disk#1 {disk#2.exposed_devs[0]}\nstandby = true\n[disk#5]\ntype = raw\ndevs = disk#3:/dev/x\nstandby = true\n",
			want: map[string]string{"disk#4": "", "disk#5": "", "disk#1": "disk#4", "disk#2": "disk#4", "disk#3": "disk#5"},
		},
		"the pool of a zvol": {
			conf: "[disk#1]\ntype = zpool\nname = tank\n[disk#2]\ntype = zvol\nname = {disk#1.name}/a\n[disk#3]\ntype = drbd\nres = a\ndisk = disk#2\n",
			want: map[string]string{"disk#3": "", "disk#2": "disk#3", "disk#1": "disk#2"},
		},
		"a value copied from a resource builds nothing on it": {
			conf: "[disk#1]\ntype = lv\nvg = data\nname = a\nsize = 1g\n[disk#2]\ntype = lv\nvg = data\nname = b\nsize = {disk#1.size}\nstandby = true\n",
			want: map[string]string{"disk#2": ""},
		},
		"a shared resource is not started on the other nodes, nor what is below": {
			conf: standbyStack + "\n[disk#1]\nshared = true\n",
			want: map[string]string{"disk#3": "", "disk#2": "disk#3"},
		},
		"a shared resource saying yes takes what is below": {
			conf: "[disk#1]\ntype = lv\nvg = data\nname = a\n[fs#1]\ntype = xfs\ndev = disk#1\nmnt = /srv/a\nshared = true\nstandby = true\n",
			want: map[string]string{"fs#1": "", "disk#1": "fs#1"},
		},
		"nor is a volume": {
			conf: "[volume#1]\nname = v\n[fs#1]\ntype = bind\ndev = {volume#1.mnt}/a\nmnt = /srv/a\nstandby = true\n",
			want: map[string]string{"fs#1": ""},
		},
		"a scoped reference is the one of its node": {
			conf: "[disk#1]\ntype = lv\nvg = data\nname = a\n[disk#2]\ntype = lv\nvg = data\nname = b\n[disk#3]\ntype = drbd\nres = a\ndisk = disk#1\ndisk@n2 = disk#2\n",
			node: "n2",
			want: map[string]string{"disk#3": "", "disk#2": "disk#3"},
		},
		"resources naming one another end": {
			conf: "[disk#1]\ntype = lv\nvg = {disk#2.vg}\nname = a\n[disk#2]\ntype = lv\nvg = {disk#1.vg}\nname = b\nstandby = true\n",
			want: map[string]string{"disk#2": "", "disk#1": "disk#2"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			node := tc.node
			if node == "" {
				node = "n1"
			}
			assert.Equal(t, tc.want, standbyOf(t, tc.conf, node))
		})
	}
}

// The resources the actions run on are the standby ones, and say what for.
func TestTheResourcesAreStandbyForTheOnesBuiltOnThem(t *testing.T) {
	p, err := naming.ParsePath("ns1/svc/web")
	require.NoError(t, err)
	o, err := object.NewSvc(p, object.WithConfigData([]byte("[DEFAULT]\nnodes = "+hostname.Hostname()+"\n"+standbyStack)), object.WithVolatile(true))
	require.NoError(t, err)
	byRID := make(map[string]resource.Driver)
	for _, r := range o.Resources() {
		byRID[r.RID()] = r
	}
	for rid, standbyFor := range map[string]string{"disk#0": "disk#1", "disk#1": "disk#2", "disk#2": "disk#3", "disk#3": ""} {
		require.Contains(t, byRID, rid)
		assert.True(t, byRID[rid].IsStandby(), rid)
		assert.Equal(t, standbyFor, byRID[rid].StandbyFor(), rid)
	}
	assert.False(t, byRID["fs#1"].IsStandby())
}
