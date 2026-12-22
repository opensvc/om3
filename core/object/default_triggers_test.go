package object_test

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/actioncontext"
	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/key"

	_ "github.com/opensvc/om3/v3/drivers/resfsflag"
	_ "github.com/opensvc/om3/v3/drivers/restaskhost"
)

// defaultTriggersNamespace is the namespace of the objects of these tests,
// one no object of a node is in: on linux, the flag files of the fs.flag
// resources are in /dev/shm/opensvc/<namespace>, whatever the root of the
// test.
const (
	defaultTriggersNamespace = "deftrgtest"
	defaultTriggersFlagDir   = "/dev/shm/opensvc/" + defaultTriggersNamespace
	defaultTriggersSlice     = "/sys/fs/cgroup/opensvc.slice/opensvc-ns." + defaultTriggersNamespace + ".slice"
)

// removeDefaultTriggersLeftovers removes what the actions of the objects of
// these tests leave on the node out of the root of the test: their flag
// files, and the process groups of the objects an action failed on, empty.
func removeDefaultTriggersLeftovers() {
	_ = os.RemoveAll(defaultTriggersFlagDir)
	dirs := make([]string, 0)
	_ = filepath.WalkDir(defaultTriggersSlice, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			dirs = append(dirs, p)
		}
		return nil
	})
	for i := len(dirs) - 1; i >= 0; i-- {
		_ = os.Remove(dirs[i])
	}
}

// defaultTriggersEnv is what the tests of the triggers of the DEFAULT
// section share: a script recording its first argument and the rid it is run
// for, exiting with its second one, and the objects running it.
type defaultTriggersEnv struct {
	t      *testing.T
	ran    string
	script string
}

func newDefaultTriggersEnv(t *testing.T) *defaultTriggersEnv {
	t.Helper()
	env := testhelper.Setup(t)
	nodesInfo := fmt.Sprintf(`{%q: {"labels": {}}}`, hostname.Hostname())
	require.NoError(t, os.WriteFile(filepath.Join(env.Root, "var", "nodes_info.json"), []byte(nodesInfo), 0o644))
	cluster.ConfigData.Set(&cluster.Config{Name: "cluster1", Nodes: []string{hostname.Hostname()}})
	e := &defaultTriggersEnv{
		t:      t,
		ran:    filepath.Join(t.TempDir(), "ran"),
		script: filepath.Join(t.TempDir(), "trigger"),
	}
	require.NoError(t, os.WriteFile(e.script, []byte("#!/bin/sh\necho $1 >>"+e.ran+"\nexit ${2:-0}\n"), 0o755))
	t.Cleanup(removeDefaultTriggersLeftovers)
	return e
}

// config returns the configuration of an object of three fs.flag resources
// and two tasks, with the lines given added to its DEFAULT section and to
// the section of fs#1, S standing for the script.
func (e *defaultTriggersEnv) config(defaults, fs1 string) []byte {
	s := fmt.Sprintf("[DEFAULT]\nnodes = %s\n%s\n[fs#1]\ntype = flag\n%s\n[fs#2]\ntype = flag\n\n[fs#3]\ntype = flag\n\n[task#1]\ntype = host\ncommand = S task1\n\n[task#2]\ntype = host\ncommand = S task2\n", hostname.Hostname(), defaults, fs1)
	return []byte(strings.ReplaceAll(s, "S ", e.script+" "))
}

func (e *defaultTriggersEnv) svc(name, defaults, fs1 string) object.Svc {
	e.t.Helper()
	p, err := naming.ParsePath(defaultTriggersNamespace + "/svc/" + name)
	require.NoError(e.t, err)
	o, err := object.NewSvc(p, object.WithConfigData(e.config(defaults, fs1)))
	require.NoError(e.t, err)
	return o
}

// lines returns what the script recorded since the last call.
func (e *defaultTriggersEnv) lines() []string {
	e.t.Helper()
	b, err := os.ReadFile(e.ran)
	if os.IsNotExist(err) {
		return nil
	}
	require.NoError(e.t, err)
	require.NoError(e.t, os.Remove(e.ran))
	return strings.Fields(string(b))
}

// flags returns the count of the fs.flag resources of the object name
// that are up, by their flag files.
func (e *defaultTriggersEnv) flags(name string) int {
	e.t.Helper()
	l, err := filepath.Glob(filepath.Join(defaultTriggersFlagDir, "svc", name, "*.flag"))
	require.NoError(e.t, err)
	return len(l)
}

// allTriggers returns the four triggers of an action, for a section, recording
// their name prefixed.
func allTriggers(prefix, action string) string {
	s := ""
	for _, hook := range []string{"blocking_pre", "pre", "blocking_post", "post"} {
		s += fmt.Sprintf("%s_%s = S %s%s_%s\n", hook, action, prefix, hook, action)
	}
	return s
}

