package filesystems

import (
	"context"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

var (
	_ IsFormateder = (*XFS)(nil)
	_ MKFSer       = (*XFS)(nil)

	_ IsFormateder = (*Ext2)(nil)
	_ MKFSer       = (*Ext2)(nil)

	_ IsFormateder = (*Ext3)(nil)
	_ MKFSer       = (*Ext3)(nil)

	_ IsFormateder = (*Ext4)(nil)
	_ MKFSer       = (*Ext4)(nil)

	_ IsFormateder = (*Ext2)(nil)
	_ MKFSer       = (*Ext2)(nil)

	_ IsFormateder = (*Ext2)(nil)
	_ MKFSer       = (*Ext2)(nil)
)

func TestFS(t *testing.T) {
	// Ensure interfaces are implemented
}

// A bind mount is an option of mount, not a filesystem of the kernel: its
// types were reported unusable on every node.
func TestIsCapableOfBindMounts(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("bind mounts are a linux feature")
	}
	ctx := context.Background()
	require.True(t, IsCapable(ctx, "bind"))
	require.True(t, IsCapable(ctx, "none"))
	require.False(t, IsCapable(ctx, "lofs"), "the loopback mount of solaris")
}
