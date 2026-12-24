package object_test

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/actioncontext"
	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/manifest"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/testhelper"
)

// hangRIDs holds the resources whose status does not return before the
// context ends, as a status command that waits on a container engine that
// does not respond. The status of the other resources is up.
var hangRIDs = struct {
	sync.Mutex
	m map[string]bool
}{m: map[string]bool{}}

func setHang(rids ...string) {
	hangRIDs.Lock()
	defer hangRIDs.Unlock()
	hangRIDs.m = map[string]bool{}
	for _, rid := range rids {
		hangRIDs.m[rid] = true
	}
}

func isHang(rid string) bool {
	hangRIDs.Lock()
	defer hangRIDs.Unlock()
	return hangRIDs.m[rid]
}

// hangStates holds the status of the resources that do not hang, when it
// is not up.
var hangStates = struct {
	sync.Mutex
	m map[string]status.T
}{m: map[string]status.T{}}

func setState(rid string, st status.T) {
	hangStates.Lock()
	defer hangStates.Unlock()
	hangStates.m[rid] = st
}

func stateOf(rid string) status.T {
	hangStates.Lock()
	defer hangStates.Unlock()
	if st, ok := hangStates.m[rid]; ok {
		return st
	}
	return status.Up
}

// provisionedCalls counts the calls of the Provisioned method of hangFake,
// for each rid.
var provisionedCalls = struct {
	sync.Mutex
	m map[string]int
}{m: map[string]int{}}

func provisionedCallsOf(rid string) int {
	provisionedCalls.Lock()
	defer provisionedCalls.Unlock()
	return provisionedCalls.m[rid]
}

// provisionCalls counts the calls of the ProvisionAsLeader and
// ProvisionAsFollower methods of hangFake, for each rid.
var provisionCalls = struct {
	sync.Mutex
	m map[string]int
}{m: map[string]int{}}

func provisionCallsOf(rid string) int {
	provisionCalls.Lock()
	defer provisionCalls.Unlock()
	return provisionCalls.m[rid]
}

// readDeadlines records, for each rid, whether the context of the last
// status read of hangFake had a deadline.
var readDeadlines = struct {
	sync.Mutex
	m map[string]bool
}{m: map[string]bool{}}

func readHadDeadline(rid string) (hadDeadline, read bool) {
	readDeadlines.Lock()
	defer readDeadlines.Unlock()
	hadDeadline, read = readDeadlines.m[rid]
	return
}

// hangLogEntry is the entry that a hanging status of hangFake notes in the
// status log of the resource.
const hangLogEntry = "waiting on the engine"

// hangAfterAction makes a start or a stop add the resource to hangRIDs, as
// a container engine that stops to respond during the action.
var hangAfterAction atomic.Bool

// hangFake is a driver whose status hangs when its rid is in hangRIDs. A
// hanging status notes an entry in the status log of the resource, then
// ends with down when its context ends, as a container driver did when its
// inspect command was killed. The status hangs only when the deadline of
// ctx is close: the status passes before an action have the action timeout
// as deadline, and do not hang.
type hangFake struct {
	resource.T
	resource.Restart
	id driver.ID
}

func (t *hangFake) Start(context.Context) error { t.hangAfterAction(); return nil }
func (t *hangFake) Stop(context.Context) error  { t.hangAfterAction(); return nil }

func (t *hangFake) hangAfterAction() {
	if !hangAfterAction.Load() {
		return
	}
	hangRIDs.Lock()
	defer hangRIDs.Unlock()
	hangRIDs.m[t.RID()] = true
}

func (t *hangFake) DriverID() driver.ID          { return t.id }
func (t *hangFake) Label(context.Context) string { return "hang" }
func (t *hangFake) Status(ctx context.Context) status.T {
	_, hasDeadline := ctx.Deadline()
	readDeadlines.Lock()
	readDeadlines.m[t.RID()] = hasDeadline
	readDeadlines.Unlock()
	if !isHang(t.RID()) {
		return stateOf(t.RID())
	}
	if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 5*time.Second {
		return stateOf(t.RID())
	}
	t.StatusLog().Info("%s", hangLogEntry)
	select {
	case <-ctx.Done():
		return status.Down
	case <-time.After(20 * time.Second):
		return status.Up
	}
}

