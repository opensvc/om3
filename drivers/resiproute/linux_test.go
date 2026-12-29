//go:build linux

package resiproute

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/util/plog"
)

type fakeObject struct {
	container resource.Driver
}

func (o fakeObject) Log() *plog.Logger                   { return plog.NewDefaultLogger() }
func (o fakeObject) VarDir() string                      { return "" }
func (o fakeObject) ResourceByID(string) resource.Driver { return o.container }
func (o fakeObject) ResourcesByDrivergroups([]driver.Group) resource.Drivers {
	return nil
}

// fakeContainer is a container having its network namespace at path.
type fakeContainer struct {
	T
	path string
}

func (t *fakeContainer) NetNSPath(context.Context) (string, error) { return t.path, nil }

// A container stopped has no network namespace, and the route went with it: the
// stop, and the unprovision, of the service failed on it.
func TestStopWithNoNetworkNamespace(t *testing.T) {
	ctx := context.Background()
	newT := func(path string) *T {
		o := &T{NetNS: "container#0", To: "192.0.2.0/24", Gateway: "10.22.0.1"}
		require.NoError(t, o.SetRID("ip#1"))
		o.SetObject(fakeObject{container: &fakeContainer{path: path}})
		return o
	}
	require.NoError(t, newT("").Stop(ctx))
	require.ErrorContains(t, newT("").Start(ctx), "container#0 has no network namespace")

	gone := filepath.Join(t.TempDir(), "gone")
	require.NoError(t, newT(gone).Stop(ctx), "the container stopped since")
	require.Error(t, newT(gone).Start(ctx))

	file := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(file, nil, 0600))
	require.Error(t, newT(file).Stop(ctx), "no namespace, for another reason")
}
