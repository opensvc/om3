package omcmd

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/hostname"
)

// refusingCluster is a cluster of n1, n2 and n3 whose n1 refuses the node
// actions at once, while n2 and n3 take a moment to accept them.
func refusingCluster(t *testing.T) *testhelper.NodeActionDaemon {
	t.Helper()
	testhelper.Setup(t)
	d := &testhelper.NodeActionDaemon{
		Nodes: []string{"n1", "n2", "n3"},
		Refuse: map[string]testhelper.NodeActionProblem{
			"n1": {Status: http.StatusInternalServerError, Title: "PostPeerAction", Detail: "the node can not do that"},
		},
		Delay: map[string]time.Duration{"n2": 200 * time.Millisecond, "n3": 300 * time.Millisecond},
	}
	testhelper.ServeDaemonSocket(t, d)
	return d
}

func autoOpts() OptsGlobal {
	return OptsGlobal{OptsGlobal: commoncmd.OptsGlobal{Output: "auto"}}
}

// A node refusing the action sent its error, then a second result, to the
// loop collecting a result per node: the loop counted that node twice,
// ended before the last node answered, and the command returned without the
// result of that node. Every node selected has its result printed, and the
// command fails.
func TestNodeActionOfSeveralNodesLosesNoResult(t *testing.T) {
	for name, run := range map[string]func() error{
		"freeze":   func() error { return (&CmdNodeFreeze{OptsGlobal: autoOpts(), NodeSelector: "*"}).Run() },
		"unfreeze": func() error { return (&CmdNodeUnfreeze{OptsGlobal: autoOpts(), NodeSelector: "*"}).Run() },
		"clear":    func() error { return (&CmdNodeClear{OptsGlobal: autoOpts(), NodeSelector: "*"}).Run() },
		"dequeue": func() error {
			return (&CmdNodeDequeue{OptsNodeGlobal: commoncmd.OptsNodeGlobal{Output: "auto", NodeSelector: "*"}}).Run()
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := refusingCluster(t)
			var err error
			out := captureStdout(t, func() { err = run() })
			require.Error(t, err)
			assert.Regexp(t, `(?m)^(node )?n2\b`, out, "the result of n2 is lost")
			assert.Regexp(t, `(?m)^(node )?n3\b`, out, "the result of n3 is lost")
			assert.Len(t, d.Requests(), 3)
		})
	}
}

// With no --node, a freeze and an unfreeze act on this node directly, with
// the daemon down too, and print nothing. The action is done when the
// command returns, so a wait and a follow change nothing.
func TestNodeFreezeWithNoNodeActsOnThisNode(t *testing.T) {
	testhelper.Setup(t)
	n, err := object.NewNode()
	require.NoError(t, err)
	for _, async := range []commoncmd.OptsAsync{{}, {Wait: true, Follow: true, Time: time.Second}} {
		out := captureStdout(t, func() { err = (&CmdNodeFreeze{OptsGlobal: autoOpts(), OptsAsync: async}).Run() })
		require.NoError(t, err)
		assert.Empty(t, out)
		assert.False(t, n.Frozen().IsZero(), "the node is not frozen")

		out = captureStdout(t, func() { err = (&CmdNodeUnfreeze{OptsGlobal: autoOpts(), OptsAsync: async}).Run() })
		require.NoError(t, err)
		assert.Empty(t, out)
		assert.True(t, n.Frozen().IsZero(), "the node is still frozen")
	}
}

// With no --node, a clear asks the daemon of this node, which holds the
// monitor state, and prints the table.
func TestNodeClearWithNoNodeAsksThisNode(t *testing.T) {
	testhelper.Setup(t)
	d := &testhelper.NodeActionDaemon{Nodes: []string{hostname.Hostname()}}
	testhelper.ServeDaemonSocket(t, d)
	var err error
	out := captureStdout(t, func() { err = (&CmdNodeClear{OptsGlobal: autoOpts()}).Run() })
	require.NoError(t, err)
	assert.Regexp(t, `^NODE\s+STATUS\s*\n`+hostname.Hostname()+`\s+cleared\s*\n$`, out)
	assert.Equal(t, []string{"POST " + hostname.Hostname() + "/clear"}, d.Requests())

	d.Refuse = map[string]testhelper.NodeActionProblem{
		hostname.Hostname(): {Status: http.StatusForbidden, Title: "Forbidden", Detail: "not allowed, need the root grant"},
	}
	out = captureStdout(t, func() { err = (&CmdNodeClear{OptsGlobal: autoOpts()}).Run() })
	require.EqualError(t, err, "actions rejected: 1")
	assert.Contains(t, out, "error: not allowed, need the root grant")
}

// With no --node, a drain is asked of this node, and prints the table.
func TestNodeDrainWithNoNodeAsksThisNode(t *testing.T) {
	testhelper.Setup(t)
	d := &testhelper.NodeActionDaemon{Nodes: []string{hostname.Hostname()}}
	testhelper.ServeDaemonSocket(t, d)
	var err error
	out := captureStdout(t, func() { err = (&CmdNodeDrain{OptsGlobal: autoOpts()}).Run() })
	require.NoError(t, err)
	assert.Regexp(t, `^NODE\s+ORCHESTRATION_ID\s+STATUS\s*\n`+hostname.Hostname()+`\s+`+d.OrchestrationID(hostname.Hostname())+`\s+accepted\s*\n$`, out)
	out = captureStdout(t, func() { err = (&CmdNodeAbort{OptsGlobal: autoOpts()}).Run() })
	require.NoError(t, err)
	assert.Regexp(t, `^NODE\s+ORCHESTRATION_ID\s+STATUS\s*\n`+hostname.Hostname()+`\s+\S+\s+accepted\s*\n$`, out)
}