// HasProvisionedState says the resource has a provisioned state, kept in its
// flag file.
func (t *hangFake) HasProvisionedState() bool { return true }

func (t *hangFake) Provisioned(context.Context) (provisioned.T, error) {
	provisionedCalls.Lock()
	provisionedCalls.m[t.RID()]++
	provisionedCalls.Unlock()
	return provisioned.True, nil
}
func (t *hangFake) Manifest() *manifest.T { return manifest.New(t.id, t) }

func (t *hangFake) ProvisionAsLeader(context.Context) error {
	t.countProvision()
	return nil
}

func (t *hangFake) ProvisionAsFollower(context.Context) error {
	t.countProvision()
	return nil
}

func (t *hangFake) countProvision() {
	provisionCalls.Lock()
	provisionCalls.m[t.RID()]++
	provisionCalls.Unlock()
}

// newHangObject returns an object with the app resources rids, all of the
// hangFake driver and monitored, and a status_timeout of 1s.
func newHangObject(t *testing.T, rids ...string) (object.Core, naming.Path) {
	t.Helper()
	conf := "[DEFAULT]\nstatus_timeout = 1s\n"
	for _, rid := range rids {
		conf += "\n[" + rid + "]\ntype = teststatushang\nmonitor = true\n"
	}
	return newHangObjectConf(t, conf)
}

// newHangObjectConf returns an object of the configuration conf. Its app
// and fs resources of the type teststatushang use the hangFake driver.
func newHangObjectConf(t *testing.T, conf string) (object.Core, naming.Path) {
	t.Helper()
	testhelper.Setup(t)
	for _, group := range []driver.Group{driver.GroupApp, driver.GroupFS} {
		id := driver.NewID(group, "teststatushang")
		driver.Register(id, func() resource.Driver { return &hangFake{id: id} })
		t.Cleanup(func() { driver.Unregister(id) })
	}
	t.Cleanup(func() {
		setHang()
		hangStates.Lock()
		hangStates.m = map[string]status.T{}
		hangStates.Unlock()
		hangAfterAction.Store(false)
		provisionedCalls.Lock()
		provisionedCalls.m = map[string]int{}
		provisionedCalls.Unlock()
		provisionCalls.Lock()
		provisionCalls.m = map[string]int{}
		provisionCalls.Unlock()
		readDeadlines.Lock()
		readDeadlines.m = map[string]bool{}
		readDeadlines.Unlock()
	})
	clusterConfig := cluster.Config{Name: "cluster1"}
	clusterConfig.SetSecret("9ceab2da-a126-4187-83f2-4900da8a6825")
	cluster.ConfigData.Set(&clusterConfig)
	p, err := naming.ParsePath("test/svc/hang")
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(p.ConfigFile()), 0o755))
	require.NoError(t, os.WriteFile(p.ConfigFile(), []byte(conf), 0o644))
	o, err := object.NewCore(p)
	require.NoError(t, err)
	return o, p
}

// hasLogEntry says whether the resource status has a log entry of the
// level that holds text.
func hasLogEntry(rs resource.Status, level resource.Level, text string) bool {
	for _, entry := range rs.Log {
		if entry.Level == level && strings.Contains(entry.Message, text) {
			return true
		}
	}
	return false
}

// assertStatusFile checks the status file holds data.
func assertStatusFile(t *testing.T, p naming.Path, data instance.Status) {
	t.Helper()
	written, err := instance.LoadStatusFile(filepath.Join(p.VarDir(), "status.json"))
	require.NoError(t, err, "the status is written")
	assert.Equal(t, data.Avail, written.Avail)
	assert.Equal(t, data.Overall, written.Overall)
}

// notReadMessage starts the error of a resource whose status is not read
// before the deadline.
const notReadMessage = "status not read before the deadline: "

