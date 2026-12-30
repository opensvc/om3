//go:build linux

package blkdiscard

import (
	"context"
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Discard discards the extents of the block device path. A device in use, as a
// mounted one, is refused.
func Discard(ctx context.Context, path string, l []Extent) error {
	f, err := os.OpenFile(path, os.O_WRONLY|unix.O_EXCL, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	for _, x := range l {
		if err := ctx.Err(); err != nil {
			return err
		}
		arg := [2]uint64{uint64(x.Offset), uint64(x.Length)}
		if _, _, errno := unix.Syscall(unix.SYS_IOCTL, f.Fd(), unix.BLKDISCARD, uintptr(unsafe.Pointer(&arg))); errno != 0 {
			return fmt.Errorf("%s: discard %d bytes at %d: %w", path, x.Length, x.Offset, errno)
		}
	}
	return nil
}
