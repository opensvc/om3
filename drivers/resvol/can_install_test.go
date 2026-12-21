package resvol_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/hostname"
)

// The keys are installed in a volume up only, with standby resources or
// not. A volume warn, as one whose filesystem is down over its disk up, is
// not mounted: an install would write the keys in the directory under its
// mount point.
func TestTheKeysAreNotInstalledInAVolumeWarn(t *testing.T) {
	const flagBase = "/dev/shm/opensvc"
	if fi, err := os.Stat(flagBase); err != nil || !fi.IsDir() || os.Getuid() != 0 {
		t.Skip("needs root and the base directory of the flag files")
	}
	type installer interface {
		CanInstall(context.Context) (bool, error)
	}
	cases := map[string]struct {
		standby bool
		fsUp    bool
		avail   status.T
		can     bool
	}{
		"up":                          {fsUp: true, avail: status.Up, can: true},
		"standby up with up":          {standby: true, fsUp: true, avail: status.StandbyUpWithUp, can: true},
		"warn, a resource down":       {fsUp: false, avail: status.Warn, can: false},
		"standby up, the others down": {standby: true, fsUp: false, avail: status.StandbyUpWithDown, can: false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			env := testhelper.Setup(t)
			nodesInfo := fmt.Sprintf(`{%q: {"labels": {}}}`, hostname.Hostname())
			require.NoError(t, os.WriteFile(filepath.Join(env.Root, "var", "nodes_info.json"), []byte(nodesInfo), 0o644))
			cluster.ConfigData.Set(&cluster.Config{Name: "cluster1", Nodes: []string{hostname.Hostname()}})

			ns := fmt.Sprintf("t1290x%d", os.Getpid())
			vp, err := naming.ParsePath(ns + "/vol/v")
			require.NoError(t, err)
			require.NoError(t, os.MkdirAll(filepath.Dir(vp.ConfigFile()), 0o755))
			// The volume: a flag, standby or not, as the disk, a flag as
			// the filesystem, and a flag always up, so that a filesystem
			// down leaves the volume warn.
			conf := fmt.Sprintf(`[DEFAULT]
nodes = %s

[fs#1]
type = flag
standby = %t

[fs#2]
type = flag
`, hostname.Hostname(), tc.standby)
			if !tc.standby {
				conf += `
[fs#3]
type = flag
`
			}
			require.NoError(t, os.WriteFile(vp.ConfigFile(), []byte(conf), 0o644))
			flagDir := filepath.Join(flagBase, ns, "vol", "v")
			require.NoError(t, os.MkdirAll(flagDir, 0o755))
			t.Cleanup(func() { _ = os.RemoveAll(filepath.Join(flagBase, ns)) })
			up := []string{"fs#1", "fs#3"}
			if tc.fsUp {
				up = append(up, "fs#2")
			}
			for _, rid := range up {
				require.NoError(t, os.WriteFile(filepath.Join(flagDir, rid+".flag"), nil, 0o644))
			}

			vol, err := object.NewVol(vp, object.WithVolatile(true))
			require.NoError(t, err)
			st, err := vol.FreshStatus(context.Background())
			require.NoError(t, err)
			require.Equal(t, tc.avail, st.Avail, "the avail of the volume")

			p, err := naming.ParsePath(ns + "/svc/c")
			require.NoError(t, err)
			o, err := object.NewSvc(p, object.WithConfigData([]byte(fmt.Sprintf(`[DEFAULT]
nodes = %s

[volume#1]
name = v
`, hostname.Hostname()))))
			require.NoError(t, err)
			o.ConfigureResources()
			r := o.ResourceByID("volume#1")
			require.NotNil(t, r)
			can, err := r.(installer).CanInstall(context.Background())
			require.NoError(t, err)
			require.Equal(t, tc.can, can)
		})
	}
}