// A status evaluation not closing an action, as the "instance status -r" a
// user, the daemon, the scheduler or the host of an encapsulated instance
// runs, is limited by status_timeout. A resource whose status is read after
// the deadline is undef, with an error that names the keyword and its
// value, even when its driver reports down: a status command killed at the
// deadline does not say the resource is down. The instance is warn, and the
// status is written.
func TestFreshStatusIsLimitedByStatusTimeout(t *testing.T) {
	o, p := newHangObject(t, "app#1")
	setHang("app#1")

	begin := time.Now()
	data, err := o.FreshStatus(context.Background())
	require.NoError(t, err)
	assert.Less(t, time.Since(begin), 10*time.Second, "the status evaluation waited for the resource")
	require.Contains(t, data.Resources, "app#1")
	rs := data.Resources["app#1"]
	assert.Equal(t, status.Undef, rs.Status, "a status read after the deadline is not trusted")
	assert.True(t, hasLogEntry(rs, resource.ErrorLevel, notReadMessage+"context deadline exceeded (status_timeout 1s)"), "the error names the keyword: %v", rs.Log)
	assert.Equal(t, status.Warn, data.Avail)
	assert.Equal(t, status.Warn, data.Overall)
	assertStatusFile(t, p, data)
}

// A resource that hangs before others does not stop the evaluation, and
// the status of the last evaluation is not used: the resource in progress
// at the deadline and the resources not read yet are undef with an error,
// the instance is warn, and the status is written. The resources keep the
// fields their configuration gives, and the provisioned state of their
// flag file. The resource in progress keeps the log entries its driver
// noted before the deadline. A second evaluation cut the same way says the
// same, with no entry added to the logs.
func TestStatusTimeoutMakesTheResourcesNotReadUnknown(t *testing.T) {
	o, p := newHangObject(t, "app#1", "app#2")
	data, err := o.FreshStatus(context.Background())
	require.NoError(t, err)
	require.Equal(t, status.Up, data.Avail)
	require.Equal(t, provisioned.True, data.Resources["app#2"].IsProvisioned.State)

	setHang("app#1")
	for i := 1; i <= 2; i++ {
		data, err = o.FreshStatus(context.Background())
		require.NoError(t, err, "the deadline does not fail the evaluation")
		for _, rid := range []string{"app#1", "app#2"} {
			rs := data.Resources[rid]
			assert.Equal(t, status.Undef, rs.Status, rid)
			assert.True(t, hasLogEntry(rs, resource.ErrorLevel, "status_timeout 1s"), "%s: %v", rid, rs.Log)
			assert.Equal(t, "app.teststatushang", rs.Type, "the type of %s", rid)
			assert.Equal(t, "teststatushang hang", rs.Label, "the label of %s", rid)
			assert.True(t, rs.IsMonitored, "the monitor flag of %s", rid)
			assert.Equal(t, provisioned.True, rs.IsProvisioned.State, "the provisioned flag of %s", rid)
		}
		assert.Equal(t, []resource.StatusLogEntry{
			{Level: resource.InfoLevel, Message: hangLogEntry},
			{Level: resource.ErrorLevel, Message: notReadMessage + "context deadline exceeded (status_timeout 1s)"},
		}, data.Resources["app#1"].Log, "the resource in progress at the deadline, evaluation %d", i)
		assert.Len(t, data.Resources["app#2"].Log, 1, "the resource not read yet, evaluation %d", i)
		assert.Equal(t, provisioned.True, data.Provisioned, "the instance stays provisioned")
		assert.Equal(t, status.Warn, data.Avail, "the avail status of the last evaluation is not used")
		assert.Equal(t, status.Warn, data.Overall)
		assertStatusFile(t, p, data)
	}
}

// A resource with no provisioned flag file, and not read before the
// deadline, has an undef provisioned state: its driver is not asked.
func TestStatusTimeoutLeavesAProvisionedStateUnknown(t *testing.T) {
	o, _ := newHangObject(t, "app#1", "app#2")
	setHang("app#1")
	data, err := o.FreshStatus(context.Background())
	require.NoError(t, err)
	assert.Equal(t, provisioned.Undef, data.Resources["app#2"].IsProvisioned.State)
	assert.Equal(t, 0, provisionedCallsOf("app#2"), "the driver of the resource not read is not asked its provisioned state")
	assert.Equal(t, status.Warn, data.Avail)
}

