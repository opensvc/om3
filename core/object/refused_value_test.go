package object_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/capabilities"
	"github.com/opensvc/om3/v3/util/key"

	_ "github.com/opensvc/om3/v3/drivers/rescontainerdocker"
)

// A '#' or ';' in a value is part of it, as in v2, quoted or not: a command
// is not cut at a command separator or a shell comment. A value its keyword
// refuses, as a command with a quote left open, fails the resource rather
// than run it with the default of the keyword, as a container with no
// command, and the validation says it, as it says a '#' a dialect with inline
// comments would cut.
func TestRefusedValuesAndInlineComments(t *testing.T) {
	env := testhelper.Setup(t)
	env.InstallFile("../../testdata/nodes_info.json", "var/nodes_info.json")
	env.InstallFile("../../testdata/cluster.conf", "etc/cluster.conf")
	_, err := object.SetClusterConfig()
	require.NoError(t, err)
	capabilities.Register(func(context.Context) ([]string, error) {
		return []string{driver.NewID(driver.GroupContainer, "docker").Cap()}, nil
	})
	require.NoError(t, capabilities.Scan(t.Context()))
	p, err := naming.ParsePath("c1/svc/v")
	require.NoError(t, err)
	load := func(command string) object.Svc {
		t.Helper()
		o, err := object.NewSvc(p, object.WithConfigData([]byte("[container#1]\ntype = docker\nimage = busybox\ncommand = "+command+"\n")), object.WithVolatile(true))
		require.NoError(t, err)
		return o
	}
	alerts := func(o object.Svc) []string {
		t.Helper()
		l := make([]string, 0)
		v, err := o.ValidateConfig(context.Background())
		require.NoError(t, err)
		for _, a := range v {
			l = append(l, a.Level.String()+" "+a.Kind.String()+" "+a.Key.String()+": "+a.Comment)
		}
		for _, a := range any(o).(interface{ ValidateResources() xconfig.Alerts }).ValidateResources() {
			l = append(l, a.Level.String()+" "+a.Kind.String()+" "+a.Key.String()+": "+a.Comment)
		}
		return l
	}
	k := key.New("container#1", "command")

	for command, want := range map[string][]string{
		"sh -c 'echo 1 ; echo 2'":   {"sh", "-c", "echo 1 ; echo 2"},
		"sh -c 'echo 1 # echo 2'":   {"sh", "-c", "echo 1 # echo 2"},
		`"sh -c 'echo 1 ; echo 2'"`: {"sh", "-c", "echo 1 ; echo 2"},
		"sh -c 'echo 1' ; echo 2":   {"sh", "-c", "echo 1", ";", "echo", "2"},
		"wget http://x/y#frag":      {"wget", "http://x/y#frag"},
	} {
		o := load(command)
		v, err := o.Config().Eval(k)
		require.NoError(t, err, command)
		assert.Equal(t, want, v, command)
		assert.Empty(t, alerts(o), command)
	}

	o := load("sleep 10 # why")
	v, err := o.Config().Eval(k)
	require.NoError(t, err)
	assert.Equal(t, []string{"sleep", "10", "#", "why"}, v)
	assert.Equal(t, []string{`warning inline comment container#1.command: "# why" is part of the value, not a comment: write a comment on a line of its own`}, alerts(o))

	o = load("sh -c 'echo 1")
	assert.Equal(t, []string{
		"error evaluation error container#1.command: No closing quotation",
		"error resource configuration error container#1.: container#1.command: No closing quotation",
	}, alerts(o))
}

// A keyword with a check of its own takes what the check accepts, which may
// be more than its converter reads: pg_mem_limit takes "default" to lift
// the cap, read by the pg code as written. A value the check refuses is said
// once, by the check.
func TestAValueTheCheckOfItsKeywordTakesIsNoEvaluationError(t *testing.T) {
	env := testhelper.Setup(t)
	env.InstallFile("../../testdata/nodes_info.json", "var/nodes_info.json")
	env.InstallFile("../../testdata/cluster.conf", "etc/cluster.conf")
	_, err := object.SetClusterConfig()
	require.NoError(t, err)
	alerts := func(path, value string) []string {
		t.Helper()
		p, err := naming.ParsePath(path)
		require.NoError(t, err)
		o, err := object.New(p, object.WithConfigData([]byte("[DEFAULT]\npg_mem_limit = "+value+"\n")), object.WithVolatile(true))
		require.NoError(t, err)
		v, err := o.(object.Configurer).ValidateConfig(context.Background())
		require.NoError(t, err)
		l := make([]string, 0)
		for _, a := range v {
			l = append(l, a.Level.String()+" "+a.Kind.String()+" "+a.Key.String())
		}
		return l
	}
	for _, path := range []string{"c1/svc/v", "c1/nscfg/namespace"} {
		assert.Empty(t, alerts(path, "default"), path)
		assert.Empty(t, alerts(path, "512m"), path)
		assert.Equal(t, []string{"error unsupported value pg_mem_limit"}, alerts(path, "lots"), path)
	}
}

// A line of blanks after a key ends its value, as in v2: a template written
// for v2 with such a line after start_timeout = 1m reads 1m, not a value the
// keyword refuses, which would fail the resource and refuse the create.
func TestBlankLineAfterAKey(t *testing.T) {
	env := testhelper.Setup(t)
	env.InstallFile("../../testdata/nodes_info.json", "var/nodes_info.json")
	env.InstallFile("../../testdata/cluster.conf", "etc/cluster.conf")
	_, err := object.SetClusterConfig()
	require.NoError(t, err)
	capabilities.Register(func(context.Context) ([]string, error) {
		return []string{driver.NewID(driver.GroupContainer, "docker").Cap()}, nil
	})
	require.NoError(t, capabilities.Scan(t.Context()))
	p, err := naming.ParsePath("c1/svc/blankline")
	require.NoError(t, err)
	conf := "[DEFAULT]\nnodes = {nodename}\norchestrate = no\n\n" +
		"[container#1]\ntype = docker\nimage = busybox\nstart_timeout = 1m\n              \n" +
		"[container#2]\ntype = docker\nimage = busybox\nshared = false\n \n"
	o, err := object.NewSvc(p, object.WithConfigData([]byte(conf)), object.WithVolatile(true))
	require.NoError(t, err)

	v, err := o.Config().Eval(key.New("container#1", "start_timeout"))
	require.NoError(t, err)
	assert.Equal(t, "1m0s", fmt.Sprint(v))
	v, err = o.Config().Eval(key.New("container#2", "shared"))
	require.NoError(t, err)
	assert.Equal(t, false, v)

	alerts, err := o.ValidateConfig(context.Background())
	require.NoError(t, err)
	assert.Empty(t, alerts)
	assert.Empty(t, any(o).(interface{ ValidateResources() xconfig.Alerts }).ValidateResources())
}
