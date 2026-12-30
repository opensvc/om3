package resdisksymsrdfs_test

import (
	"context"
	"slices"
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/actioncontext"
	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/resourceset"
	_ "github.com/opensvc/om3/v3/drivers/resdiskhp3par"
	_ "github.com/opensvc/om3/v3/drivers/resdiskraw"
	_ "github.com/opensvc/om3/v3/drivers/resdisksymsrdfs"
	_ "github.com/opensvc/om3/v3/drivers/resdiskxp8"
	_ "github.com/opensvc/om3/v3/drivers/resfsflag"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/capabilities"
	"github.com/opensvc/om3/v3/util/hostname"
)

// lister is the resources of an action, in the order of a stop when desc.
type lister struct {
	resourceset.ResourceLister
	desc bool
}

func (t lister) IsDesc() bool { return t.desc }

func (t lister) Resources() resource.Drivers {
	l := slices.Clone(t.ResourceLister.Resources())
	sort.Sort(l)
	return l
}

// The disks of an array are write protected until its replication is failed
// over: the resource doing it starts before the disks and the filesystems on
// them, and stops after, whatever its group, its name and its subset.
func TestTheArrayReplicationsStartBeforeTheDisks(t *testing.T) {
	testhelper.Setup(t)
	cluster.ConfigData.Set(&cluster.Config{Name: "cluster1", Nodes: []string{hostname.Hostname()}})
	require.NoError(t, capabilities.Scan(context.Background()))
	config := `[sync#1]
type = symsrdfs
symdg = dg1
symid = 1

[disk#1]
type = raw
devs = /dev/null

[disk#2]
type = symsrdfs
symdg = dg2
symid = 1
subset = b

[disk#3]
type = raw
devs = /dev/null
subset = a

[disk#4]
type = hp3par
array = a
group = g

[fs#1]
type = flag
`
	p, err := naming.ParsePath("svc1")
	require.NoError(t, err)
	o, err := object.NewSvc(p, object.WithVolatile(true), object.WithConfigData([]byte(config)))
	require.NoError(t, err)

	order := func(desc bool) []string {
		l := make([]string, 0)
		err := o.ResourceSets().Do(actioncontext.WithProps(context.Background(), actioncontext.Start), lister{ResourceLister: o, desc: desc}, "", "test", func(_ context.Context, r resource.Driver) error {
			l = append(l, r.RID())
			return nil
		})
		require.NoError(t, err)
		return l
	}
	assert.Equal(t, []string{"disk#4", "disk#2", "sync#1", "disk#1", "disk#3", "fs#1"}, order(false))
	assert.Equal(t, []string{"fs#1", "disk#3", "disk#1", "sync#1", "disk#2", "disk#4"}, order(true))
}

// The start of these drivers is a failover: started as a standby resource, at
// the boot of a passive node, one took the disks from the active node.
func TestTheArrayReplicationsDoNotFailOverAsStandby(t *testing.T) {
	testhelper.Setup(t)
	cluster.ConfigData.Set(&cluster.Config{Name: "cluster1", Nodes: []string{hostname.Hostname()}})
	require.NoError(t, capabilities.Scan(context.Background()))
	p, err := naming.ParsePath("svc1")
	require.NoError(t, err)
	o, err := object.NewSvc(p, object.WithVolatile(true), object.WithConfigData([]byte(`[DEFAULT]
nodes = *

[sync#1]
type = symsrdfs
symdg = dg1
symid = 1
standby = true

[disk#1]
type = symsrdfs
symdg = dg1
symid = 1
standby = true

[disk#2]
type = hp3par
array = a
group = g
standby = true

[disk#3]
type = xp8
group = g
instance = 1
standby = true
`)))
	require.NoError(t, err)
	l := o.Resources()
	require.Len(t, l, 4)
	for _, r := range l {
		t.Run(r.RID(), func(t *testing.T) {
			require.True(t, r.IsStandby())
			s, ok := r.(interface {
				StartStandby(context.Context) error
			})
			require.True(t, ok, "its start would run instead")
			assert.NoError(t, s.StartStandby(context.Background()))
		})
	}
}

// The keywords are read in a random order, up to the first error: the required
// devs missing left the subset read or not.
func TestAResourceWithAConfigurationErrorStaysInItsSubset(t *testing.T) {
	testhelper.Setup(t)
	cluster.ConfigData.Set(&cluster.Config{Name: "cluster1", Nodes: []string{hostname.Hostname()}})
	require.NoError(t, capabilities.Scan(context.Background()))
	p, err := naming.ParsePath("svc1")
	require.NoError(t, err)
	for range 50 {
		o, err := object.NewSvc(p, object.WithVolatile(true), object.WithConfigData([]byte("[disk#1]\ntype = raw\nsubset = a\n")))
		require.NoError(t, err)
		r := o.ResourceByID("disk#1")
		if r == nil {
			r = o.Resources()[0]
		}
		require.Error(t, r.GetConfigurationError())
		require.Equal(t, "a", r.RSubset())
	}
}

// Several device groups fail over at once in a parallel subset, and in the
// process group of the subset.
func TestTheArrayReplicationsKeepTheSettingsOfTheirSubset(t *testing.T) {
	testhelper.Setup(t)
	cluster.ConfigData.Set(&cluster.Config{Name: "cluster1", Nodes: []string{hostname.Hostname()}})
	require.NoError(t, capabilities.Scan(context.Background()))
	p, err := naming.ParsePath("svc1")
	require.NoError(t, err)
	o, err := object.NewSvc(p, object.WithVolatile(true), object.WithConfigData([]byte(`[subset#disk:g]
parallel = true
pg_cpu_shares = 512

[subset#sync:g]
parallel = true

[disk#1]
type = hp3par
array = a
group = g
subset = g

[disk#2]
type = raw
devs = /dev/null
subset = g

[disk#3]
type = xp8
group = g
instance = 1

[sync#1]
type = symsrdfs
symdg = dg1
symid = 1
subset = g
`)))
	require.NoError(t, err)
	type settings struct {
		rids     []string
		parallel bool
		pg       bool
	}
	var sets []settings
	for _, rset := range o.ResourceSets() {
		if l := rset.Resources(); len(l) > 0 {
			s := settings{parallel: rset.Parallel, pg: rset.PG != nil && rset.PG.CPUShares != ""}
			for _, r := range l {
				s.rids = append(s.rids, r.RID())
			}
			sets = append(sets, s)
		}
	}
	assert.Equal(t, []settings{
		{[]string{"disk#3"}, false, false},
		{[]string{"disk#1"}, true, true},
		{[]string{"sync#1"}, true, false},
		{[]string{"disk#2"}, true, true},
	}, sets)
}
