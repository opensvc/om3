package omcmd

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/testhelper"
)

// watchedDaemon is a daemon whose event stream opens and stays quiet, as
// the one a watch reads, and which records the selectors of the watches.
type watchedDaemon struct {
	mu        sync.Mutex
	selectors []string
	// end is closed to end the streams.
	end chan struct{}
}

func (d *watchedDaemon) watches() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string{}, d.selectors...)
}

func (d *watchedDaemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || !strings.HasSuffix(r.URL.Path, "/daemon/event") {
		http.Error(w, `{"title":"not found","status":404}`, http.StatusNotFound)
		return
	}
	d.mu.Lock()
	d.selectors = append(d.selectors, r.URL.Query().Get("selector"))
	d.mu.Unlock()
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
	select {
	case <-r.Context().Done():
	case <-d.end:
	}
}

func serveWatchedDaemon(t *testing.T) *watchedDaemon {
	t.Helper()
	d := &watchedDaemon{end: make(chan struct{})}
	testhelper.ServeDaemonSocket(t, d)
	return d
}

// endOf returns the error of run, ended within a moment, or fails the test:
// the streams of d are ended then, for the command still watching to return.
func endOf(t *testing.T, d *watchedDaemon, run func() error) error {
	t.Helper()
	errC := make(chan error, 1)
	go func() { errC <- run() }()
	select {
	case err := <-errC:
		return err
	case <-time.After(3 * time.Second):
		close(d.end)
		<-errC
		t.Fatal("the command watches after an action that failed, its error not said")
		return nil
	}
}

// A freeze and an unfreeze of this node that failed return their error at
// once, with a watch too: they ran the monitor all the same, and their
// error was to show once the monitor ends, which an interrupt does by
// ending the command.
func TestNodeFreezeThatFailedIsNotWatched(t *testing.T) {
	for name, tc := range map[string]struct {
		// spoil makes the frozen flag at the path one the action fails on.
		spoil func(t *testing.T, frozen string)
		run   func() error
	}{
		"freeze": {
			// A link to a file of a directory that does not exist: the
			// flag is not there, and is not created.
			spoil: func(t *testing.T, frozen string) {
				require.NoError(t, os.Symlink(filepath.Join(t.TempDir(), "none", "frozen"), frozen))
			},
			run: func() error {
				return (&CmdNodeFreeze{OptsGlobal: autoOpts(), OptsAsync: commoncmd.OptsAsync{Watch: true}}).Run()
			},
		},
		"unfreeze": {
			// A directory with a file: the flag is there, and is not
			// removed.
			spoil: func(t *testing.T, frozen string) {
				require.NoError(t, os.MkdirAll(frozen, 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(frozen, "f"), nil, 0o644))
			},
			run: func() error {
				return (&CmdNodeUnfreeze{OptsGlobal: autoOpts(), OptsAsync: commoncmd.OptsAsync{Watch: true}}).Run()
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			testhelper.Setup(t)
			d := serveWatchedDaemon(t)
			n, err := object.NewNode()
			require.NoError(t, err)
			frozen := filepath.Join(n.VarDir(), "frozen")
			tc.spoil(t, frozen)

			err = endOf(t, d, tc.run)
			require.Error(t, err)
			assert.Contains(t, err.Error(), frozen)
			assert.Empty(t, d.watches(), "the monitor was started")
		})
	}
}

// collectorWithNoAction is a collector with no action queued for the node,
// which this node is configured to feed.
func collectorWithNoAction(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"actions":[]}`)
	}))
	t.Cleanup(srv.Close)
	conf := fmt.Sprintf("[node]\nuuid = abcd\n\n[collector]\nfeeder = %s\n", srv.URL)
	require.NoError(t, os.WriteFile(rawconfig.NodeConfigFile(), []byte(conf), 0o600))
}

// With no --node, a dequeue with a watch runs the monitor after the actions,
// as a freeze does: it took the option and returned without watching.
func TestNodeDequeueWithNoNodeWatches(t *testing.T) {
	testhelper.Setup(t)
	d := serveWatchedDaemon(t)
	collectorWithNoAction(t)
	errC := make(chan error, 1)
	go func() {
		errC <- (&CmdNodeDequeue{OptsNodeGlobal: commoncmd.OptsNodeGlobal{Output: "auto"}, OptsAsync: commoncmd.OptsAsync{Watch: true}}).Run()
	}()
	assert.Eventually(t, func() bool { return len(d.watches()) == 1 }, 3*time.Second, 20*time.Millisecond, "the monitor was not started")
	close(d.end)
	select {
	case <-errC:
	case <-time.After(5 * time.Second):
		t.Fatal("the watch does not end with its event stream")
	}

	// With no watch, the dequeue returns once the actions are done.
	d2 := d.watches()
	require.NoError(t, (&CmdNodeDequeue{OptsNodeGlobal: commoncmd.OptsNodeGlobal{Output: "auto"}}).Run())
	assert.Equal(t, d2, d.watches())
}

// A local freeze with a watch runs the monitor on the objects selected.
func TestNodeFreezeWithNoNodeWatchesTheObjectsSelected(t *testing.T) {
	testhelper.Setup(t)
	d := serveWatchedDaemon(t)
	opts := autoOpts()
	opts.ObjectSelector = "test/svc/*"
	errC := make(chan error, 1)
	go func() {
		errC <- (&CmdNodeFreeze{OptsGlobal: opts, OptsAsync: commoncmd.OptsAsync{Watch: true}}).Run()
	}()
	assert.Eventually(t, func() bool { return len(d.watches()) == 1 }, 3*time.Second, 20*time.Millisecond, "the monitor was not started")
	close(d.end)
	<-errC
	assert.Equal(t, []string{"test/svc/*"}, d.watches())
}
