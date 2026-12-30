//go:build linux

package device

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/util/plog"
)

// The disk is set read-write by then, on a node with no sg3_utils too.
func TestWaitReadyNeedsNoSgTurs(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	dev := New("/dev/null", WithLogger(plog.NewDefaultLogger()))
	require.NoError(t, dev.WaitReady(context.Background()))

	require.NoError(t, os.WriteFile(filepath.Join(dir, "sg_turs"), []byte("#!/bin/sh\nexit 1\n"), 0755))
	require.Error(t, dev.WaitReady(context.Background()))
}
