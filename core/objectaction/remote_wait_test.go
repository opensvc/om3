package objectaction

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/testhelper"
)

// An action submitted to the nodes with a wait opens the event stream of
// each node before it asks the action. An instance whose stream does not
// open is still asked the action, but nothing will say the end of its exec:
// the wait says so and waits for the other instances only. It counted the
// exec as one to wait for, and waited until --time, or for ever with
// --time 0.
func TestARemoteActionDoesNotWaitForAnInstanceWithNoEventStream(t *testing.T) {
	testhelper.Setup(t)
	execDuration := 400 * time.Millisecond
	testhelper.ServeDaemonSocket(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/object":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"kind":"ObjectList","items":[{"kind":"ObjectItem","meta":{"object":"test/svc/web"},"data":{"instances":{"n1":{},"n2":{}},"scope":["n1","n2"]}}]}`))
		case r.URL.Path == "/api/node/info":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"n1":{"env":"TST","labels":{}},"n2":{"env":"TST","labels":{}}}`))
		case strings.HasSuffix(r.URL.Path, "/n2/daemon/event"):
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"title":"GetDaemonEvents","detail":"no event stream","status":500}`))
		case strings.HasSuffix(r.URL.Path, "/n1/daemon/event"):
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			time.Sleep(execDuration)
			_, _ = fmt.Fprintf(w, "event: ExecSuccess\nid: 1\ndata: {\"node\":\"n1\",\"path\":\"test/svc/web\"}\n\n")
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			<-r.Context().Done()
		default:
			http.Error(w, `{"title":"not found","status":404}`, http.StatusNotFound)
		}
	}))

	asked := make(chan string, 2)
	errC := make(chan error, 1)
	began := time.Now()
	go func() {
		_, err := New(
			WithObjectSelector("test/svc/web"),
			WithRemoteNodes("n1,n2"),
			WithOutput("json"),
			WithAsyncWait(true),
			// A zero time is a wait with no end.
			WithAsyncTime(0),
			WithRemoteFunc(func(_ context.Context, _ naming.Path, nodename string) (any, error) {
				asked <- nodename
				return nil, nil
			}),
		).DoRemote()
		errC <- err
	}()
	select {
	case err := <-errC:
		require.Error(t, err)
		assert.Contains(t, err.Error(), "can not wait for the end of the action on object test/svc/web on node n2")
		assert.Contains(t, err.Error(), "no event stream")
		assert.Len(t, asked, 2, "n2 is asked all the same")
		assert.GreaterOrEqual(t, time.Since(began), execDuration, "the end of the exec of n1 is still waited for")
	case <-time.After(5 * time.Second):
		t.Fatal("the command still waits for the end of an exec it does not watch")
	}
}
