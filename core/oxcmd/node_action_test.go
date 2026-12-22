package oxcmd

import (
	"io"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/testhelper"
)

// stdoutOf returns what f writes on the standard output.
func stdoutOf(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	stdout := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = stdout }()
	f()
	require.NoError(t, w.Close())
	b, err := io.ReadAll(r)
	require.NoError(t, err)
	return string(b)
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
			testhelper.Setup(t)
			d := &testhelper.NodeActionDaemon{
				Nodes: []string{"n1", "n2", "n3"},
				Refuse: map[string]testhelper.NodeActionProblem{
					"n1": {Status: http.StatusInternalServerError, Title: "PostPeerAction", Detail: "the node can not do that"},
				},
				Delay: map[string]time.Duration{"n2": 200 * time.Millisecond, "n3": 300 * time.Millisecond},
			}
			testhelper.ServeDaemonSocket(t, d)
			var err error
			out := stdoutOf(t, func() { err = run() })
			require.Error(t, err)
			assert.Regexp(t, `(?m)^(node )?n2\b`, out, "the result of n2 is lost")
			assert.Regexp(t, `(?m)^(node )?n3\b`, out, "the result of n3 is lost")
			assert.Len(t, d.Requests(), 3)
		})
	}
}

// A freeze prints the session and the exec of each node as a table: ox
// printed the answer as the struct it is.
func TestNodeFreezePrintsATable(t *testing.T) {
	testhelper.Setup(t)
	d := &testhelper.NodeActionDaemon{Nodes: []string{"n1", "n2"}}
	testhelper.ServeDaemonSocket(t, d)
	var err error
	out := stdoutOf(t, func() { err = (&CmdNodeFreeze{OptsGlobal: autoOpts(), NodeSelector: "n1,n2"}).Run() })
	require.NoError(t, err)
	assert.Regexp(t, `^NODE\s+SESSION_ID\s+EXEC_ID\s*\nn1\s+\S+\s+`+testhelper.NodeActionExecID+`\s*\nn2\s`, out)

	// ox has no node of its own to freeze.
	err = (&CmdNodeFreeze{OptsGlobal: autoOpts()}).Run()
	require.EqualError(t, err, "--node must be specified")
	err = (&CmdNodeClear{OptsGlobal: autoOpts()}).Run()
	require.EqualError(t, err, "--node must be specified")
}
