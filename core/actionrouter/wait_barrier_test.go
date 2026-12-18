package actionrouter

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/client"
)

// orchestrationDaemon is a daemon answering the waits for an orchestration:
// answers gives, by node asked, the status and the body of each answer in
// turn, the last one repeated.
type orchestrationDaemon struct {
	mu      sync.Mutex
	asked   []string
	answers map[string][]orchestrationAnswer
}

type orchestrationAnswer struct {
	status int
	state  string
	errS   string
}

func (d *orchestrationDaemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// /api/node/name/<node>/daemon/orchestration/id/<id>
	_, rest, _ := strings.Cut(r.URL.Path, "/node/name/")
	nodename, rest, _ := strings.Cut(rest, "/")
	_, id, _ := strings.Cut(rest, "orchestration/id/")
	d.mu.Lock()
	d.asked = append(d.asked, nodename)
	l := d.answers[nodename]
	answer := l[0]
	if len(l) > 1 {
		d.answers[nodename] = l[1:]
	}
	d.mu.Unlock()
	if r.URL.Query().Get("wait") == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(answer.status)
	if answer.status != http.StatusOK {
		_, _ = fmt.Fprintf(w, `{"title":"x","status":%d,"detail":"x"}`, answer.status)
		return
	}
	_, _ = fmt.Fprintf(w, `{"orchestration_id":%q,"node":"n3","state":%q,"error":%q,"started_at":"2026-12-17T10:00:00Z","ended_at":"2026-12-17T10:00:05Z"}`, id, answer.state, answer.errS)
}

func (d *orchestrationDaemon) nodesAsked() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string{}, d.asked...)
}

func waitOn(t *testing.T, d *orchestrationDaemon, node string) error {
	t.Helper()
	srv := httptest.NewTLSServer(d)
	t.Cleanup(srv.Close)
	c, err := client.New(client.WithURL(srv.URL), client.WithInsecureSkipVerify(true))
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return WaitOrchestration(ctx, c, uuid.New(), node)
}

// A purge asked of n1, with no instance, is accepted by n3, which says it
// over a heartbeat before n1 sees the instance of n3 gone: the create of the
// object asked of n1 next was refused as one existing. The node the client
// talks to is asked too, after the one that accepted the orchestration.
func TestTheWaitEndsOnceTheNodeTalkedToSawTheEndToo(t *testing.T) {
	d := &orchestrationDaemon{answers: map[string][]orchestrationAnswer{
		"n3":        {{status: http.StatusOK, state: "succeeded"}},
		"localhost": {{status: http.StatusRequestTimeout}, {status: http.StatusOK, state: "succeeded"}},
	}}
	require.NoError(t, waitOn(t, d, "n3"))
	assert.Equal(t, []string{"n3", "localhost", "localhost"}, d.nodesAsked())
}

// The verdict is the one of the node that accepted the orchestration: one
// that failed there is answered so, and no other node is asked.
func TestTheVerdictIsTheOneOfTheNodeThatAccepted(t *testing.T) {
	d := &orchestrationDaemon{answers: map[string][]orchestrationAnswer{
		"n3":        {{status: http.StatusOK, state: "failed", errS: "purge failed on n3"}},
		"localhost": {{status: http.StatusOK, state: "succeeded"}},
	}}
	err := waitOn(t, d, "n3")
	require.EqualError(t, err, "orchestration failed: purge failed on n3")
	assert.Equal(t, []string{"n3"}, d.nodesAsked())
}

// An answer naming no node is of the node the client talks to: asked once.
func TestTheNodeTalkedToIsAskedOnceWhenItAccepted(t *testing.T) {
	d := &orchestrationDaemon{answers: map[string][]orchestrationAnswer{
		"localhost": {{status: http.StatusOK, state: "succeeded"}},
	}}
	require.NoError(t, waitOn(t, d, ""))
	assert.Equal(t, []string{"localhost"}, d.nodesAsked())
}

// A daemon not holding a request for an id it has not heard of answers it
// does not know it: the verdict of the node that accepted stands, as before.
func TestTheNodeTalkedToNotKnowingTheOrchestrationLeavesTheVerdict(t *testing.T) {
	d := &orchestrationDaemon{answers: map[string][]orchestrationAnswer{
		"n3":        {{status: http.StatusOK, state: "succeeded"}},
		"localhost": {{status: http.StatusGone}},
	}}
	require.NoError(t, waitOn(t, d, "n3"))
	assert.Equal(t, []string{"n3", "localhost"}, d.nodesAsked())
}

// The node talked to still holding an instance of an object purged past the
// timeout says so, and the wait does not report the purge over there.
func TestTheNodeTalkedToNotSeeingTheEndFailsTheWait(t *testing.T) {
	d := &orchestrationDaemon{answers: map[string][]orchestrationAnswer{
		"n3":        {{status: http.StatusOK, state: "succeeded"}},
		"localhost": {{status: http.StatusOK, state: "failed", errS: "instances remain on n4 after 10s"}},
	}}
	err := waitOn(t, d, "n3")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "succeeded on n3, its end not seen by the daemon asked: orchestration failed: instances remain on n4 after 10s")
}
