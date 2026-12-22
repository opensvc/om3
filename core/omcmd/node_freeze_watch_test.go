package omcmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/testhelper"
)

// With the daemon down, a freeze with a watch freezes this node and says
// the daemon is not reached, as its error: there is no event stream to
// watch. The monitor was given the reader that did not open, and the
// command ended on a nil pointer dereference most of the times.
func TestNodeFreezeWatchWithTheDaemonDown(t *testing.T) {
	testhelper.Setup(t)
	n, err := object.NewNode()
	require.NoError(t, err)
	err = (&CmdNodeFreeze{OptsGlobal: autoOpts(), OptsAsync: commoncmd.OptsAsync{Watch: true}}).Run()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "http.sock: connect: no such file or directory")
	assert.NotContains(t, err.Error(), "event reader", "the monitor was started with no reader")
	assert.False(t, n.Frozen().IsZero(), "the node is not frozen")
}
