package commoncmd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/daemon/api"
)

// The nodes left frozen once the upgrade is over are said, in the order of
// the nodes waited for.
func TestTheNodesLeftFrozenAreSaid(t *testing.T) {
	item := func(n string, frozenAt time.Time) api.NodeItem {
		return api.NodeItem{Meta: api.NodeMeta{Node: n}, Data: api.Node{Status: &api.NodeStatus{FrozenAt: frozenAt}}}
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(api.NodeList{Kind: "NodeList", Items: api.NodeItems{
			item("node1", time.Now()), item("node2", time.Time{}), item("node3", time.Now()),
		}})
	}))
	t.Cleanup(srv.Close)
	c, err := client.New(client.WithURL(srv.URL), client.WithInsecureSkipVerify(true))
	require.NoError(t, err)

	frozen := frozenNodes(context.Background(), c, []string{"node3", "node2", "node1"})
	assert.Equal(t, []string{"node3", "node1"}, frozen)
	assert.Contains(t, frozenNodesWarning(frozen), "the nodes node3, node1 are frozen")
	assert.Contains(t, frozenNodesWarning(frozen), "om cluster thaw")
}
