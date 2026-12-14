package instance

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// Two configurations of the same file differ when their drp nodes do: a
// label or the nodes of the cluster select them, while the file stays the
// same.
func TestConfigEqualComparesTheDRPNodes(t *testing.T) {
	config := func(drpnodes ...string) *Config {
		return &Config{Checksum: "c1", Scope: []string{"n1"}, ActorConfig: &ActorConfig{DRPNodes: drpnodes}}
	}
	assert.True(t, ConfigEqual(config("n3", "n4"), config("n3", "n4")))
	assert.False(t, ConfigEqual(config("n3"), config("n3", "n4")), "a node joined the drp nodes")
	assert.False(t, ConfigEqual(config("n3", "n4"), config("n4", "n3")), "the first drp node changed")
	assert.True(t, ConfigEqual(config(), config([]string{}...)), "no drp nodes")
}
