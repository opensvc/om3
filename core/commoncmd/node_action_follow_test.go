package commoncmd

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/testhelper"
)

// hungLogs serves d, except the log streams, whose requests it holds
// without an answer, as a daemon that hangs does.
func hungLogs(d *testhelper.NodeActionDaemon) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/log") {
			<-r.Context().Done()
			return
		}
		d.ServeHTTP(w, r)
	})
}

// The nodes a drain and a freeze are submitted to are selected within --time
// too: a daemon not answering the request held the command for ever.
func TestNodeActionSelectionIsBoundedByTime(t *testing.T) {
	for name, f := range map[string]func(OptsGlobal, OptsAsync, string) error{
		"drain":  NodeDrain,
		"freeze": NodeFreeze,
	} {
		t.Run(name, func(t *testing.T) {
			testhelper.Setup(t)
			d := &testhelper.NodeActionDaemon{Nodes: []string{"n1", "n2", "n3"}}
			testhelper.ServeDaemonSocket(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/node/info" {
					<-r.Context().Done()
					return
				}
				d.ServeHTTP(w, r)
			}))
			errC := make(chan error, 1)
			go func() { errC <- f(OptsGlobal{Output: "auto"}, OptsAsync{Time: time.Second}, "n*") }()
			select {
			case err := <-errC:
				require.ErrorIs(t, err, context.DeadlineExceeded)
				assert.Empty(t, d.Requests(), "no node is asked the action")
			case <-time.After(8 * time.Second):
				t.Fatal("the command still waits for the selection of the nodes, past its --time")
			}
		})
	}
}

// A follow opens the log streams of the action with the context the action
// is waited with: a node that does not answer the request holds the command
// until --time, where it held it for ever, the request made with no context
// by a client with no timeout.
func TestNodeActionFollowIsBoundedByTime(t *testing.T) {
	for name, f := range map[string]func(OptsGlobal, OptsAsync, string) error{
		"drain":  NodeDrain,
		"freeze": NodeFreeze,
	} {
		t.Run(name, func(t *testing.T) {
			testhelper.Setup(t)
			testhelper.ServeDaemonSocket(t, hungLogs(&testhelper.NodeActionDaemon{Nodes: []string{"n1", "n2", "n3"}}))
			type result struct {
				stderr string
				err    error
			}
			resultC := make(chan result, 1)
			go func() {
				_, stderr, err := runNodeAction(t, func() error {
					return f(OptsGlobal{Output: "auto"}, OptsAsync{Follow: true, Time: time.Second}, "n1")
				})
				resultC <- result{stderr: stderr, err: err}
			}()
			select {
			case r := <-resultC:
				// The drain is accepted, then not waited for past --time.
				// The freeze is not asked: its logs open first.
				require.Error(t, r.err)
				assert.Contains(t, r.stderr, "stream the logs matching")
			case <-time.After(8 * time.Second):
				t.Fatal("the command still waits for a log stream to open, past its --time")
			}
		})
	}
}

// A follow whose log streams do not open says so on the standard error,
// and still waits for the action and returns its result: the logs are what
// the command shows of the action, not the action.
func TestNodeDrainFollowWithNoLogStreamReturnsTheResultOfTheDrain(t *testing.T) {
	testhelper.Setup(t)
	d := &testhelper.NodeActionDaemon{Nodes: []string{"n1", "n2", "n3"}}
	testhelper.ServeDaemonSocket(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/log") {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"title":"GetNodeLogs","detail":"no journal","status":500}`))
			return
		}
		d.ServeHTTP(w, r)
	}))
	_, stderr, err := runNodeAction(t, func() error {
		return NodeDrain(OptsGlobal{Output: "auto"}, OptsAsync{Follow: true, Time: 10 * time.Second}, "n1")
	})
	require.NoError(t, err)
	assert.Contains(t, stderr, "n1: stream the logs matching")
	assert.Contains(t, stderr, "no journal")
	assert.Contains(t, stderr, "no stream of the logs matching")

	d.OrchestrationError = map[string]string{"n1": "an instance failed to shut down"}
	_, _, err = runNodeAction(t, func() error {
		return NodeDrain(OptsGlobal{Output: "auto"}, OptsAsync{Follow: true, Time: 10 * time.Second}, "n1")
	})
	require.EqualError(t, err, "n1: orchestration failed: an instance failed to shut down")
}
