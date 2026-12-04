package resdiskrados

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/drivers/arrayceph"
	"github.com/opensvc/om3/v3/util/command"
)

// A rbd command asking the cluster waits for its monitors the connect timeout
// of its kind, a query less than an action. A command that could not connect
// marks the cluster unreachable, and the next commands asking it fail at once
// rather than wait as long, while the commands acting on the node alone, as
// listing and unmapping the devices, still run.
func TestAClusterNotAnsweringIsNotAskedAgain(t *testing.T) {
	r := &T{}
	t.Cleanup(func() { unreachableClusters.Delete(r.clusterKey()) })

	args, err := r.rbdArgs(mountTimeoutQuery)
	require.NoError(t, err)
	assert.Equal(t, []string{"--client_mount_timeout", "5"}, args)
	args, err = r.rbdArgs(mountTimeoutAction)
	require.NoError(t, err)
	assert.Equal(t, []string{"--client_mount_timeout", "10"}, args)

	cmd := command.New(
		command.WithName("sh"),
		command.WithVarArgs("-c", "echo \"rbd: couldn't connect to the cluster!\" >&2; exit 110"),
		command.WithIgnoredExitCodes(110),
		r.watchConnect(),
	)
	require.NoError(t, cmd.Run())

	_, err = r.rbdArgs(mountTimeoutQuery)
	assert.ErrorContains(t, err, "did not answer a previous command within the connect timeout")
	_, err = r.rbdLocalArgs()
	assert.NoError(t, err, "the commands acting on the node alone still run")
}

// The error of a rbd command that could not connect to the cluster says so,
// rbd exiting 110, rather than the exit code alone. Another error is left as
// it is.
func TestTheErrorOfACommandNotConnectedSaysSo(t *testing.T) {
	notConnected := command.New(command.WithName("sh"), command.WithVarArgs("-c", "exit 110")).Run()
	require.Error(t, notConnected)
	assert.ErrorContains(t, rbdError(notConnected), "couldn't connect to the ceph cluster within the connect timeout")

	other := command.New(command.WithName("sh"), command.WithVarArgs("-c", "exit 2")).Run()
	require.Error(t, other)
	assert.NotContains(t, rbdError(other).Error(), "couldn't connect")
	assert.NoError(t, rbdError(nil))
}

// A disk on a ceph array reaches the cluster of the array, from the
// namespace of its object, and neither the keyring nor the configuration a
// keyword names.
func TestADiskOnAnArrayReachesItsCluster(t *testing.T) {
	prev := connectArray
	t.Cleanup(func() { connectArray = prev })
	var asked []string
	connectArray = func(ref string, reader naming.Path) (*arrayceph.Conn, error) {
		asked = append(asked, reader.String()+" "+ref)
		return &arrayceph.Conn{Monitors: []string{"10.0.0.1"}, ClientID: "tenant1", Keyring: "/run/k"}, nil
	}
	p, err := naming.ParsePath("ns1/vol/v1")
	require.NoError(t, err)
	r := &T{Array: "ns1/array/ceph1", Path: p}
	args, err := r.rbdLocalArgs()
	require.NoError(t, err)
	assert.Equal(t, []string{"--conf", "/dev/null", "--mon_host", "10.0.0.1", "--id", "tenant1", "--keyring", "/run/k"}, args)
	assert.Equal(t, []string{"ns1/vol/v1 ns1/array/ceph1"}, asked)
	assert.Equal(t, "ns1 ns1/array/ceph1", r.clusterKey())

	r = &T{Array: "ns1/array/ceph1", Path: p, Config: "from ./cfg/ceph key ceph.conf"}
	_, err = r.rbdLocalArgs()
	assert.ErrorContains(t, err, "unset keyring and config")
	assert.ErrorContains(t, r.PreMove(context.Background(), "n2"), "mapped on n2 by its start there")
}