// The triggers of the DEFAULT section run once around the action of the
// instance, as in v2, the blocking one first as around a resource, and the
// resources run their own between them. They ran once for every resource
// setting none, inherited, and never around the action.
func TestTheDefaultTriggersRunOnceAroundTheAction(t *testing.T) {
	e := newDefaultTriggersEnv(t)
	defaults := ""
	fs1 := ""
	for _, action := range []string{"start", "stop", "provision", "unprovision", "run"} {
		defaults += allTriggers("", action)
	}
	for _, action := range []string{"start", "stop", "provision", "unprovision"} {
		fs1 += allTriggers("fs1_", action)
	}
	around := func(action string, inner ...string) []string {
		l := []string{"blocking_pre_" + action, "pre_" + action}
		l = append(l, inner...)
		return append(l, "blocking_post_"+action, "post_"+action)
	}
	resource := func(action string) []string {
		return []string{"fs1_blocking_pre_" + action, "fs1_pre_" + action, "fs1_blocking_post_" + action, "fs1_post_" + action}
	}
	ctx := context.Background()

	o := e.svc("once", defaults, fs1)
	require.NoError(t, o.Start(ctx))
	assert.Equal(t, around("start", resource("start")...), e.lines(), "start")

	require.NoError(t, o.Stop(ctx))
	assert.Equal(t, around("stop", resource("stop")...), e.lines(), "stop")

	require.NoError(t, o.Start(ctx))
	e.lines()
	require.NoError(t, o.Shutdown(ctx))
	assert.Equal(t, around("stop", resource("stop")...), e.lines(), "a shutdown runs the stop triggers")

	// A restart is a stop then a start, each with its triggers.
	require.NoError(t, o.Restart(ctx))
	assert.Equal(t, append(around("stop", resource("stop")...), around("start", resource("start")...)...), e.lines(), "restart")

	// A run runs them around the tasks it selects, each run its own.
	require.NoError(t, o.Run(actioncontext.WithRID(ctx, "task#1,task#2")))
	assert.Equal(t, around("run", "task1", "task2"), e.lines(), "run of two tasks")
	require.NoError(t, o.Run(actioncontext.WithRID(ctx, "task#2")))
	assert.Equal(t, around("run", "task2"), e.lines(), "run of one task")

	// A boot runs none.
	require.NoError(t, o.Boot(ctx))
	assert.Empty(t, e.lines(), "boot")
}

// A provision runs the provision triggers only: none for the start of the
// resources it provisions, none for the stop ending it off the placement
// leader. An unprovision runs none for the stop of the resources.
func TestAProvisionRunsTheProvisionTriggersOnly(t *testing.T) {
	e := newDefaultTriggersEnv(t)
	defaults := ""
	for _, action := range []string{"start", "stop", "provision", "unprovision"} {
		defaults += allTriggers("", action)
	}
	want := func(action string) []string {
		return []string{"blocking_pre_" + action, "pre_" + action, "blocking_post_" + action, "post_" + action}
	}
	ctx := context.Background()

	o := e.svc("prov", defaults, "")
	require.NoError(t, o.Provision(ctx))
	assert.Equal(t, want("provision"), e.lines(), "provision off the leader, with the stop ending it")

	require.NoError(t, o.Unprovision(ctx))
	assert.Equal(t, want("unprovision"), e.lines(), "unprovision")

	require.NoError(t, o.Provision(actioncontext.WithLeader(ctx, true)))
	assert.Equal(t, want("provision"), e.lines(), "provision as leader")

	require.NoError(t, o.Unprovision(actioncontext.WithLeader(ctx, true)))
	assert.Equal(t, want("unprovision"), e.lines(), "unprovision as leader")
}

