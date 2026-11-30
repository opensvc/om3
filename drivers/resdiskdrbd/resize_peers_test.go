package resdiskdrbd

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A resize counts the bitmaps of the max-peers the metadata was made with,
// which the configuration of the resource says, or the one of the keywords
// when larger: a node gone since, or max_peers lowered, leaves the bitmaps
// of the metadata as they were made.
func TestAResizeCountsTheMaxPeersOfTheMetadata(t *testing.T) {
	r := &T{Nodes: []string{"n1", "n2"}}
	assert.Equal(t, 3, r.maxPeers(), "the keywords")
	assert.Equal(t, int64(3), r.resizePeers(nil), "no configuration")
	assert.Equal(t, int64(5), r.resizePeers([]byte("# max-peers 5\nresource r1 {\n}\n")), "a node gone since")
	assert.Equal(t, int64(3), r.resizePeers([]byte("# max-peers 2\nresource r1 {\n}\n")), "a node added since")
	assert.Equal(t, 5, r.mdMaxPeers([]byte("# max-peers 5\n")), "the metadata made")
	assert.Equal(t, 3, r.mdMaxPeers(nil))
}
