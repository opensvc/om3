package filesystems

import (
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mkfs.xfs says, on a sparse file and with -N, whether it makes a filesystem
// of a size, without a device: 1MiB is under the minimum of every xfsprogs,
// 16MB before 5.19 and 300MB since, 1GiB above it.
func TestXFSCheckSize(t *testing.T) {
	if _, err := exec.LookPath("mkfs.xfs"); err != nil {
		t.Skip("no mkfs.xfs")
	}
	fs := NewXFS()
	why, err := fs.CheckSize(t.Context(), 1<<20, nil)
	require.NoError(t, err)
	assert.NotEmpty(t, why, "a 1MiB xfs is refused, with the reason of mkfs.xfs")
	why, err = fs.CheckSize(t.Context(), 1<<30, nil)
	require.NoError(t, err)
	assert.Empty(t, why, "a 1GiB xfs is made")
}
