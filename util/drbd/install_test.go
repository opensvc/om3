package drbd

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The drbd configuration is replaced whole, with its mode, and a write
// failing leaves the file as it was, with no file aside.
func TestWriteConfigFile(t *testing.T) {
	dir := t.TempDir()
	cf := filepath.Join(dir, "r1.res")
	require.NoError(t, os.WriteFile(cf, []byte("old"), 0600))
	require.NoError(t, WriteConfigFile(cf, []byte("new")))
	b, err := os.ReadFile(cf)
	require.NoError(t, err)
	assert.Equal(t, "new", string(b))
	fi, err := os.Stat(cf)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0644), fi.Mode().Perm())

	require.NoError(t, os.Remove(cf))
	require.NoError(t, os.Mkdir(cf, 0755))
	assert.Error(t, WriteConfigFile(cf, []byte("new")), "a directory in the way")
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, entries, 1, "no file left aside")
}

// A configuration drbdadm refuses is not left on the node: the one it replaced
// is put back, or the file removed when there was none.
func TestInstallConfig(t *testing.T) {
	refusal := errors.New("conflicting use of device-minor")
	refuse := func() error { return refusal }
	accept := func() error { return nil }
	cf := filepath.Join(t.TempDir(), "r1.res")

	err := installConfig(cf, []byte("a"), refuse)
	require.ErrorIs(t, err, ErrConfigRefused)
	require.ErrorIs(t, err, refusal)
	assert.NoFileExists(t, cf)

	require.NoError(t, installConfig(cf, []byte("a"), accept))
	require.ErrorIs(t, installConfig(cf, []byte("b"), refuse), ErrConfigRefused)
	b, err := os.ReadFile(cf)
	require.NoError(t, err)
	assert.Equal(t, "a", string(b))

	require.NoError(t, installConfig(cf, []byte("b"), accept))
	b, err = os.ReadFile(cf)
	require.NoError(t, err)
	assert.Equal(t, "b", string(b))
}
