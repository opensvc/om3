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

[disk#2]
type = symsrdfs
symdg = dg2
symid = 1
subset = b

[disk#3]
type = raw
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
