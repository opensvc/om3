package zfs

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/util/plog"
)

// fakeZpool puts on the PATH a zpool answering the destroys from the lines
// of answers, one a run, as "busy", "fail" or "ok", and returns the file
// counting the runs.
func fakeZpool(t *testing.T, answers ...string) string {
	t.Helper()
	dir := t.TempDir()
	count := filepath.Join(dir, "count")
	script := "#!/bin/sh\nn=$(cat " + count + " 2>/dev/null || echo 0)\nn=$((n+1))\necho $n >" + count + "\ncase $n in\n"
	for i, answer := range answers {
		script += strconv.Itoa(i+1) + ") "
		switch answer {
		case "busy":
			script += "echo \"cannot destroy '$3': pool is busy\" >&2; exit 1;;\n"
		case "fail":
			script += "echo \"cannot open '$3': no such pool\" >&2; exit 1;;\n"
		default:
			script += "exit 0;;\n"
		}
	}
	script += "esac\nexit 0\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "zpool"), []byte(script), 0755))
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return count
}

// A pool just imported is busy while udev probes the zvols it holds: its
// destroy is tried again, and a destroy failing otherwise is not.
func TestPoolDestroyRetriesABusyPool(t *testing.T) {
	was := poolDestroyBusyDelay
	poolDestroyBusyDelay = 0
	t.Cleanup(func() { poolDestroyBusyDelay = was })
	pool := Pool{Name: "tank", Log: plog.NewDefaultLogger()}

	count := fakeZpool(t, "ok")
	assert.NoError(t, pool.Destroy(PoolDestroyWithForce()))
	assert.Equal(t, 1, runs(t, count))

	count = fakeZpool(t, "busy", "busy", "ok")
	assert.NoError(t, pool.Destroy(PoolDestroyWithForce(), PoolDestroyWithBusyRetries(3)), "a busy pool is destroyed once released")
	assert.Equal(t, 3, runs(t, count))

	count = fakeZpool(t, "busy", "busy", "busy")
	assert.Error(t, pool.Destroy(PoolDestroyWithBusyRetries(2)), "a pool busy past the retries is not destroyed")
	assert.Equal(t, 3, runs(t, count))

	count = fakeZpool(t, "busy")
	assert.Error(t, pool.Destroy(), "with no retry, busy is an error")
	assert.Equal(t, 1, runs(t, count))

	count = fakeZpool(t, "fail")
	assert.Error(t, pool.Destroy(PoolDestroyWithBusyRetries(3)), "a destroy failing is an error")
	assert.Equal(t, 1, runs(t, count), "and not tried again")
}
