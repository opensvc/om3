package object

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/hostname"

	_ "github.com/opensvc/om3/v3/drivers/resfsflag"
)

// The shutdown the node monitor runs for a drain is announced to the
// instance monitor, which ran none of it: not told, it keeps the instance
// expected started, and restarts its resources one by one once the node is
// thawed. The actions the instance monitor runs itself stay silent.
func TestTheDrainShutdownIsAnnounced(t *testing.T) {
	for _, c := range []struct {
		name     string
		environ  map[string]string
		announce int32
	}{
		{"a user", nil, 1},
		{"the instance monitor", map[string]string{"OSVC_ACTION_ORIGIN": "daemon/monitor"}, 0},
		{"the drain of the node monitor", map[string]string{"OSVC_ACTION_ORIGIN": "daemon/monitor", "OSVC_ANNOUNCE_PROGRESS": "1"}, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			env := testhelper.Setup(t)
			nodesInfo := fmt.Sprintf(`{%q: {"labels": {}}}`, hostname.Hostname())
			require.NoError(t, os.WriteFile(filepath.Join(env.Root, "var", "nodes_info.json"), []byte(nodesInfo), 0o644))
			cluster.ConfigData.Set(&cluster.Config{Name: "cluster1", Nodes: []string{hostname.Hostname()}})
			for k, v := range c.environ {
				t.Setenv(k, v)
			}
			var posts atomic.Int32
			testhelper.ServeDaemonSocket(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/test/svc/announce/progress") {
					posts.Add(1)
				}
				w.WriteHeader(http.StatusOK)
			}))
			p, err := naming.ParsePath("test/svc/announce")
			require.NoError(t, err)
			o, err := NewSvc(p, WithConfigData([]byte(fmt.Sprintf("[DEFAULT]\nnodes = %s\n\n[fs#1]\ntype = flag\n", hostname.Hostname()))))
			require.NoError(t, err)
			require.NoError(t, o.announceProgress(context.Background(), "shutting"))
			require.Equal(t, c.announce, posts.Load())
		})
	}
}
