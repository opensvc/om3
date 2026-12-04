package object

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/actioncontext"
	"github.com/opensvc/om3/v3/core/actionresdeps"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/testhelper"
)

// conflicting is a resource of the object a provision finds something else
// holding what it would take.
type conflicting struct {
	resource.Driver
}

func (t conflicting) ProvisionConflicts(context.Context) []string {
	return []string{"held by something else"}
}

func newPreflightTestActor(t *testing.T) *actor {
	t.Helper()
	testhelper.Setup(t)
	_, err := SetClusterConfig()
	require.NoError(t, err)
	p, _ := naming.ParsePath("test/svc/svc1")
	o, err := NewSvc(p, WithConfigData([]byte(`
[fs#1]
type = flag

[fs#2]
type = flag

[app#1]
type = forking
start = /bin/true
`)))
	require.NoError(t, err)
	a := &o.actor
	l := make(resource.Drivers, 0)
	for _, r := range a.Resources() {
		if r.RID() == "fs#1" || r.RID() == "fs#2" {
			l = append(l, conflicting{Driver: r})
		} else {
			l = append(l, r)
		}
	}
	a.resources = l
	// A driver, as the ip of a netns its container, registers what its
	// start needs.
	a.actionResourceDeps.Register(actionresdeps.Dep{Action: "start", A: "app#1", B: "fs#2"})
	return a
}

func provisionContext(rid string) context.Context {
	ctx := actioncontext.WithProps(context.Background(), actioncontext.Provision)
	return actioncontext.WithRID(ctx, rid)
}

// The provision preflight checks the resources the action selects, and the
// ones they depend on: "om <obj> volume provision" was refused for a
// filesystem of the object it does not provision.
func TestTheProvisionPreflightChecksTheSelection(t *testing.T) {
	a := newPreflightTestActor(t)

	err := a.lockedProvisionPreflight(provisionContext(""), preflightAll)
	require.ErrorIs(t, err, ErrProvisionConflict)
	assert.ErrorContains(t, err, "fs#1")
	assert.ErrorContains(t, err, "fs#2")

	err = a.lockedProvisionPreflight(provisionContext("fs#1"), preflightAll)
	require.ErrorIs(t, err, ErrProvisionConflict)
	assert.NotContains(t, err.Error(), "fs#2", "fs#2 is not selected")

	err = a.lockedProvisionPreflight(provisionContext("app#1"), preflightAll)
	require.ErrorIs(t, err, ErrProvisionConflict, "fs#2 is a dependency of the provision of app#1")
	assert.NotContains(t, err.Error(), "fs#1")
}

// A provision of a resource the object does not have is refused before its
// preflight, which would check nothing of it, and would refuse the provision
// for what it finds of the other resources selected.
func TestAProvisionOfAMissingResourceIsRefused(t *testing.T) {
	a := newPreflightTestActor(t)
	ctx := actioncontext.WithRID(context.Background(), "fs#1,fs#9")
	err := a.Provision(ctx)
	require.ErrorContains(t, err, "resource does not exist: fs#9")
	assert.NotErrorIs(t, err, ErrProvisionConflict)
}

// sharedVG is a shared resource whose preflight finds the volume group of
// its name on the shared storage, and its mount point busy on the node.
type sharedVG struct {
	resource.Driver
}

func (t sharedVG) IsShared() bool { return true }

func (t sharedVG) ProvisionConflicts(ctx context.Context) []string {
	l := []string{"a filesystem is mounted on /srv/svc1"}
	if !resource.PeerRecorded(ctx) {
		l = append(l, "volume group vg1 exists")
	}
	return l
}

// On a node the object was extended to, the shared volume group the leader
// made is the resource itself when a peer instance records it: the preflight
// leaves out what is about it, and keeps what is about the node. With no
// peer record, or no peer state read, it is refused as something else's.
func TestAPeerRecordVouchesForASharedResource(t *testing.T) {
	a := newPreflightTestActor(t)
	l := make(resource.Drivers, 0)
	for _, r := range a.Resources() {
		if r.RID() == "fs#1" {
			r = sharedVG{Driver: r.(conflicting).Driver}
		}
		l = append(l, r)
	}
	a.resources = l
	prev := peerRecordedResources
	t.Cleanup(func() { peerRecordedResources = prev })
	peersSay := func(m map[string]bool, err error) {
		peerRecordedResources = func(context.Context, naming.Path) (map[string]bool, error) { return m, err }
	}

	peersSay(map[string]bool{"fs#1": true}, nil)
	err := a.lockedProvisionPreflight(provisionContext("fs#1"), preflightShared)
	require.ErrorIs(t, err, ErrProvisionConflict)
	assert.ErrorContains(t, err, "fs#1: a filesystem is mounted on /srv/svc1", "about the node")
	assert.NotContains(t, err.Error(), "vg1 exists", "the one the leader made")

	for _, tc := range []struct {
		name  string
		peers map[string]bool
		err   error
	}{
		{"no peer records it", map[string]bool{"fs#2": true}, nil},
		{"the peer states are not read", nil, errors.New("daemon down")},
	} {
		peersSay(tc.peers, tc.err)
		err := a.lockedProvisionPreflight(provisionContext("fs#1"), preflightShared)
		require.ErrorIs(t, err, ErrProvisionConflict, tc.name)
		assert.ErrorContains(t, err, "fs#1: volume group vg1 exists", tc.name)
	}
}

// The resources a peer vouches for are the ones the instances of the object
// on the other nodes record, a provision having made them there.
func TestRecordedByPeers(t *testing.T) {
	p, _ := naming.ParsePath("test/svc/svc1")
	item := func(node, object string, recorded map[string]bool) api.InstanceItem {
		st := instance.Status{Resources: make(instance.ResourceStatuses)}
		for rid, v := range recorded {
			st.Resources[rid] = resource.Status{IsProvisioned: resource.ProvisionStatus{State: provisioned.True, Recorded: v}}
		}
		return api.InstanceItem{Meta: api.InstanceMeta{Node: node, Object: object}, Data: api.Instance{Status: &st}}
	}
	m := recordedByPeers(api.InstanceItems{
		item("n1", "test/svc/svc1", map[string]bool{"disk#1": true, "fs#1": false}),
		item("n2", "test/svc/svc1", map[string]bool{"disk#2": true}),
		item("n3", "test/svc/other", map[string]bool{"disk#3": true}),
		{Meta: api.InstanceMeta{Node: "n4", Object: "test/svc/svc1"}},
	}, p, "n2")
	assert.Equal(t, map[string]bool{"disk#1": true}, m, "not the local node's, not another object's")
}
