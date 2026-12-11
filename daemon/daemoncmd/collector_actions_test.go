package daemoncmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/key"
)

// A new installation has the empty directories the daemon makes, an
// earlier agent left files.
func TestHasEarlierAgentFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "node")
	found, err := hasEarlierAgentFiles(dir)
	require.NoError(t, err)
	assert.False(t, found, "no directory")

	require.NoError(t, os.MkdirAll(filepath.Join(dir, "collector", "config_sent"), 0700))
	found, err = hasEarlierAgentFiles(dir)
	require.NoError(t, err)
	assert.False(t, found, "empty directories")

	require.NoError(t, os.MkdirAll(filepath.Join(dir, "scheduler"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "scheduler", "pushasset"), nil, 0600))
	found, err = hasEarlierAgentFiles(dir)
	require.NoError(t, err)
	assert.True(t, found, "a file of an earlier agent")
}

// The decision is made once: collector.actions = true is set in the cluster
// configuration of a node an earlier agent ran on with a collector, and the
// decision file is written once committed.
func TestDecideCollectorActions(t *testing.T) {
	actions := key.New("collector", "actions")
	for _, c := range []struct {
		name         string
		cluster      string
		earlierAgent bool
		set          bool
		decision     string
	}{
		{"upgrade with a collector", "[collector]\nurl = https://c\n", true, true, "kept: "},
		{"new installation with a collector", "[collector]\nurl = https://c\n", false, false, "default: a new installation"},
		{"upgrade without collector", "[cluster]\nname = c1\n", true, false, "default: "},
		{"upgrade with actions set", "[collector]\nurl = https://c\nactions = false\n", true, false, "default: "},
	} {
		t.Run(c.name, func(t *testing.T) {
			env := testhelper.Setup(t)
			require.NoError(t, os.WriteFile(filepath.Join(env.Root, "etc", "cluster.conf"), []byte(c.cluster), 0600))
			ccfg, err := object.NewCluster(object.WithVolatile(false))
			require.NoError(t, err)
			value := ccfg.Config().Get(actions)

			decision, err := decideCollectorActions(ccfg, c.earlierAgent)
			require.NoError(t, err)
			assert.Contains(t, decision, c.decision)
			if c.set {
				assert.Equal(t, "true", ccfg.Config().Get(actions))
			} else {
				assert.Equal(t, value, ccfg.Config().Get(actions))
			}

			require.NoError(t, writeCollectorActionsDecision(decision))
			b, err := os.ReadFile(rawconfig.CollectorActionsDecidedFile())
			require.NoError(t, err)
			assert.Contains(t, string(b), decision)

			again, err := decideCollectorActions(ccfg, c.earlierAgent)
			require.NoError(t, err)
			assert.Empty(t, again, "decided once")
		})
	}
}