// A resource takes no trigger from the DEFAULT section: the evaluation of
// fs#1.pre_stop is empty with DEFAULT.pre_stop alone set, and DEFAULT.pre_stop
// is a keyword of a svc and of a vol.
func TestAResourceInheritsNoTriggerFromDefault(t *testing.T) {
	e := newDefaultTriggersEnv(t)
	defaults := ""
	options := make([]string, 0)
	for _, action := range []string{"start", "stop", "provision", "unprovision", "run"} {
		defaults += allTriggers("", action)
		for _, hook := range []string{"blocking_pre", "pre", "blocking_post", "post"} {
			options = append(options, hook+"_"+action)
		}
	}
	require.Len(t, options, 20)
	o := e.svc("leaf", defaults, "")
	for _, option := range options {
		for _, section := range []string{"fs#1", "task#1"} {
			k := key.New(section, option)
			kw := o.Config().Referrer.KeywordLookup(k, o.Config().SectionType(k))
			if kw == nil {
				// Not a keyword of the driver, as pre_run on a fs.
				continue
			}
			v, err := o.Config().Eval(k)
			require.NoError(t, err, k)
			assert.Empty(t, v, "%s is not inherited", k)
		}
		k := key.New("DEFAULT", option)
		v, err := o.Config().Eval(k)
		require.NoError(t, err, k)
		assert.Equal(t, e.script+" "+option, v, k)
	}
	// The resources of the object were configured with no trigger.
	require.NoError(t, o.Stop(context.Background()))
	assert.Equal(t, []string{"blocking_pre_stop", "pre_stop", "blocking_post_stop", "post_stop"}, e.lines())

	for _, kind := range []naming.Kind{naming.KindSvc, naming.KindVol} {
		for _, option := range options {
			kw := object.KeywordStoreWithDrivers(kind).Lookup(key.New("DEFAULT", option), kind, "")
			require.NotNil(t, kw, "%s DEFAULT.%s", kind, option)
			assert.True(t, kw.Scopable, option)
			assert.Equal(t, "action_triggers", kw.GroupID(), option)
			assert.Contains(t, kw.Text, "once", option)
			assert.Contains(t, kw.Text, "do not inherit", option)
		}
	}
	for _, kind := range []naming.Kind{naming.KindCfg, naming.KindSec, naming.KindUsr, naming.KindNscfg} {
		assert.Nil(t, object.KeywordStoreWithDrivers(kind).Lookup(key.New("DEFAULT", "pre_stop"), kind, ""), "%s", kind)
	}
}

// A blocking pre trigger that fails stops the action before any resource,
// and before the non-blocking one. A non-blocking trigger that fails is a
// warning.
func TestAFailingDefaultPreTrigger(t *testing.T) {
	e := newDefaultTriggersEnv(t)
	ctx := context.Background()

	o := e.svc("blockingpre", "blocking_pre_start = S blocking_pre 1\npre_start = S pre\npost_start = S post\n", "pre_start = S fs1_pre\n")
	err := o.Start(ctx)
	require.Error(t, err)
	assert.ErrorContains(t, err, "pre start trigger")
	assert.Equal(t, []string{"blocking_pre"}, e.lines())
	assert.Zero(t, e.flags("blockingpre"), "no resource is started")

	o = e.svc("pre", "pre_start = S pre 1\npost_start = S post 1\n", "pre_start = S fs1_pre\n")
	require.NoError(t, o.Start(ctx))
	assert.Equal(t, []string{"pre", "fs1_pre", "post"}, e.lines())
	assert.Equal(t, 3, e.flags("pre"), "the resources are started")
	require.NoError(t, o.Stop(ctx))
}

// A blocking post trigger that fails fails the action. A start is rolled
// back, unless the rollback is disabled, with no stop trigger of the object,
// and the non-blocking post trigger is not run.
func TestAFailingDefaultBlockingPostTrigger(t *testing.T) {
	e := newDefaultTriggersEnv(t)
	ctx := context.Background()
	defaults := "blocking_post_start = S blocking_post 1\npost_start = S post\n" + allTriggers("", "stop")

	o := e.svc("blockingpost", defaults, "")
	err := o.Start(ctx)
	require.Error(t, err)
	assert.ErrorContains(t, err, "post start trigger")
	assert.Equal(t, []string{"blocking_post"}, e.lines())
	assert.Zero(t, e.flags("blockingpost"), "the start is rolled back")

	err = o.Start(actioncontext.WithRollbackDisabled(ctx, true))
	require.Error(t, err)
	assert.Equal(t, []string{"blocking_post"}, e.lines())
	assert.Equal(t, 3, e.flags("blockingpost"), "the rollback is disabled")
	require.NoError(t, o.Stop(ctx))
	e.lines()

	// The stop has no rollback: it fails, the resources stopped.
	o = e.svc("blockingpoststop", "blocking_post_stop = S blocking_post 1\npost_stop = S post\n", "")
	require.NoError(t, o.Start(ctx))
	require.Error(t, o.Stop(ctx))
	assert.Equal(t, []string{"blocking_post"}, e.lines())
	assert.Zero(t, e.flags("blockingpoststop"))
}