// The evaluation of the monitored resources, as the scheduler runs with
// "instance status -m", is limited by status_timeout too.
func TestMonitorStatusIsLimitedByStatusTimeout(t *testing.T) {
	o, p := newHangObject(t, "app#1", "app#2")
	_, err := o.FreshStatus(context.Background())
	require.NoError(t, err)

	setHang("app#1")
	begin := time.Now()
	data, err := o.MonitorStatus(context.Background())
	require.NoError(t, err)
	assert.Less(t, time.Since(begin), 10*time.Second, "the status evaluation waited for the resource")
	assert.Equal(t, status.Undef, data.Resources["app#1"].Status)
	assert.Equal(t, status.Undef, data.Resources["app#2"].Status)
	assert.True(t, hasLogEntry(data.Resources["app#2"], resource.ErrorLevel, "status_timeout 1s"), "%v", data.Resources["app#2"].Log)
	assert.Equal(t, status.Warn, data.Avail)
	assert.Equal(t, status.Warn, data.Overall)
	assertStatusFile(t, p, data)
}

// A status evaluation whose context is canceled before its deadline fails,
// and writes no status.
func TestACanceledStatusEvaluationWritesNoStatus(t *testing.T) {
	o, p := newHangObjectConf(t, "[DEFAULT]\nstatus_timeout = 3s\n\n[app#1]\ntype = teststatushang\n\n[app#2]\ntype = teststatushang\n")
	before, err := o.FreshStatus(context.Background())
	require.NoError(t, err)

	setHang("app#1")
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	_, err = o.FreshStatus(ctx)
	assert.ErrorIs(t, err, context.Canceled)
	written, err := instance.LoadStatusFile(filepath.Join(p.VarDir(), "status.json"))
	require.NoError(t, err)
	assert.True(t, written.UpdatedAt.Equal(before.UpdatedAt), "the status of the last evaluation stays")
}

// The evaluation of the monitored resources keeps the status of a resource
// not monitored that an evaluation of all the resources did not read
// before its deadline, and does not read it again: its status command can
// still block. The monitored resources are read, also the ones after it,
// with no wait, and the instance stays warn. The next evaluation of all
// the resources reads the resource again.
func TestMonitorStatusKeepsAResourceNotRead(t *testing.T) {
	conf := "[DEFAULT]\nstatus_timeout = 1s\n\n[fs#1]\ntype = teststatushang\n\n[app#1]\ntype = teststatushang\nmonitor = true\n"
	o, _ := newHangObjectConf(t, conf)
	setHang("fs#1")
	data, err := o.FreshStatus(context.Background())
	require.NoError(t, err)
	require.Equal(t, status.Undef, data.Resources["fs#1"].Status)
	require.Equal(t, status.Undef, data.Resources["app#1"].Status, "read after fs#1, so not read")
	require.Equal(t, status.Warn, data.Avail)

	// The engine still does not answer, and the monitored app is down.
	readDeadlines.Lock()
	readDeadlines.m = map[string]bool{}
	readDeadlines.Unlock()
	setState("app#1", status.Down)
	begin := time.Now()
	data, err = o.MonitorStatus(context.Background())
	require.NoError(t, err)
	assert.Less(t, time.Since(begin), 900*time.Millisecond, "the evaluation does not wait for fs#1")
	_, read := readHadDeadline("fs#1")
	assert.False(t, read, "the resource not monitored is not read again")
	assert.Equal(t, status.Undef, data.Resources["fs#1"].Status)
	assert.True(t, hasLogEntry(data.Resources["fs#1"], resource.ErrorLevel, notReadMessage), "%v", data.Resources["fs#1"].Log)
	assert.Equal(t, status.Down, data.Resources["app#1"].Status, "the monitored resource is read")
	assert.Equal(t, status.Warn, data.Avail)
	assert.Equal(t, status.Warn, data.Overall)

	// The engine answers again: the next evaluation of all the resources
	// reads fs#1 again.
	setHang()
	data, err = o.FreshStatus(context.Background())
	require.NoError(t, err)
	assert.Equal(t, status.Up, data.Resources["fs#1"].Status)
	assert.Empty(t, data.Resources["fs#1"].Log)
	assert.Equal(t, status.Warn, data.Avail, "fs#1 up and app#1 down")
}

