//go:build linux

package resdiskmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The link v2 left to a kernel name is replaced by one to the name of the
// array, and what is no link is left.
func TestReplaceLink(t *testing.T) {
	p := filepath.Join(t.TempDir(), "dev", "disk.1.0")
	target := "/dev/md/svc1.disk.1"
	require.NoError(t, replaceLink(p, target))
	got, err := os.Readlink(p)
	require.NoError(t, err)
	assert.Equal(t, target, got)
	require.NoError(t, replaceLink(p, target))

	require.NoError(t, os.Remove(p))
	require.NoError(t, os.Symlink("/dev/md127", p))
	require.NoError(t, replaceLink(p, target))
	got, err = os.Readlink(p)
	require.NoError(t, err)
	assert.Equal(t, target, got)

	require.NoError(t, os.Remove(p))
	require.NoError(t, os.WriteFile(p, []byte("a"), 0o600))
	require.Error(t, replaceLink(p, target))
	assert.FileExists(t, p)
}
