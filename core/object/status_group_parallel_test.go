package object

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/actioncontext"
	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/core/statusbus"
	"github.com/opensvc/om3/v3/testhelper"

	_ "github.com/opensvc/om3/v3/drivers/resfsflag"
)

// The resources of a parallel subset are evaluated concurrently, and their
// status is added to the status of their group one at a time: every group
// is said, with the status of all its resources.
func TestTheStatusOfAGroupIsAddedOneResourceAtATimeInAParallelSubset(t *testing.T) {
	testhelper.Setup(t)
	clusterConfig := cluster.Config{Name: "cluster1"}
	clusterConfig.SetSecret("9ceab2da-a126-4187-83f2-4900da8a6825")
	cluster.ConfigData.Set(&clusterConfig)
	const n = 16
	var b strings.Builder
	b.WriteString("[subset#fs:g1]\nparallel = true\n\n[subset#disk:g1]\nparallel = true\n\n")
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "[fs#%d]\ntype = flag\nsubset = g1\n\n", i)
	}
	p, err := naming.ParsePath("test/svc/parallel")
	require.NoError(t, err)
	o, err := New(p, WithConfigData([]byte(b.String())), WithVolatile(true))
	require.NoError(t, err)
	a := o.(*svc)
	a.ConfigureResources()
	sets := a.ResourceSets()
	var parallel bool
	for _, rset := range sets {
		if rset.Parallel && len(rset.Resources()) == n {
			parallel = true
		}
	}
	require.True(t, parallel, "the fs resources are in a parallel resource set")
	ctx := actioncontext.WithProps(context.Background(), actioncontext.Status)
	ctx, stop := statusbus.WithContext(ctx, p)
	defer stop()
	for i := 0; i < 5; i++ {
		var data instance.Status
		require.NoError(t, errors.Join(a.resourceStatusEval(ctx, &data, false)), "the evaluation fails or reaches a deadline")
		assert.Len(t, data.Resources, n)
		assert.Equal(t, map[string]status.T{"fs": status.Down}, data.StatusGroup)
		assert.Equal(t, status.Down, data.Avail)
		// The monitored-only pass reads the resources of the previous one.
		require.NoError(t, errors.Join(a.resourceStatusEval(ctx, &data, true)), "the evaluation fails or reaches a deadline")
		assert.Equal(t, map[string]status.T{"fs": status.Down}, data.StatusGroup)
	}
}
