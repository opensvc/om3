package object

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/oc3path"
)

// feedServer is a feeder accepting every request but the ones refuse says,
// told the count of the requests of this path so far. It returns the bodies
// received, by path.
func feedServer(t *testing.T, refuse func(w http.ResponseWriter, path string, n int) bool) (string, func(path string) []string) {
	t.Helper()
	var mu sync.Mutex
	bodies := make(map[string][]string)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies[r.URL.Path] = append(bodies[r.URL.Path], string(b))
		n := len(bodies[r.URL.Path])
		mu.Unlock()
		if refuse(w, r.URL.Path, n) {
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, func(path string) []string {
		mu.Lock()
		defer mu.Unlock()
		return bodies[path]
	}
}

// refuseFor answers the 409 of oc3, with a Retry-After header when not empty.
func refuseFor(w http.ResponseWriter, retryAfter string) bool {
	if retryAfter != "" {
		w.Header().Set("Retry-After", retryAfter)
	}
	w.WriteHeader(http.StatusConflict)
	_, _ = io.WriteString(w, `{"text":"refused"}`)
	return true
}

func setupFeedNode(t *testing.T, url string, retryMax time.Duration) *Node {
	t.Helper()
	former := feedRetryMax
	feedRetryMax = retryMax
	t.Cleanup(func() { feedRetryMax = former })
	return setupRegisterNode(t, "[collector]\nfeeder = "+url+"\n", "[node]\nuuid = uuid1\n")
}

// A request the collector asks to send later is sent again, with its body.
func TestPostFeedRetriesWhenAsked(t *testing.T) {
	url, bodies := feedServer(t, func(w http.ResponseWriter, _ string, n int) bool {
		return n == 1 && refuseFor(w, "1")
	})
	n := setupFeedNode(t, url, 10*time.Second)
	oc3, err := n.CollectorFeeder()
	require.NoError(t, err)
	require.NoError(t, n.postFeed(oc3, feedRequest{path: oc3path.FeedNodeDisk, body: []byte("{}")}))
	assert.Equal(t, []string{"{}", "{}"}, bodies(oc3path.FeedNodeDisk))
}

// The other refusals, and the requests to send once, are not sent again. The
// error carries the reason of the collector.
func TestPostFeedDoesNotRetry(t *testing.T) {
	for name, tc := range map[string]struct {
		retryAfter string
		once       bool
		notYet     bool
	}{
		"not asked":            {},
		"asked, sent once":     {retryAfter: "1", once: true},
		"asked past the limit": {retryAfter: "3600", notYet: true},
	} {
		t.Run(name, func(t *testing.T) {
			url, bodies := feedServer(t, func(w http.ResponseWriter, _ string, _ int) bool {
				return refuseFor(w, tc.retryAfter)
			})
			n := setupFeedNode(t, url, 10*time.Second)
			oc3, err := n.CollectorFeeder()
			require.NoError(t, err)
			err = n.postFeed(oc3, feedRequest{path: oc3path.FeedNodeDisk, body: []byte("{}"), once: tc.once})
			require.ErrorContains(t, err, `wanted 202 got 409: {"text":"refused"}`)
			if tc.notYet {
				assert.ErrorIs(t, err, errFeedNotYet)
			} else {
				assert.NotErrorIs(t, err, errFeedNotYet)
			}
			assert.Len(t, bodies(oc3path.FeedNodeDisk), 1)
		})
	}
}

// A request with its own limit does not blame collector.timeout past it.
func TestPostFeedOwnTimeout(t *testing.T) {
	done := make(chan struct{})
	url, _ := feedServer(t, func(http.ResponseWriter, string, int) bool {
		<-done
		return false
	})
	t.Cleanup(func() { close(done) })
	n := setupFeedNode(t, url, time.Second)
	oc3, err := n.CollectorFeeder()
	require.NoError(t, err)
	err = n.postFeed(oc3, feedRequest{path: oc3path.FeedNodeSysreport, body: []byte("{}"), timeout: 100 * time.Millisecond})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.NotContains(t, err.Error(), "collector.timeout")
}

func TestRetryAfter(t *testing.T) {
	for _, tc := range []struct {
		code int
		s    string
		want time.Duration
	}{
		{http.StatusConflict, "", 0},
		{http.StatusConflict, "7", 7 * time.Second},
		{http.StatusServiceUnavailable, "7", 7 * time.Second},
		{http.StatusOK, "7", 0},
		{http.StatusConflict, "0", feedRetryDefault},
		{http.StatusConflict, "-1", feedRetryDefault},
		{http.StatusConflict, "99999999999999999999", feedRetryDefault},
		{http.StatusConflict, "Mon, 28 Dec 2026 17:00:00 GMT", feedRetryDefault},
	} {
		resp := &http.Response{StatusCode: tc.code, Header: http.Header{"Retry-After": {tc.s}}}
		assert.Equal(t, tc.want, retryAfter(resp), "%d %q", tc.code, tc.s)
	}
}

// The registration of a node succeeds when the collector does not accept its
// disks yet, the checks then not sent, and fails on another refusal.
func TestPushRegisteredDisksNotYet(t *testing.T) {
	for name, tc := range map[string]struct {
		retryAfter string
		wantErr    bool
	}{
		"not yet": {retryAfter: "1"},
		"refused": {wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			url, bodies := feedServer(t, func(w http.ResponseWriter, path string, _ int) bool {
				return (path == oc3path.FeedNodeDisk || path == oc3path.FeedNodeChecks) && refuseFor(w, tc.retryAfter)
			})
			n := setupFeedNode(t, url, 1500*time.Millisecond)
			err := n.PushRegistered(context.Background())
			if tc.wantErr {
				assert.ErrorContains(t, err, "push disk: ")
			} else {
				assert.NoError(t, err)
				assert.Len(t, bodies(oc3path.FeedNodeDisk), 2)
			}
			assert.Empty(t, bodies(oc3path.FeedNodeChecks))
		})
	}
}