// A deadline of the caller ends the evaluation before status_timeout: the
// error names the cause of the deadline of the caller, and not
// status_timeout.
func TestADeadlineOfTheCallerIsNotNamedStatusTimeout(t *testing.T) {
	o, _ := newHangObjectConf(t, "[DEFAULT]\nstatus_timeout = 30s\n\n[app#1]\ntype = teststatushang\n")
	setHang("app#1")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	data, err := o.FreshStatus(ctx)
	require.NoError(t, err)
	rs := data.Resources["app#1"]
	assert.Equal(t, status.Undef, rs.Status)
	assert.True(t, hasLogEntry(rs, resource.ErrorLevel, notReadMessage+"context deadline exceeded"), "%v", rs.Log)
	assert.False(t, hasLogEntry(rs, resource.ErrorLevel, "status_timeout"), "%v", rs.Log)
	assert.Equal(t, status.Warn, data.Avail)
}

// The resources of a parallel subset whose status hangs are undef, the
// others are read, and the evaluation goes on to the next sets.
func TestStatusTimeoutInAParallelSubset(t *testing.T) {
	conf := "[DEFAULT]\nstatus_timeout = 1s\n\n[subset#app:g1]\nparallel = true\n" +
		"\n[app#1]\ntype = teststatushang\nsubset = g1\n" +
		"\n[app#2]\ntype = teststatushang\nsubset = g1\n" +
		"\n[app#3]\ntype = teststatushang\nsubset = g1\n" +
		"\n[fs#1]\ntype = teststatushang\n"
	o, p := newHangObjectConf(t, conf)
	setHang("app#1", "app#2")
	begin := time.Now()
	data, err := o.FreshStatus(context.Background())
	require.NoError(t, err)
	assert.Less(t, time.Since(begin), 10*time.Second, "the status evaluation waited for the resources")
	assert.Equal(t, status.Undef, data.Resources["app#1"].Status)
	assert.Equal(t, status.Undef, data.Resources["app#2"].Status)
	assert.Equal(t, status.Up, data.Resources["app#3"].Status, "read before the deadline")
	assert.Equal(t, status.Up, data.Resources["fs#1"].Status, "read before the deadline")
	assert.Equal(t, status.Warn, data.Avail)
	assertStatusFile(t, p, data)
}

// cutAction runs a start or a stop of the object at p whose closing status
// evaluation hangs, and returns the error of the action.
func cutAction(t *testing.T, p naming.Path, action string) error {
	t.Helper()
	return cutActionCtx(t, p, action, context.Background())
}

// cutActionCtx is cutAction with the context ctx, which can select part of
// the instance.
func cutActionCtx(t *testing.T, p naming.Path, action string, ctx context.Context) error {
	t.Helper()
	o, err := object.NewSvc(p)
	require.NoError(t, err)
	setHang()
	hangAfterAction.Store(true)
	defer hangAfterAction.Store(false)
	switch action {
	case "start":
		setState("app#1", status.Down)
		return o.Start(ctx)
	default:
		setState("app#1", status.Up)
		return o.Stop(ctx)
	}
}

// A start or a stop on part of the instance, as with a resource selection
// or an encap selection, fails too when its closing status evaluation
// reaches the deadline: the resources not read are undef, and nothing
// tells the action did what it should. The daemon restarts a resource with
// such a start of the resource.
func TestACutClosingEvaluationFailsAPartialAction(t *testing.T) {
	_, p := newHangObjectConf(t, "[DEFAULT]\nstatus_timeout = 1s\n\n[app#1]\ntype = teststatushang\n\n[app#2]\ntype = teststatushang\n")
	selections := map[string]context.Context{
		"--rid app#1": actioncontext.WithRID(context.Background(), "app#1"),
		"--master":    actioncontext.WithMaster(context.Background(), true),
	}
	for name, ctx := range selections {
		for _, action := range []string{"start", "stop"} {
			err := cutActionCtx(t, p, action, ctx)
			assert.EqualError(t, err, "the "+action+" action returned no error, but its status evaluation reached its deadline (context deadline exceeded (status_timeout 1s)): end avail status is warn", "%s %s", action, name)
		}
	}
}

