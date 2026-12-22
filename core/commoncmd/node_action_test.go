package commoncmd

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/xsession"
)

// captureStderr returns what f writes on the standard error.
func captureStderr(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	stderr := os.Stderr
	os.Stderr = w
	defer func() { os.Stderr = stderr }()
	f()
	require.NoError(t, w.Close())
	b, err := io.ReadAll(r)
	require.NoError(t, err)
	return string(b)
}

// runNodeAction returns what a node action prints on the standard output
// and on the standard error, and its error.
func runNodeAction(t *testing.T, f func() error) (string, string, error) {
	t.Helper()
	var (
		err    error
		stdout string
	)
	stderr := captureStderr(t, func() {
		stdout = captureStdout(t, func() { err = f() })
	})
	return stdout, stderr, err
}

func nodeActionCluster(t *testing.T) *testhelper.NodeActionDaemon {
	t.Helper()
	testhelper.Setup(t)
	d := &testhelper.NodeActionDaemon{Nodes: []string{"n1", "n2", "n3"}}
	testhelper.ServeDaemonSocket(t, d)
	return d
}

func rowsOf(t *testing.T, s string) []map[string]any {
	t.Helper()
	var l []map[string]any
	require.NoError(t, json.Unmarshal([]byte(s), &l), s)
	return l
}

var refusal = testhelper.NodeActionProblem{Status: http.StatusInternalServerError, Title: "PostPeerActionFreeze", Detail: "the node can not do that"}

// A freeze and an unfreeze submitted to nodes print the session and the
// exec each node runs the action in, a row per node, as an instance action
// submitted to nodes does: they printed "node <node>: action started with
// session_id=<id>", and the raw answer in ox.
func TestNodeFreezeListsTheSessionAndTheExecOfEachNode(t *testing.T) {
	sessionID := xsession.SessionID().String()
	for name, f := range map[string]func(OptsGlobal, OptsAsync, string) error{"freeze": NodeFreeze, "unfreeze": NodeUnfreeze, "dequeue": NodeDequeue} {
		t.Run(name, func(t *testing.T) {
			d := nodeActionCluster(t)
			stdout, stderr, err := runNodeAction(t, func() error { return f(OptsGlobal{Output: "auto"}, OptsAsync{}, "n1,n2") })
			require.NoError(t, err)
			assert.Empty(t, stderr)
			assert.Regexp(t, `^NODE\s+SESSION_ID\s+EXEC_ID\s*\n`, stdout)
			assert.Regexp(t, `(?m)^n1\s+`+sessionID+`\s+`+testhelper.NodeActionExecID+`\s*$`, stdout)
			assert.Regexp(t, `(?m)^n2\s+`+sessionID+`\s+`+testhelper.NodeActionExecID+`\s*$`, stdout)
			assert.NotContains(t, stdout, "action started")
			assert.ElementsMatch(t, []string{"POST n1/" + name, "POST n2/" + name}, d.Requests())

			stdout, _, err = runNodeAction(t, func() error { return f(OptsGlobal{Output: "json", Sort: "nodename"}, OptsAsync{}, "n1,n2") })
			require.NoError(t, err)
			rows := rowsOf(t, stdout)
			require.Len(t, rows, 2)
			assert.Equal(t, "n1", rows[0]["nodename"])
			assert.Equal(t, map[string]any{"session_id": sessionID, "exec_id": testhelper.NodeActionExecID}, rows[0]["data"])
			assert.Equal(t, "n2", rows[1]["nodename"])

			stdout, _, err = runNodeAction(t, func() error {
				return f(OptsGlobal{Output: "tab=nodename,data.exec_id", Sort: "-nodename"}, OptsAsync{}, "*")
			})
			require.NoError(t, err)
			assert.Regexp(t, `(?s)n3\s+`+testhelper.NodeActionExecID+`.*n2\s.*n1\s`, stdout)

			stdout, _, err = runNodeAction(t, func() error { return f(OptsGlobal{Output: "flat"}, OptsAsync{}, "n1") })
			require.NoError(t, err)
			assert.Contains(t, stdout, `data.exec_id = "`+testhelper.NodeActionExecID+`"`)
		})
	}
}

