package commoncmd

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/testhelper"
)

// noEventStream serves d, except the event stream of the node nodename,
// which the daemon fails to open.
func noEventStream(d *testhelper.NodeActionDaemon, nodename string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/"+nodename+"/daemon/event") {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"title":"GetDaemonEvents","detail":"no event stream","status":500}`))
			return
		}
		d.ServeHTTP(w, r)
	})
}

// A wait opens the event stream of each node before it asks the action. A
// node whose stream does not open still runs the action, but nothing will
// say the end of its exec: the wait says so and waits for the other nodes
// only. It counted the exec as one to wait for, and waited for an end no
// reader would report, until --time, or for ever with --time 0.
func TestNodeFreezeDoesNotWaitForANodeWithNoEventStream(t *testing.T) {
	run := func(t *testing.T, d *testhelper.NodeActionDaemon) (time.Duration, error) {
		t.Helper()
		testhelper.Setup(t)
		testhelper.ServeDaemonSocket(t, noEventStream(d, "n2"))
		errC := make(chan error, 1)
		began := time.Now()
		go func() {
			_, _, err := runNodeAction(t, func() error {
				// A zero time is a wait with no end.
				return NodeFreeze(OptsGlobal{Output: "auto"}, OptsAsync{Wait: true}, "n1,n2")
			})
			errC <- err
		}()
		select {
		case err := <-errC:
			return time.Since(began), err
		case <-time.After(5 * time.Second):
			t.Fatal("the command still waits for the end of an exec it does not watch")
			return 0, nil
		}
	}

	t.Run("the node runs the action", func(t *testing.T) {
		d := &testhelper.NodeActionDaemon{Nodes: []string{"n1", "n2", "n3"}, ExecDuration: 400 * time.Millisecond}
		elapsed, err := run(t, d)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "n2")
		assert.Contains(t, err.Error(), "no event stream")
		assert.ElementsMatch(t, []string{"POST n1/freeze", "POST n2/freeze"}, d.Requests(), "n2 is asked all the same")
		assert.GreaterOrEqual(t, elapsed, d.ExecDuration, "the end of the exec of n1 is still waited for")
	})

	t.Run("the node refuses the action too", func(t *testing.T) {
		d := &testhelper.NodeActionDaemon{
			Nodes:        []string{"n1", "n2", "n3"},
			ExecDuration: 400 * time.Millisecond,
			Refuse:       map[string]testhelper.NodeActionProblem{"n2": refusal},
		}
		elapsed, err := run(t, d)
		require.Error(t, err)
		assert.GreaterOrEqual(t, elapsed, d.ExecDuration, "the end of the exec of n1 is still waited for")
	})
}