// A start or a stop whose closing status evaluation reaches the deadline
// fails: the end avail status is warn, and not the one of before the
// action. The error says the evaluation reached its deadline, and names it.
func TestACutClosingEvaluationFailsTheAction(t *testing.T) {
	_, p := newHangObjectConf(t, "[DEFAULT]\nstatus_timeout = 1s\n\n[app#1]\ntype = teststatushang\n")
	for _, action := range []string{"start", "stop"} {
		err := cutAction(t, p, action)
		assert.EqualError(t, err, "the "+action+" action returned no error, but its status evaluation reached its deadline (context deadline exceeded (status_timeout 1s)): end avail status is warn", action)
		written, err := instance.LoadStatusFile(filepath.Join(p.VarDir(), "status.json"))
		require.NoError(t, err, action)
		assert.Equal(t, status.Warn, written.Avail, action)
		assert.Equal(t, status.Undef, written.Resources["app#1"].Status, action)
	}
}

// post_action_status_timeout still limits the status evaluation that closes
// an action, under the longer status_timeout of 5m by default, and the
// error names the earlier deadline.
func TestPostActionStatusTimeoutLimitsTheClosingEvaluation(t *testing.T) {
	_, p := newHangObjectConf(t, "[DEFAULT]\npost_action_status_timeout = 1s\n\n[app#1]\ntype = teststatushang\n")
	err := cutAction(t, p, "start")
	assert.EqualError(t, err, "the start action returned no error, but its status evaluation reached its deadline (context deadline exceeded (post_action_status_timeout 1s)): end avail status is warn")
	written, err := instance.LoadStatusFile(filepath.Join(p.VarDir(), "status.json"))
	require.NoError(t, err)
	assert.True(t, hasLogEntry(written.Resources["app#1"], resource.ErrorLevel, "post_action_status_timeout 1s"), "%v", written.Resources["app#1"].Log)
}

// A status_timeout of 0 sets no limit: the status is read with no deadline,
// and the resources are read.
func TestAStatusTimeoutOfZeroSetsNoLimit(t *testing.T) {
	o, _ := newHangObjectConf(t, "[DEFAULT]\nstatus_timeout = 0\n\n[app#1]\ntype = teststatushang\n")
	data, err := o.FreshStatus(context.Background())
	require.NoError(t, err)
	assert.Equal(t, status.Up, data.Resources["app#1"].Status)
	assert.Equal(t, status.Up, data.Avail)
	hadDeadline, read := readHadDeadline("app#1")
	require.True(t, read, "the status of app#1 is read")
	assert.False(t, hadDeadline, "the status is read with no deadline")
}

// Status, the read of the last status, evaluates nothing with a context
// already ended, and writes nothing. A caller can read the status of an
// object with the context of another one, as the vpath of a volume does:
// an evaluation with that ended context would write a status with every
// resource undef on the object read. Status returns the last status
// written when it is not outdated, and the error of the context when it
// is outdated or missing: the caller must not act on an old status.
func TestStatusWithAnEndedContextWritesNothing(t *testing.T) {
	o, p := newHangObjectConf(t, "[DEFAULT]\nstatus_timeout = 30s\n\n[app#1]\ntype = teststatushang\n")
	before, err := o.FreshStatus(context.Background())
	require.NoError(t, err)
	require.Equal(t, status.Up, before.Avail)
	statusFile := filepath.Join(p.VarDir(), "status.json")
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()

	// The status written is not outdated: it is returned.
	setState("app#1", status.Down)
	data, err := o.Status(ctx)
	require.NoError(t, err)
	assert.Equal(t, status.Up, data.Avail, "the last status written is returned")
	assert.Equal(t, status.Up, data.Resources["app#1"].Status)

	// A configuration newer than the status written makes it outdated:
	// the error of the context is returned.
	future := time.Now().Add(time.Hour)
	require.NoError(t, os.Chtimes(p.ConfigFile(), future, future))
	_, err = o.Status(ctx)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	written, err := instance.LoadStatusFile(statusFile)
	require.NoError(t, err)
	assert.True(t, written.UpdatedAt.Equal(before.UpdatedAt), "no status is written")

	// With no status written, the error of the context is returned.
	require.NoError(t, os.Remove(statusFile))
	_, err = o.Status(ctx)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.NoFileExists(t, statusFile, "no status is written")
}

