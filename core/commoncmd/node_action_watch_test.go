package commoncmd

import (
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/testhelper"
)

// watchRecorder serves d, and refuses the event stream of a watch, the one
// asking for a replay, after it recorded the object selector asked.
type watchRecorder struct {
	d         *testhelper.NodeActionDaemon
	mu        sync.Mutex
	selectors []string
}

func (t *watchRecorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/daemon/event") && r.URL.Query().Has("replay") && r.URL.Query().Get("replay") != "false" {
		t.mu.Lock()
		t.selectors = append(t.selectors, r.URL.Query().Get("selector"))
		t.mu.Unlock()
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"title":"GetDaemonEvents","detail":"the watch ends here","status":500}`))
		return
	}
	t.d.ServeHTTP(w, r)
}

func (t *watchRecorder) watches() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string{}, t.selectors...)
}

// A node action submitted to nodes with a watch runs the monitor on the
// objects --selector selects: the selector was dropped on the way, and the
// monitor showed all the objects. A drain and an abort passed it before
// they were rendered as tables.
func TestNodeActionWatchesTheObjectsSelected(t *testing.T) {
	for name, f := range map[string]func(OptsGlobal, OptsAsync, string) error{
		"drain":    NodeDrain,
		"abort":    NodeAbort,
		"freeze":   NodeFreeze,
		"unfreeze": NodeUnfreeze,
	} {
		t.Run(name, func(t *testing.T) {
			testhelper.Setup(t)
			rec := &watchRecorder{d: &testhelper.NodeActionDaemon{Nodes: []string{"n1", "n2", "n3"}}}
			testhelper.ServeDaemonSocket(t, rec)
			_, _, err := runNodeAction(t, func() error {
				return f(OptsGlobal{Output: "auto", ObjectSelector: "test/svc/*"}, OptsAsync{Watch: true, Time: 10 * time.Second}, "n1")
			})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "the watch ends here")
			assert.Equal(t, []string{"test/svc/*"}, rec.watches())
		})
	}
}
