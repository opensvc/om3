//go:build linux

package omon

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/claim"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/pubsub"
)

// The status of a namespace configuration follows the objects of the
// namespace, as long as it claims a limit.
func TestNamespaceIssuesFollowTheObjects(t *testing.T) {
	testhelper.Setup(t).InstallFile("../../testdata/nodes_info.json", "var/nodes_info.json")
	reset := func() {
		instance.InitData()
		object.InitData()
	}
	reset()
	bus := pubsub.NewBus(t.Name())
	ctx, cancel := context.WithCancel(context.Background())
	bus.Start(ctx)
	t.Cleanup(func() {
		cancel()
		bus.Wait()
		reset()
	})

	nscfg := naming.NamespaceConfigPath("test")
	write := func(s string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(nscfg.ConfigFile()), 0o755))
		require.NoError(t, os.WriteFile(nscfg.ConfigFile(), []byte(s), 0o600))
	}
	publish := func(p naming.Path, cfg *instance.Config) {
		node := hostname.Hostname()
		instance.ConfigData.Set(p, node, cfg)
		bus.Pub(&msgbus.InstanceConfigUpdated{Path: p, Node: node, Value: *cfg},
			pubsub.Label{"namespace", p.Namespace}, pubsub.Label{"path", p.String()}, pubsub.Label{"node", node})
	}
	web := func(cpu int64) {
		p := naming.Path{Namespace: "test", Kind: naming.KindSvc, Name: "web"}
		publish(p, &instance.Config{Path: p, ActorConfig: &instance.ActorConfig{Claims: map[string]int64{claim.TypeCPU: cpu}}})
	}
	requireIssues := func(overall status.T, issues ...string) {
		t.Helper()
		require.EventuallyWithT(t, func(c *assert.CollectT) {
			v := object.StatusData.GetByPath(nscfg)
			if assert.NotNil(c, v) && assert.NotNil(c, v.Namespace) {
				assert.Equal(c, overall, v.Namespace.Overall)
				assert.Equal(c, issues, v.Namespace.Issues)
			}
		}, 3*namespaceDelay, 20*time.Millisecond)
	}

	write("[claim#1]\ntype = cpu\nlimit = 100%\n")
	cfg := &instance.Config{Path: nscfg}
	instance.ConfigData.Set(nscfg, hostname.Hostname(), cfg)
	require.NoError(t, Start(pubsub.ContextWithBus(ctx, bus), pubsub.WithQueueSize(50), nscfg, *cfg, nil))
	requireIssues(status.NotApplicable)

	web(1500)
	requireIssues(status.Warn, "cpu: 1.5 used, over the limit of 1")
	web(claim.Unbounded)
	requireIssues(status.Warn, "cpu: 1 object has no cap, and escapes the limit of 1")
	web(500)
	requireIssues(status.NotApplicable)

	web(1500)
	requireIssues(status.Warn, "cpu: 1.5 used, over the limit of 1")
	write("[DEFAULT]\n")
	publish(nscfg, cfg)
	requireIssues(status.NotApplicable)
}

// A status with the addresses the instance was last seen with counts nothing
// again: the statuses are far more frequent than the changes of address.
func TestNamespaceWatchArmsOnAnAddressChange(t *testing.T) {
	w := &namespaceWatch{addresses: make(map[instanceID]string)}
	p := naming.Path{Namespace: "test", Kind: naming.KindSvc, Name: "web"}
	armedBy := func(ev any) bool {
		w.timer = nil
		w.onEvent(ev)
		return w.due() != nil
	}
	with := func(ip string) *msgbus.InstanceStatusUpdated {
		v := instance.Status{Resources: instance.ResourceStatuses{"ip#1": resource.Status{Info: map[string]any{"ipaddr": ip}}}}
		return &msgbus.InstanceStatusUpdated{Path: p, Node: "n1", Value: v}
	}
	assert.False(t, armedBy(&msgbus.InstanceStatusUpdated{Path: p, Node: "n1"}), "no address")
	assert.True(t, armedBy(with("10.0.0.1")))
	assert.False(t, armedBy(with("10.0.0.1")))
	assert.True(t, armedBy(with("10.0.0.2")))
	assert.True(t, armedBy(&msgbus.InstanceStatusDeleted{Path: p, Node: "n1"}))
	assert.False(t, armedBy(&msgbus.InstanceStatusDeleted{Path: p, Node: "n1"}))

	var none *namespaceWatch
	assert.Nil(t, none.events())
	assert.Nil(t, none.due())
}
