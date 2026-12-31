package omcmd

import (
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/testhelper"
)

// The daemon answers the objects of a selection in any order. An enable and
// a disable skip the ones that are not services, wherever they are: the
// enable stopped at the first one, and left the services after it disabled
// with no error.
func TestObjectEnableDisableSkipTheObjectsThatAreNotServices(t *testing.T) {
	for action, run := range map[string]func(OptsGlobal) error{
		"enable":  func(o OptsGlobal) error { return (&CmdObjectEnable{OptsGlobal: o}).Run("") },
		"disable": func(o OptsGlobal) error { return (&CmdObjectDisable{OptsGlobal: o}).Run("") },
	} {
		t.Run(action, func(t *testing.T) {
			testhelper.Setup(t)
			var (
				mu   sync.Mutex
				done []string
			)
			testhelper.ServeDaemonSocket(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && r.URL.Path == "/api/object/path" {
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, `{"kind":"ObjectPathList","items":["ns1/","ns1/svc/a","ns1/cfg/c","ns1/svc/b"]}`)
					return
				}
				mu.Lock()
				defer mu.Unlock()
				done = append(done, r.Method+" "+strings.TrimPrefix(r.URL.Path, "/api/object/path/"))
				w.WriteHeader(http.StatusNoContent)
			}))
			require.NoError(t, run(OptsGlobal{OptsGlobal: commoncmd.OptsGlobal{ObjectSelector: "ns1/**"}}))
			mu.Lock()
			defer mu.Unlock()
			assert.Equal(t, []string{"POST ns1/svc/a/" + action, "POST ns1/svc/b/" + action}, done)
		})
	}
}
