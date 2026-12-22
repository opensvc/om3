package zfs

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/opensvc/om3/v3/util/plog"
)

// A negative number of retries is no retry: the destroy still runs once.
// It ran no command and reported the pool or the volume destroyed.
func TestDestroyWithNegativeBusyRetriesRunsOnce(t *testing.T) {
	t.Run("pool", func(t *testing.T) {
		count := fakeZpool(t, "fail")
		pool := Pool{Name: "tank", Log: plog.NewDefaultLogger()}
		assert.Error(t, pool.Destroy(PoolDestroyWithBusyRetries(-1)), "a pool not destroyed is reported destroyed")
		assert.Equal(t, 1, runs(t, count))
	})
	t.Run("vol", func(t *testing.T) {
		count := fakeZfs(t, "fail")
		vol := Vol{Name: "tank/vol", Log: plog.NewDefaultLogger()}
		assert.Error(t, vol.Destroy(VolDestroyWithBusyRetries(-1)), "a volume not destroyed is reported destroyed")
		assert.Equal(t, 1, runs(t, count))
	})
}
