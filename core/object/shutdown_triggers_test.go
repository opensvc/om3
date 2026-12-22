package object

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/hostname"

	_ "github.com/opensvc/om3/v3/drivers/resfsflag"
)

// A shutdown runs the stop triggers of the resources, as a stop does and as
// v2 did. It asked for shutdown triggers, which no keyword sets, and ran
// none: what a stop trigger does was not done on a reboot, nor on a drain.
func TestAShutdownRunsTheStopTriggers(t *testing.T) {
	env := testhelper.Setup(t)
	nodesInfo := fmt.Sprintf(`{%q: {"labels": {}}}`, hostname.Hostname())
	require.NoError(t, os.WriteFile(filepath.Join(env.Root, "var", "nodes_info.json"), []byte(nodesInfo), 0o644))
	cluster.ConfigData.Set(&cluster.Config{Name: "cluster1", Nodes: []string{hostname.Hostname()}})
	ran := filepath.Join(t.TempDir(), "ran")
	script := filepath.Join(t.TempDir(), "trigger")
	require.NoError(t, os.WriteFile(script, []byte("#!/bin/sh\necho $1 >>"+ran+"\nexit ${2:-0}\n"), 0o755))

	newSvc := func(name, triggers string) Svc {
		p, err := naming.ParsePath("test/svc/" + name)
		require.NoError(t, err)
		o, err := NewSvc(p, WithConfigData([]byte(fmt.Sprintf("[DEFAULT]\nnodes = %s\n\n[fs#1]\ntype = flag\n%s", hostname.Hostname(), triggers))))
		require.NoError(t, err)
		return o
	}
	lines := func() []string {
		b, err := os.ReadFile(ran)
		if os.IsNotExist(err) {
			return nil
		}
		require.NoError(t, err)
		return strings.Fields(string(b))
	}

	o := newSvc("all", strings.ReplaceAll("blocking_pre_stop = S blocking_pre\npre_stop = S pre\nblocking_post_stop = S blocking_post\npost_stop = S post\n", "S", script))
	require.NoError(t, o.Shutdown(context.Background()))
	assert.Equal(t, []string{"blocking_pre", "pre", "blocking_post", "post"}, lines())

	// A blocking trigger that fails holds the shutdown, as it holds a stop.
	require.NoError(t, os.Remove(ran))
	o = newSvc("held", strings.ReplaceAll("blocking_pre_stop = S blocking_pre 1\npost_stop = S post\n", "S", script))
	require.Error(t, o.Shutdown(context.Background()))
	assert.Equal(t, []string{"blocking_pre"}, lines())
}