// A node refusing the freeze does not hide the answers of the others: their
// rows are printed, the refusal is said as "<node>: <what is wrong>", not
// as the problem struct, and the command fails.
func TestNodeFreezeRefusedByANodePrintsTheOthers(t *testing.T) {
	d := nodeActionCluster(t)
	d.Refuse = map[string]testhelper.NodeActionProblem{"n2": refusal}
	// The node refusing answers first.
	d.Delay = map[string]time.Duration{"n1": 200 * time.Millisecond, "n3": 300 * time.Millisecond}
	stdout, stderr, err := runNodeAction(t, func() error { return NodeFreeze(OptsGlobal{Output: "auto"}, OptsAsync{}, "*") })
	require.Error(t, err)
	assert.Equal(t, "n2: the node can not do that\n", stderr)
	assert.Regexp(t, `(?m)^n1\s+\S+\s+`+testhelper.NodeActionExecID, stdout)
	assert.Regexp(t, `(?m)^n3\s+\S+\s+`+testhelper.NodeActionExecID, stdout)
	assert.Len(t, d.Requests(), 3)
}

// A wait returns once the exec of every node ended, and fails with the
// error of an exec that failed.
func TestNodeFreezeWaitsForTheEndOfTheExecs(t *testing.T) {
	d := nodeActionCluster(t)
	d.ExecDuration = 400 * time.Millisecond
	began := time.Now()
	stdout, _, err := runNodeAction(t, func() error {
		return NodeFreeze(OptsGlobal{Output: "auto"}, OptsAsync{Wait: true, Time: 10 * time.Second}, "n1,n2")
	})
	require.NoError(t, err)
	assert.GreaterOrEqual(t, time.Since(began), d.ExecDuration, "the command returned before the execs ended")
	assert.Regexp(t, `NODE\s+SESSION_ID\s+EXEC_ID`, stdout, "a wait still prints the ids")

	d = nodeActionCluster(t)
	d.ExecError = map[string]string{"n2": "exit status 1"}
	_, _, err = runNodeAction(t, func() error {
		return NodeFreeze(OptsGlobal{Output: "auto"}, OptsAsync{Wait: true, Time: 10 * time.Second}, "n1,n2")
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "node n2: exit status 1")

	// With no wait, the command returns before the execs end.
	d = nodeActionCluster(t)
	d.ExecDuration = 5 * time.Second
	began = time.Now()
	_, _, err = runNodeAction(t, func() error {
		return NodeFreeze(OptsGlobal{Output: "auto"}, OptsAsync{Time: 10 * time.Second}, "n1,n2")
	})
	require.NoError(t, err)
	assert.Less(t, time.Since(began), d.ExecDuration)

	// A wait ends with its time.
	d = nodeActionCluster(t)
	d.ExecDuration = 5 * time.Second
	_, _, err = runNodeAction(t, func() error {
		return NodeFreeze(OptsGlobal{Output: "auto"}, OptsAsync{Wait: true, Time: 300 * time.Millisecond}, "n1")
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "deadline exceeded")
}

// A follow prints the logs of the session on the nodes in place of the ids,
// until the execs end.
func TestNodeFreezeFollowsTheLogsOfTheSession(t *testing.T) {
	d := nodeActionCluster(t)
	d.Logs = map[string][]string{"n1": {"freeze node n1"}, "n2": {"freeze node n2"}}
	d.ExecDuration = 200 * time.Millisecond
	stdout, _, err := runNodeAction(t, func() error {
		return NodeUnfreeze(OptsGlobal{Output: "auto", Color: "no"}, OptsAsync{Follow: true, Time: 10 * time.Second}, "n1,n2")
	})
	require.NoError(t, err)
	assert.Contains(t, stdout, "freeze node n1")
	assert.Contains(t, stdout, "freeze node n2")
	assert.NotContains(t, stdout, "SESSION_ID")
	assert.NotContains(t, stdout, testhelper.NodeActionExecID)
}

// A freeze of a node the cluster does not know fails: it is done nowhere.
func TestNodeActionOnNoNodeFails(t *testing.T) {
	nodeActionCluster(t)
	for name, f := range map[string]func() error{
		"freeze":   func() error { return NodeFreeze(OptsGlobal{Output: "auto"}, OptsAsync{}, "nope") },
		"unfreeze": func() error { return NodeUnfreeze(OptsGlobal{Output: "auto"}, OptsAsync{}, "nope") },
		"drain":    func() error { return NodeDrain(OptsGlobal{Output: "auto"}, OptsAsync{}, "nope") },
		"abort":    func() error { return NodeAbort(OptsGlobal{Output: "auto"}, OptsAsync{}, "nope") },
		"clear":    func() error { return NodeClear(OptsGlobal{Output: "auto"}, "nope") },
	} {
		_, _, err := runNodeAction(t, f)
		require.EqualError(t, err, "no node matching nope", name)
	}
	_, _, err := runNodeAction(t, func() error { return NodeFreeze(OptsGlobal{Output: "auto"}, OptsAsync{}, "") })
	require.EqualError(t, err, "--node must be specified")
}

// A drain and an abort print the orchestration each node accepted, a row
// per node, as an object orchestration request does: they printed "<node>:
// <orchestration id>", whatever the output asked.
func TestNodeDrainListsTheOrchestrationOfEachNode(t *testing.T) {
	for name, f := range map[string]func(OptsGlobal, OptsAsync, string) error{"drain": NodeDrain, "abort": NodeAbort} {
		t.Run(name, func(t *testing.T) {
			d := nodeActionCluster(t)
			stdout, stderr, err := runNodeAction(t, func() error { return f(OptsGlobal{Output: "auto"}, OptsAsync{}, "n1,n3") })
			require.NoError(t, err)
			assert.Empty(t, stderr)
			assert.Regexp(t, `^NODE\s+ORCHESTRATION_ID\s+STATUS\s*\n`, stdout)
			assert.Regexp(t, `(?m)^n1\s+`+d.OrchestrationID("n1")+`\s+accepted\s*$`, stdout)
			assert.Regexp(t, `(?m)^n3\s+`+d.OrchestrationID("n3")+`\s+accepted\s*$`, stdout)
			assert.ElementsMatch(t, []string{"POST n1/" + name, "POST n3/" + name}, d.Requests())

			stdout, _, err = runNodeAction(t, func() error { return f(OptsGlobal{Output: "json"}, OptsAsync{}, "n1,n3") })
			require.NoError(t, err)
			assert.Equal(t, []map[string]any{
				{"nodename": "n1", "orchestration_id": d.OrchestrationID("n1"), "status": "accepted"},
				{"nodename": "n3", "orchestration_id": d.OrchestrationID("n3"), "status": "accepted"},
			}, rowsOf(t, stdout))

			stdout, _, err = runNodeAction(t, func() error { return f(OptsGlobal{Output: "tab=nodename,status", Sort: "-NODE"}, OptsAsync{}, "*") })
			require.NoError(t, err)
			assert.Regexp(t, `(?s)n3\s+accepted.*n2\s+accepted.*n1\s+accepted`, stdout)

			stdout, _, err = runNodeAction(t, func() error { return f(OptsGlobal{Output: "flat"}, OptsAsync{}, "n1") })
			require.NoError(t, err)
			assert.Contains(t, stdout, `[0].status = "accepted"`)
		})
	}
}

// A node refusing the drain has a row saying why, the rows of the others
// are printed, and the command fails.
func TestNodeDrainRefusedByANodePrintsTheOthers(t *testing.T) {
	d := nodeActionCluster(t)
	d.Refuse = map[string]testhelper.NodeActionProblem{"n2": {Status: http.StatusConflict, Title: "set node monitor", Detail: "the node is draining already"}}
	d.Delay = map[string]time.Duration{"n1": 200 * time.Millisecond, "n3": 300 * time.Millisecond}
	stdout, _, err := runNodeAction(t, func() error { return NodeDrain(OptsGlobal{Output: "auto"}, OptsAsync{}, "*") })
	require.EqualError(t, err, "actions rejected: 1")
	assert.Regexp(t, `(?m)^n1\s+`+d.OrchestrationID("n1")+`\s+accepted\s*$`, stdout)
	assert.Regexp(t, `(?m)^n2\s+\S+\s+error: the node is draining already\s*$`, stdout)
	assert.Regexp(t, `(?m)^n3\s+`+d.OrchestrationID("n3")+`\s+accepted\s*$`, stdout)

	// A wait waits for the orchestrations accepted, and still fails.
	stdout, _, err = runNodeAction(t, func() error {
		return NodeDrain(OptsGlobal{Output: "auto"}, OptsAsync{Wait: true, Time: 10 * time.Second}, "*")
	})
	require.EqualError(t, err, "actions rejected: 1")
	assert.Regexp(t, `(?m)^n3\s+\S+\s+accepted\s*$`, stdout)
}

// A wait on a drain says the error of an orchestration that failed, with
// its node.
func TestNodeDrainWaitsForTheEndOfTheOrchestrations(t *testing.T) {
	d := nodeActionCluster(t)
	stdout, _, err := runNodeAction(t, func() error {
		return NodeDrain(OptsGlobal{Output: "auto"}, OptsAsync{Wait: true, Time: 10 * time.Second}, "n1,n2")
	})
	require.NoError(t, err)
	assert.Regexp(t, `NODE\s+ORCHESTRATION_ID\s+STATUS`, stdout)

	d.OrchestrationError = map[string]string{"n2": "an instance failed to shut down"}
	_, _, err = runNodeAction(t, func() error {
		return NodeDrain(OptsGlobal{Output: "auto"}, OptsAsync{Wait: true, Time: 10 * time.Second}, "n1,n2")
	})
	require.EqualError(t, err, "n2: orchestration failed: an instance failed to shut down")
}

// A follow prints the logs of the orchestrations in place of their ids, and
// says a refusal, which has no logs, as "<node>: <what is wrong>".
func TestNodeDrainFollowsTheLogsOfTheOrchestrations(t *testing.T) {
	d := nodeActionCluster(t)
	d.Logs = map[string][]string{"n1": {"shutdown the instances of n1"}}
	d.Refuse = map[string]testhelper.NodeActionProblem{"n2": {Status: http.StatusConflict, Title: "set node monitor", Detail: "the node is draining already"}}
	stdout, _, err := runNodeAction(t, func() error {
		return NodeDrain(OptsGlobal{Output: "auto", Color: "no"}, OptsAsync{Follow: true, Time: 10 * time.Second}, "n1,n2")
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "n2: the node is draining already")
	assert.Contains(t, stdout, "shutdown the instances of n1")
	assert.NotContains(t, stdout, "ORCHESTRATION_ID")
	assert.NotContains(t, stdout, d.OrchestrationID("n1"))
}

// A clear prints whether each node reset its monitor state, a row per
// node: it printed "node <node>: action cleared", whatever the output
// asked. A node refusing has a row saying why, and the command fails.
func TestNodeClearListsTheStatusOfEachNode(t *testing.T) {
	d := nodeActionCluster(t)
	stdout, stderr, err := runNodeAction(t, func() error { return NodeClear(OptsGlobal{Output: "auto"}, "n1,n2") })
	require.NoError(t, err)
	assert.Empty(t, stderr)
	assert.Regexp(t, `^NODE\s+STATUS\s*\nn1\s+cleared\s*\nn2\s+cleared\s*\n$`, stdout)
	assert.ElementsMatch(t, []string{"POST n1/clear", "POST n2/clear"}, d.Requests())

	stdout, _, err = runNodeAction(t, func() error { return NodeClear(OptsGlobal{Output: "json"}, "n1,n2") })
	require.NoError(t, err)
	assert.Equal(t, []map[string]any{
		{"nodename": "n1", "status": "cleared"},
		{"nodename": "n2", "status": "cleared"},
	}, rowsOf(t, stdout))

	stdout, _, err = runNodeAction(t, func() error { return NodeClear(OptsGlobal{Output: "flat", Sort: "-nodename"}, "n1,n2") })
	require.NoError(t, err)
	assert.Contains(t, stdout, `[0].nodename = "n2"`)

	d.Refuse = map[string]testhelper.NodeActionProblem{"n2": {Status: http.StatusForbidden, Title: "Forbidden", Detail: "not allowed, need the root grant"}}
	d.Delay = map[string]time.Duration{"n1": 200 * time.Millisecond, "n3": 300 * time.Millisecond}
	stdout, _, err = runNodeAction(t, func() error { return NodeClear(OptsGlobal{Output: "auto"}, "*") })
	require.EqualError(t, err, "actions rejected: 1")
	assert.Regexp(t, `^NODE\s+STATUS\s*\nn1\s+cleared\s*\nn2\s+error: not allowed, need the root grant\s*\nn3\s+cleared\s*\n$`, stdout)
}