// encapFake is a container driver whose encapsulated instance does not
// answer: the command run in the container sleeps until its context ends.
type encapFake struct {
	hangFake
}

func (t *encapFake) GetHostname() string     { return "enc1" }
func (t *encapFake) GetOsvcRootPath() string { return "/usr/bin/om" }
func (t *encapFake) EncapCp(context.Context, string, string) error {
	return nil
}
func (t *encapFake) EncapCmd(ctx context.Context, args []string, envs []string, stdin io.Reader) (resource.Commander, error) {
	return exec.CommandContext(ctx, "sleep", "20"), nil
}

// registerEncapFake registers the container driver encapFake as the type
// teststatusencap.
func registerEncapFake(t *testing.T) {
	t.Helper()
	id := driver.NewID(driver.GroupContainer, "teststatusencap")
	driver.Register(id, func() resource.Driver { return &encapFake{hangFake: hangFake{id: id}} })
	t.Cleanup(func() { driver.Unregister(id) })
}

// encapNotReadEntry is the error of a container whose encapsulated instance
// status is not read before a status_timeout of 1s.
const encapNotReadEntry = "encapsulated instance status not read: context deadline exceeded (status_timeout 1s)"

// A container whose status is read before the deadline keeps it. When the
// status of its encapsulated instance is not read, the container gets an
// error that says so, and the status holds no encapsulated instance status
// for it: the one that the evaluation of the monitored resources keeps from
// the last status is removed. The host is warn. The evaluation of the
// monitored resources adds the error once, and the log of the container
// does not grow.
func TestStatusTimeoutOnAnEncapsulatedInstance(t *testing.T) {
	registerEncapFake(t)
	o, p := newHangObjectConf(t, "[DEFAULT]\nstatus_timeout = 1s\nencapnodes = enc1\n\n[container#1]\ntype = teststatusencap\n\n[app#1]\ntype = teststatushang\n\n[app#2]\ntype = teststatushang\nencap = true\n")
	data, err := o.FreshStatus(context.Background())
	require.NoError(t, err)
	rs := data.Resources["container#1"]
	assert.Equal(t, status.Up, rs.Status, "the container read before the deadline keeps its status")
	assert.Equal(t, []resource.StatusLogEntry{{Level: resource.ErrorLevel, Message: encapNotReadEntry}}, rs.Log)
	assert.NotContains(t, data.Encap, "container#1")
	assert.Equal(t, status.Warn, data.Avail)
	assert.Equal(t, status.Warn, data.Overall)
	assertStatusFile(t, p, data)

	// An encapsulated instance status kept from the last status is removed.
	data.Encap = instance.EncapMap{"container#1": {Hostname: "enc1", Status: instance.Status{Avail: status.Up, Overall: status.Up}}}
	b, err := json.Marshal(data)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(p.VarDir(), "status.json"), b, 0o644))

	for i := 1; i <= 2; i++ {
		data, err = o.MonitorStatus(context.Background())
		require.NoError(t, err)
		rs = data.Resources["container#1"]
		assert.Equal(t, status.Up, rs.Status, "evaluation %d", i)
		assert.Equal(t, []resource.StatusLogEntry{{Level: resource.ErrorLevel, Message: encapNotReadEntry}}, rs.Log, "evaluation %d", i)
		assert.NotContains(t, data.Encap, "container#1", "evaluation %d", i)
		assert.Equal(t, status.Warn, data.Avail, "evaluation %d", i)
		assertStatusFile(t, p, data)
	}
}

// A container whose hostname is not in encapnodes runs no encapsulated
// instance of the object. A deadline reached before its turn does not mark
// its encapsulated instance not read.
func TestStatusTimeoutOnAContainerWithNoEncapsulatedInstance(t *testing.T) {
	registerEncapFake(t)
	o, _ := newHangObjectConf(t, "[DEFAULT]\nstatus_timeout = 1s\nencapnodes = enc2\n\n[fs#1]\ntype = teststatushang\nmonitor = true\n\n[container#1]\ntype = teststatusencap\n")
	data, err := o.FreshStatus(context.Background())
	require.NoError(t, err)
	require.Equal(t, status.Up, data.Resources["container#1"].Status)
	require.Empty(t, data.Resources["container#1"].Log)

	// The deadline passes during the read of the monitored fs#1, before
	// the turn of the container, whose status is kept from the last
	// evaluation.
	setHang("fs#1")
	data, err = o.MonitorStatus(context.Background())
	require.NoError(t, err)
	require.Equal(t, status.Undef, data.Resources["fs#1"].Status)
	rs := data.Resources["container#1"]
	assert.Equal(t, status.Up, rs.Status)
	assert.False(t, hasLogEntry(rs, resource.ErrorLevel, "encapsulated instance status not read"), "%v", rs.Log)
}

