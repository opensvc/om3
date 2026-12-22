package resvol_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/hostname"

	_ "github.com/opensvc/om3/v3/drivers/resfsdir"
	_ "github.com/opensvc/om3/v3/drivers/resfsflag"
	_ "github.com/opensvc/om3/v3/drivers/resvol"
)

// The keys installed in a volume are checked on a volume whose standby
// resources are up with the others, as a volume of a drbd pool mounted: the
// root of the volume not having the mode set is a warning, as on a volume
// with no standby resource. They used not to be: the avail of such a volume,
// evaluated in the process, is standby up with up, which was not counted as
// up.
func TestTheInstalledKeysAreCheckedOnAVolumeWithStandbyResources(t *testing.T) {
	const flagBase = "/dev/shm/opensvc"
	if fi, err := os.Stat(flagBase); err != nil || !fi.IsDir() || os.Getuid() != 0 {
		t.Skip("needs root and the base directory of the flag files")
	}
	for name, standby := range map[string]bool{"with a standby resource": true, "with no standby resource": false} {
		t.Run(name, func(t *testing.T) {
			env := testhelper.Setup(t)
			nodesInfo := fmt.Sprintf(`{%q: {"labels": {}}}`, hostname.Hostname())
			require.NoError(t, os.WriteFile(filepath.Join(env.Root, "var", "nodes_info.json"), []byte(nodesInfo), 0o644))
			cluster.ConfigData.Set(&cluster.Config{Name: "cluster1", Nodes: []string{hostname.Hostname()}})

			ns := fmt.Sprintf("t363x%d", os.Getpid())
			head := filepath.Join(t.TempDir(), "head")
			require.NoError(t, os.Mkdir(head, 0o700))
			require.NoError(t, os.Chmod(head, 0o700))

			// The volume: a flag, standby or not, as the drbd device, a
			// flag up as the filesystem, and the directory its head is.
			vp, err := naming.ParsePath(ns + "/vol/v")
			require.NoError(t, err)
			require.NoError(t, os.MkdirAll(filepath.Dir(vp.ConfigFile()), 0o755))
			require.NoError(t, os.WriteFile(vp.ConfigFile(), []byte(fmt.Sprintf(`[DEFAULT]
nodes = %s

[fs#1]
type = flag
standby = %t

[fs#2]
type = flag

[fs#3]
type = directory
path = %s
`, hostname.Hostname(), standby, head)), 0o644))
			flagDir := filepath.Join(flagBase, ns, "vol", "v")
			require.NoError(t, os.MkdirAll(flagDir, 0o755))
			t.Cleanup(func() { _ = os.RemoveAll(filepath.Join(flagBase, ns)) })
			for _, rid := range []string{"fs#1", "fs#2"} {
				require.NoError(t, os.WriteFile(filepath.Join(flagDir, rid+".flag"), nil, 0o644))
			}

			p, err := naming.ParsePath(ns + "/svc/c")
			require.NoError(t, err)
			o, err := object.NewSvc(p, object.WithConfigData([]byte(fmt.Sprintf(`[DEFAULT]
nodes = %s

[volume#1]
name = v
perm = 755
`, hostname.Hostname()))))
			require.NoError(t, err)
			o.ConfigureResources()
			r := o.ResourceByID("volume#1")
			require.NotNil(t, r)
			require.NoError(t, os.MkdirAll(r.VarDir(), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(r.VarDir(), "flag"), nil, 0o644))

			st := r.Status(context.Background())
			require.Equal(t, "up", st.String())
			if standby {
				require.Equal(t, status.StandbyUpWithUp, st, "the avail of the volume, evaluated in the process")
			}
			var warned bool
			for _, e := range r.StatusLog().Entries() {
				if strings.Contains(e.String(), "permissions are") {
					warned = true
				}
			}
			require.True(t, warned, "the mode of the root of the volume is checked: %v", r.StatusLog().Entries())
		})
	}
}
