package commoncmd

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/testhelper"
)

// A node action with a watch that every node refused starts no monitor:
// there is nothing to watch the effects of, and the refusals, returned as
// the error of the command, were shown only when the monitor ended, which
// an interrupt never reaches. An action one node took is watched.
func TestNodeActionRefusedByEveryNodeIsNotWatched(t *testing.T) {
	for name, f := range map[string]func(OptsGlobal, OptsAsync, string) error{
		"drain":    NodeDrain,
		"abort":    NodeAbort,
		"freeze":   NodeFreeze,
		"unfreeze": NodeUnfreeze,
		"dequeue":  NodeDequeue,
	} {
		for _, follow := range []bool{false, true} {
			sub := name
			if follow {
				sub += " with a follow"
			}
			a := OptsAsync{Watch: true, Follow: follow, Time: 10 * time.Second}
			t.Run(sub+" refused by every node", func(t *testing.T) {
				testhelper.Setup(t)
				d := &testhelper.NodeActionDaemon{Nodes: []string{"n1", "n2", "n3"}}
				d.Refuse = map[string]testhelper.NodeActionProblem{"n1": refusal, "n2": refusal, "n3": refusal}
				rec := &watchRecorder{d: d}
				testhelper.ServeDaemonSocket(t, rec)
				stdout, stderr, err := runNodeAction(t, func() error {
					return f(OptsGlobal{Output: "auto", ObjectSelector: "test/svc/*"}, a, "n1,n2,n3")
				})
				require.Error(t, err)
				assert.Empty(t, rec.watches(), "a monitor was started")
				assert.NotContains(t, err.Error(), "the watch ends here")
				assert.Contains(t, stdout+stderr+err.Error(), "the node can not do that")
			})
			t.Run(sub+" refused by a node", func(t *testing.T) {
				testhelper.Setup(t)
				d := &testhelper.NodeActionDaemon{Nodes: []string{"n1", "n2", "n3"}}
				d.Refuse = map[string]testhelper.NodeActionProblem{"n2": refusal}
				rec := &watchRecorder{d: d}
				testhelper.ServeDaemonSocket(t, rec)
				stdout, stderr, err := runNodeAction(t, func() error {
					return f(OptsGlobal{Output: "auto", ObjectSelector: "test/svc/*"}, a, "n1,n2,n3")
				})
				require.Error(t, err)
				assert.Equal(t, []string{"test/svc/*"}, rec.watches(), "no monitor was started")
				assert.Contains(t, stdout+stderr+err.Error(), "the node can not do that")
			})
		}
	}
}
