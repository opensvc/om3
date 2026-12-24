package icfg

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/util/hostname"

	_ "github.com/opensvc/om3/v3/drivers/resdiskdrbd"
	_ "github.com/opensvc/om3/v3/drivers/resdisklv"
	_ "github.com/opensvc/om3/v3/drivers/resfshost"
)

// The daemon starts and restarts the standby resources the actions do: the
// logical volume a drbd is built on is one, with the restart of one.
func TestTheResourcesBelowAStandbyOneAreStandby(t *testing.T) {
	p, err := naming.ParsePath("repro/svc/d")
	require.NoError(t, err)
	oc, err := object.NewConfigurer(p, object.WithVolatile(true), object.WithConfigData([]byte(`
[DEFAULT]
nodes = n1 n2

[disk#1]
type = lv
vg = data
name = a

[disk#2]
type = drbd
res = a
disk = disk#1
standby@n2 = false

[fs#1]
type = ext4
dev = disk#2
mnt = /srv/a
`)))
	require.NoError(t, err)
	m := &Manager{path: p}
	for node, want := range map[string]bool{"n1": true, "n2": false} {
		restore := hostname.Impersonate(node)
		resources := m.getResources(oc.Config())
		restore()
		for _, rid := range []string{"disk#1", "disk#2"} {
			assert.Equal(t, want, resources[rid].IsStandby, "%s on %s", rid, node)
			assert.Equal(t, want, resources[rid].Restart > 0, "%s on %s", rid, node)
		}
		assert.False(t, resources["fs#1"].IsStandby)
	}
}
