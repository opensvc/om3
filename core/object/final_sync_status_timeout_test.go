package object_test

import (
	"context"
	"os"
	"path/filepath"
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

// slowFinalSync is a sync driver that replicates to every node, and whose
// update lasts longer than the post_action_status_timeout of the test
// object.
type slowFinalSync struct {
	resource.T
	resource.Restart
	id driver.ID
}

func (t *slowFinalSync) DriverID() driver.ID               { return t.id }
func (t *slowFinalSync) Label(context.Context) string      { return "slow final sync" }
func (t *slowFinalSync) Status(context.Context) status.T   { return status.Up }
func (t *slowFinalSync) Manifest() *manifest.T             { return manifest.New(t.id, t) }
func (t *slowFinalSync) FinalSyncsTo(nodename string) bool { return true }
func (t *slowFinalSync) Start(ctx context.Context) error   { return nil }
func (t *slowFinalSync) Stop(ctx context.Context) error    { return nil }
func (t *slowFinalSync) Provisioned(context.Context) (provisioned.T, error) {
	return provisioned.NotApplicable, nil
}
func (t *slowFinalSync) Update(ctx context.Context) error {
	time.Sleep(1500 * time.Millisecond)
	return nil
}

// The status evaluation that closes a stop has the whole
// post_action_status_timeout, counted after the final sync of the stop.
// Counted before, a final sync longer than post_action_status_timeout left
// no time to the evaluation: no status was written, and the stop of a
// switch failed.
func TestTheFinalSyncDoesNotUseThePostActionStatusTimeout(t *testing.T) {
	testhelper.Setup(t)
	id := driver.NewID(driver.GroupSync, "testslowfinalsync")
	driver.Register(id, func() resource.Driver { return &slowFinalSync{id: id} })
	t.Cleanup(func() { driver.Unregister(id) })
	clusterConfig := cluster.Config{Name: "cluster1"}
	clusterConfig.SetSecret("9ceab2da-a126-4187-83f2-4900da8a6825")
	cluster.ConfigData.Set(&clusterConfig)
	p, err := naming.ParsePath("test/svc/finalsync")
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(p.ConfigFile()), 0o755))
	conf := "[DEFAULT]\npost_action_status_timeout = 1s\n\n[sync#1]\ntype = testslowfinalsync\n"
	require.NoError(t, os.WriteFile(p.ConfigFile(), []byte(conf), 0o644))
	o, err := object.NewSvc(p)
	require.NoError(t, err)

	begin := time.Now()
	ctx := actioncontext.WithSyncTo(context.Background(), []string{"node2"})
	require.NoError(t, o.Stop(ctx), "the stop and its closing status evaluation")
	written, err := instance.LoadStatusFile(filepath.Join(p.VarDir(), "status.json"))
	require.NoError(t, err)
	assert.True(t, written.UpdatedAt.After(begin), "the status is written after the final sync")
}
