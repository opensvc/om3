package resdiskzpool

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/actioncontext"
	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/statusbus"
	"github.com/opensvc/om3/v3/util/plog"
)

func TestJournal(t *testing.T) {
	_ = New()
}

// A node that never imported the pool, nor cached its devices, lists them
// from the scan of the importable pools before reserving them. An imported
// pool, or one whose devices are cached, is not scanned.
func TestTheDevicesOfAPoolNeverImportedAreScanned(t *testing.T) {
	var written []string
	write := func(l []string) error { written = l; return nil }
	scanned := false
	scan := func() ([]string, error) { scanned = true; return []string{"/dev/sdb", "/dev/sdc"}, nil }
	no := func() (bool, error) { return false, nil }
	yes := func() (bool, error) { return true, nil }

	require.NoError(t, seedSubDevs(no, func() bool { return false }, scan, write, "tank"))
	assert.Equal(t, []string{"/dev/sdb", "/dev/sdc"}, written)

	written, scanned = nil, false
	require.NoError(t, seedSubDevs(yes, func() bool { return false }, scan, write, "tank"))
	assert.False(t, scanned, "imported: the status lists them")
	require.NoError(t, seedSubDevs(no, func() bool { return true }, scan, write, "tank"))
	assert.False(t, scanned, "cached")

	require.NoError(t, seedSubDevs(no, func() bool { return false }, func() ([]string, error) { return nil, nil }, write, "tank"))
	assert.Nil(t, written, "nothing found, nothing cached: the reservation refuses the start")
	err := seedSubDevs(no, func() bool { return false }, func() ([]string, error) { return nil, errors.New("two pools") }, write, "tank")
	assert.ErrorContains(t, err, "scan the devices of the importable pool tank before reserving them: two pools")
}

// fakeObject is the object of a resource under test, its var directory in
// the one of the test.
type fakeObject struct {
	varDir string
}

func (o fakeObject) Log() *plog.Logger                   { return plog.NewDefaultLogger() }
func (o fakeObject) VarDir() string                      { return o.varDir }
func (o fakeObject) ResourceByID(string) resource.Driver { return nil }
func (o fakeObject) ResourcesByDrivergroups([]driver.Group) resource.Drivers {
	return nil
}

// The unprovision destroys the pool on the leader, and on every node when
// the pool is not shared: it is not exported first, which would have the
// destroy import it again, and find it busy with udev probing its zvols. The
// follower of a shared pool, which destroys nothing, exports it.
//
// A pool the unprovision does not destroy is exported on every node, as any
// resource is stopped: the pool recorded not provisioned, or its unprovision
// disabled. Imported by something else since its last status, it was left
// imported, and the unprovision of the disk under it failed, the disk busy.
func TestThePoolTheUnprovisionDestroysIsNotExported(t *testing.T) {
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	script := "#!/bin/sh\necho \"$1\" >>" + calls + "\n[ \"$1\" = status ] && printf '  pool: tank\\n state: ONLINE\\n'\nexit 0\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "zpool"), []byte(script), 0o755))
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))

	yes, no := "true\n", "false\n"
	for _, c := range []struct {
		name           string
		leader, shared bool
		// recorded is the provisioned flag of the resource, none when
		// empty.
		recorded string
		// disabled is unprovision=false.
		disabled  bool
		exported  bool
		destroyed bool
	}{
		{name: "the leader", leader: true, recorded: yes, destroyed: true},
		{name: "the leader of a shared pool", leader: true, shared: true, recorded: yes, destroyed: true},
		{name: "a follower", recorded: yes, destroyed: true},
		{name: "a follower, with no record", destroyed: true},
		{name: "the follower of a shared pool", shared: true, recorded: yes, exported: true},
		{name: "the leader, recorded not provisioned", leader: true, recorded: no, exported: true},
		{name: "the leader of a shared pool, recorded not provisioned", leader: true, shared: true, recorded: no, exported: true},
		{name: "a follower, recorded not provisioned", recorded: no, exported: true},
		{name: "the leader, unprovision disabled", leader: true, recorded: no, disabled: true, exported: true},
		{name: "a follower, unprovision disabled", recorded: no, disabled: true, exported: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			require.NoError(t, os.WriteFile(calls, nil, 0o644))
			r := New().(*T)
			require.NoError(t, r.SetRID("disk#1"))
			r.SetObject(fakeObject{varDir: t.TempDir()})
			r.Name = "tank"
			r.Shared = c.shared
			r.EnableUnprovision = !c.disabled
			if c.recorded != "" {
				require.NoError(t, os.MkdirAll(r.VarDir(), 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(r.VarDir(), "provisioned"), []byte(c.recorded), 0o644))
			}
			// The unprovision of the resource, as the unprovision of
			// its instance runs it.
			ctx := actioncontext.WithProps(context.Background(), actioncontext.Unprovision)
			ctx, stop := statusbus.WithContext(ctx, naming.Path{Namespace: "test", Kind: naming.KindSvc, Name: "zp"})
			defer stop()
			require.NoError(t, resource.Unprovision(ctx, r, c.leader))
			b, err := os.ReadFile(calls)
			require.NoError(t, err)
			assert.Equal(t, c.exported, strings.Contains(string(b), "export"), "zpool runs: %q", b)
			assert.Equal(t, c.destroyed, strings.Contains(string(b), "destroy"), "zpool runs: %q", b)
		})
	}
}