// A status evaluation on a failure path before the resources pass, as after
// a blocking pre trigger that fails, is limited by the action timeout. At
// its deadline, the status is written, and the error of the resources not
// read names the action timeout.
func TestAFailurePathEvaluationNamesTheActionTimeout(t *testing.T) {
	_, p := newHangObjectConf(t, "[DEFAULT]\nstart_timeout = 2s\nblocking_pre_start = /bin/false\n\n[app#1]\ntype = teststatushang\n")
	o, err := object.NewSvc(p)
	require.NoError(t, err)
	setHang("app#1")
	err = o.Start(context.Background())
	require.Error(t, err)
	assert.ErrorContains(t, err, "pre start trigger")
	written, err := instance.LoadStatusFile(filepath.Join(p.VarDir(), "status.json"))
	require.NoError(t, err, "the status is written")
	rs := written.Resources["app#1"]
	assert.Equal(t, status.Undef, rs.Status)
	assert.True(t, hasLogEntry(rs, resource.ErrorLevel, notReadMessage+"context deadline exceeded (start_timeout 2s)"), "%v", rs.Log)
	assert.Equal(t, status.Warn, written.Avail)
}

// A provision off the placement leader reads the status before it acts, to
// leave up at its end the resources that were up. When that read reaches
// its deadline, the provision fails before it provisions a resource: with
// the resources undef, it would stop at its end a resource that was up.
func TestAProvisionFailsWhenItsStatusBeforeIsCut(t *testing.T) {
	_, p := newHangObjectConf(t, "[DEFAULT]\nstatus_timeout = 1s\n\n[app#1]\ntype = teststatushang\n")
	o, err := object.NewSvc(p)
	require.NoError(t, err)
	setHang("app#1")
	err = o.Provision(context.Background())
	assert.EqualError(t, err, "the status before the provision was not read: context deadline exceeded (status_timeout 1s)")
	assert.Zero(t, provisionCallsOf("app#1"), "no resource is provisioned")
}

// A start whose status pass before the action reaches the action deadline
// is aborted before its checks. Status, with the ended context, would
// return the last status written of a hard affinity object, even when it
// is outdated, and the start would go on with an affinity not checked.
// The error names the deadline, and no status is written on the affinity
// object.
func TestAStartCutBeforeItsChecksIsAborted(t *testing.T) {
	_, p := newHangObjectConf(t, "[DEFAULT]\nstart_timeout = 2s\nhard_affinity = dep\n\n[app#1]\ntype = teststatushang\n")

	// The affinity object dep has an up status written, older than its
	// configuration, and is down now.
	dep, err := naming.ParsePath("test/svc/dep")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(dep.ConfigFile(), []byte("[app#2]\ntype = teststatushang\n"), 0o644))
	depObject, err := object.NewCore(dep)
	require.NoError(t, err)
	before, err := depObject.FreshStatus(context.Background())
	require.NoError(t, err)
	require.Equal(t, status.Up, before.Avail)
	future := time.Now().Add(time.Hour)
	require.NoError(t, os.Chtimes(dep.ConfigFile(), future, future))
	setState("app#2", status.Down)

	o, err := object.NewSvc(p)
	require.NoError(t, err)
	setHang("app#1")
	err = o.Start(context.Background())
	assert.EqualError(t, err, "the start is aborted before its checks: context deadline exceeded (start_timeout 2s)")
	written, err := instance.LoadStatusFile(filepath.Join(dep.VarDir(), "status.json"))
	require.NoError(t, err)
	assert.True(t, written.UpdatedAt.Equal(before.UpdatedAt), "no status is written on dep")
}
