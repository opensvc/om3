package object

import (
	"context"
	"errors"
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

// A resource whose configuration is in error is undef and adds nothing to
// the status of its group, as to the avail status, but its group is said,
// as the group of a disabled resource is: the instance has resources of it.
func TestTheGroupOfAResourceInConfigurationErrorIsSaid(t *testing.T) {
	testhelper.Setup(t)
	clusterConfig := cluster.Config{Name: "cluster1"}
	clusterConfig.SetSecret("9ceab2da-a126-4187-83f2-4900da8a6825")
	cluster.ConfigData.Set(&clusterConfig)
	for name, tc := range map[string]struct {
		config string
		want   map[string]status.T
		avail  status.T
	}{
		"alone in its group, the group is n/a": {
			config: "[fs#1]\ntype = flag\nrestart = abc\n",
			want:   map[string]status.T{"fs": status.NotApplicable},
			avail:  status.NotApplicable,
		},
		"with another resource, the group is the status of the other": {
			config: "[fs#1]\ntype = flag\nrestart = abc\n\n[fs#2]\ntype = flag\n",
			want:   map[string]status.T{"fs": status.Down},
			avail:  status.Down,
		},
	} {
		t.Run(name, func(t *testing.T) {
			p, err := naming.ParsePath("test/svc/cfgerr")
			require.NoError(t, err)
			o, err := New(p, WithConfigData([]byte(tc.config)), WithVolatile(true))
			require.NoError(t, err)
			a := o.(*svc)
			ctx := actioncontext.WithProps(context.Background(), actioncontext.Status)
			ctx, stop := statusbus.WithContext(ctx, p)
			defer stop()
			var data instance.Status
			require.NoError(t, errors.Join(a.resourceStatusEval(ctx, &data, false)), "the evaluation fails or reaches a deadline")
			require.Contains(t, data.Resources, "fs#1")
			assert.Equal(t, status.Undef, data.Resources["fs#1"].Status)
			assert.NotEmpty(t, data.Resources["fs#1"].Log, "the configuration error is in the resource log")
			assert.Equal(t, tc.want, data.StatusGroup)
			assert.Equal(t, tc.avail, data.Avail)
			// The monitored-only pass says the same groups.
			require.NoError(t, errors.Join(a.resourceStatusEval(ctx, &data, true)), "the evaluation fails or reaches a deadline")
			assert.Equal(t, tc.want, data.StatusGroup)
		})
	}
}