// The triggers run whatever the resources the action selects, once, and
// not for a selection selecting nothing, nor for a resource that does not
// exist.
func TestTheDefaultTriggersAndTheResourceSelection(t *testing.T) {
	e := newDefaultTriggersEnv(t)
	ctx := context.Background()
	o := e.svc("rid", "pre_start = S pre\npost_start = S post\n", "pre_start = S fs1_pre\n")

	require.NoError(t, o.Start(actioncontext.WithRID(ctx, "fs#2")))
	assert.Equal(t, []string{"pre", "post"}, e.lines(), "one resource, not the one with a trigger")
	assert.Equal(t, 1, e.flags("rid"))

	require.NoError(t, o.Start(actioncontext.WithRID(ctx, "fs#1,fs#3")))
	assert.Equal(t, []string{"pre", "fs1_pre", "post"}, e.lines(), "two resources")
	assert.Equal(t, 3, e.flags("rid"))

	require.NoError(t, o.Start(actioncontext.WithRID(ctx, "app")))
	assert.Empty(t, e.lines(), "a group the object has no resource of")

	require.Error(t, o.Start(actioncontext.WithRID(ctx, "fs#9")))
	assert.Empty(t, e.lines(), "a resource that does not exist")
	require.NoError(t, o.Stop(ctx))
}

// A disabled object does nothing, its triggers included.
func TestADisabledObjectRunsNoDefaultTrigger(t *testing.T) {
	e := newDefaultTriggersEnv(t)
	o := e.svc("disabled", "disable = true\npre_start = S pre\nblocking_pre_start = S blocking_pre\npost_start = S post\n", "")
	require.ErrorIs(t, o.Start(context.Background()), object.ErrDisabled)
	assert.Empty(t, e.lines())
}

// A trigger of the DEFAULT section is evaluated as it runs, and is not run
// with a reference evaluating only at run time left empty: the blocking one
// fails the action, the other one is skipped.
func TestADefaultTriggerIsEvaluatedAsItRuns(t *testing.T) {
	e := newDefaultTriggersEnv(t)
	ctx := context.Background()

	o := e.svc("ref", "pre_start = S {name}\npost_start = S post {fs#1.exposed_devs}\n", "")
	require.NoError(t, o.Start(ctx))
	assert.Equal(t, []string{"ref"}, e.lines(), "the post trigger is not run with a hole")
	require.NoError(t, o.Stop(ctx))

	o = e.svc("blockingref", "blocking_post_start = S post {fs#1.exposed_devs}\n", "")
	err := o.Start(ctx)
	require.ErrorIs(t, err, xconfig.ErrRefNotAvailable)
	assert.ErrorContains(t, err, "trigger blocking post start not run")
	assert.ErrorContains(t, err, "{fs#1.exposed_devs}")
	assert.Empty(t, e.lines())
	assert.Zero(t, e.flags("blockingref"), "the start is rolled back")
}

// The triggers of a vol run once around the action of the vol.
func TestTheDefaultTriggersOfAVol(t *testing.T) {
	e := newDefaultTriggersEnv(t)
	p, err := naming.ParsePath(defaultTriggersNamespace + "/vol/v")
	require.NoError(t, err)
	o, err := object.NewVol(p, object.WithConfigData(e.config(allTriggers("", "start")+allTriggers("", "stop"), "")))
	require.NoError(t, err)
	require.NoError(t, o.Start(context.Background()))
	assert.Equal(t, []string{"blocking_pre_start", "pre_start", "blocking_post_start", "post_start"}, e.lines())
	require.NoError(t, o.Stop(context.Background()))
	assert.Equal(t, []string{"blocking_pre_stop", "pre_stop", "blocking_post_stop", "post_stop"}, e.lines())
}

// A trigger of the object runs with the environment of the action, naming
// the object and no resource, whatever the process inherited or a nested
// action of a volume set.
func TestTheEnvironmentOfADefaultTrigger(t *testing.T) {
	e := newDefaultTriggersEnv(t)
	out := filepath.Join(t.TempDir(), "env")
	dump := filepath.Join(t.TempDir(), "dump")
	require.NoError(t, os.WriteFile(dump, []byte("#!/bin/sh\nenv | grep ^OPENSVC_ | sort >"+out+"\n"), 0o755))
	t.Setenv("OPENSVC_RID", "app#9")
	o := e.svc("env", "post_stop = "+dump+"\n", "")
	require.NoError(t, o.Start(context.Background()))
	t.Setenv("OPENSVC_SVCPATH", "test/vol/other")
	require.NoError(t, o.Shutdown(context.Background()))
	b, err := os.ReadFile(out)
	require.NoError(t, err)
	got := string(b)
	assert.Contains(t, got, "OPENSVC_SVCPATH="+defaultTriggersNamespace+"/svc/env\n")
	assert.Contains(t, got, "OPENSVC_SVCNAME=env\n")
	assert.Contains(t, got, "OPENSVC_NAMESPACE="+defaultTriggersNamespace+"\n")
	assert.Contains(t, got, "OPENSVC_ACTION=shutdown\n")
	assert.Contains(t, got, "OPENSVC_LEADER=0\n")
	assert.Contains(t, got, "OPENSVC_SESSION_ID=")
	assert.Contains(t, got, "OPENSVC_RID=\n", "no resource is named")
}
