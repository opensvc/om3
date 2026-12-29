package filesystems

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"

	"github.com/opensvc/om3/v3/util/command"
	"github.com/opensvc/om3/v3/util/device"
	"github.com/opensvc/om3/v3/util/findmnt"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/xmap"
)

type (
	T struct {
		fsType        string
		isNetworked   bool
		isReadOnly    bool
		isMultiDevice bool
		isFileBacked  bool
		isVirtual     bool
		log           *plog.Logger
	}

	subDeviceLister interface {
		SubDevices(context.Context) device.L
	}

	I interface {
		String() string
		Type() string
		IsZero() bool
		IsNetworked() bool
		IsReadOnly() bool
		IsVirtual() bool
		IsFileBacked() bool
		IsMultiDevice() bool
		Mount(context.Context, string, string, string) error
		MountNoCanonicalize(context.Context, string, string, string) error
		Umount(context.Context, string) error
		UmountNoFollow(context.Context, string) error
		KillUsers(context.Context, string) error
		Log() *plog.Logger
		SetLog(*plog.Logger)
	}
	FSCKer interface {
		FSCK(context.Context, string) error
	}
	CanFSCKer interface {
		CanFSCK() error
	}
	IsFormateder interface {
		IsFormated(context.Context, string) (bool, error)
	}
	IsCapabler interface {
		IsCapable() bool
	}
	MKFSer interface {
		MKFS(context.Context, string, []string) error
	}

	// SizeChecker is implemented by a filesystem whose mkfs refuses a
	// device too small, which it can tell before the device exists: the
	// minimum depends on the version of the tools of the node, as xfs
	// asking 300MB since xfsprogs 5.19. It returns why a filesystem of size
	// bytes, made with the mkfs options args, can not be made on the node,
	// or "" when it can.
	SizeChecker interface {
		CheckSize(ctx context.Context, size int64, args []string) (string, error)
	}

	// Grower is implemented by a filesystem that can be made larger in place,
	// to fill the device it sits on. The device is enlarged first, so the
	// filesystem is only ever asked to take up what is already there.
	Grower interface {
		Grow(ctx context.Context, dev, mountPoint string) error
	}

	// SizeOnDevicer is implemented by a filesystem that says the size it
	// takes up of its device, which a grow may leave short of the device.
	SizeOnDevicer interface {
		SizeOnDevice(ctx context.Context, dev string) (int64, error)
	}

	// SelfSizer is implemented by a filesystem that holds its own size rather
	// than taking the size of a device under it. A tmpfs is told how large to
	// be, and has nothing below it to enlarge first, so it is resized in one
	// step and in either direction.
	SelfSizer interface {
		SetSize(ctx context.Context, mountPoint string, size int64) error
	}
)

var (
	availTypesCache availTypesM
	db              = make(map[string]any)

	ErrNotImplemented = errors.New("not implemented")
)

func init() {
	registerFS(NewTMPFS())
	registerFS(&T{fsType: "rpc_pipefs", isVirtual: true, isReadOnly: true})
	registerFS(&T{fsType: "none", isFileBacked: true})
	registerFS(&T{fsType: "bind", isFileBacked: true})
	registerFS(&T{fsType: "lofs", isFileBacked: true})
	registerFS(&T{fsType: "vfat"})
	registerFS(&T{fsType: "reiserfs"})
	registerFS(&T{fsType: "jfs"})
	registerFS(&T{fsType: "jfs2"})
	registerFS(&T{fsType: "bfs"})
	registerFS(&T{fsType: "msdos"})
	registerFS(&T{fsType: "ufs"})
	registerFS(&T{fsType: "ufs2"})
	registerFS(&T{fsType: "minix"})
	registerFS(&T{fsType: "xia"})
	registerFS(&T{fsType: "umsdos"})
	registerFS(&T{fsType: "hpfs"})
	registerFS(&T{fsType: "ntfs"})
	registerFS(&T{fsType: "reiserfs4"})
	registerFS(&T{fsType: "vxfs"})
	registerFS(&T{fsType: "hfs"})
	registerFS(&T{fsType: "hfsplus"})
	registerFS(&T{fsType: "qnx4"})
	registerFS(&T{fsType: "ocfs"})
	registerFS(&T{fsType: "ocfs2"})
	registerFS(&T{fsType: "nilfs"})
	registerFS(&T{fsType: "jffs"})
	registerFS(&T{fsType: "jffs2"})
	registerFS(&T{fsType: "tux3"})
	registerFS(&T{fsType: "f2fs"})
	registerFS(&T{fsType: "logfs"})
	registerFS(&T{fsType: "gfs"})
	registerFS(&T{fsType: "gfs2"})
	registerFS(&T{fsType: "nfs", isNetworked: true})
	registerFS(&T{fsType: "nfs4", isNetworked: true})
	registerFS(&T{fsType: "smbfs", isNetworked: true})
	registerFS(&T{fsType: "cifs", isNetworked: true})
	registerFS(&T{fsType: "9pfs", isNetworked: true})
	registerFS(&T{fsType: "gpfs", isNetworked: true})
	registerFS(&T{fsType: "afs", isNetworked: true})
	registerFS(&T{fsType: "ncpfs", isNetworked: true})
	registerFS(&T{fsType: "glusterfs", isNetworked: true})
	registerFS(&T{fsType: "cephfs", isNetworked: true})
}

func registerFS(fs I) {
	db[fs.Type()] = fs
}

func (t T) String() string {
	return t.fsType
}

func (t T) Type() string {
	return t.fsType
}

func (t T) IsZero() bool {
	return t.fsType == ""
}

func (t T) IsNetworked() bool {
	return t.isNetworked
}

func (t T) IsReadOnly() bool {
	return t.isReadOnly
}

func (t T) IsVirtual() bool {
	return t.isVirtual
}

func (t T) IsFileBacked() bool {
	return t.isFileBacked
}

func (t T) IsMultiDevice() bool {
	return t.isMultiDevice
}

func (t T) Log() *plog.Logger {
	return t.log
}

func (t *T) SetLog(log *plog.Logger) {
	t.log = log
}

// IsCapable says the node can mount the filesystems of type t.
//
// The bind and none types are not ones the kernel knows, in its list of
// filesystems or as a module: they mount a directory or a file at another
// place, by a mount option every linux has.
func IsCapable(ctx context.Context, t string) bool {
	switch t {
	case "bind", "none":
		return runtime.GOOS == "linux"
	}
	fs := FromType(t)
	if i, ok := fs.(IsCapabler); ok {
		if !i.IsCapable() {
			return false
		}
	}
	if !availTypes().Has(t) && !hasKMod(ctx, t) {
		return false
	}
	return true
}

func CanFSCK(fs any) error {
	if i, ok := fs.(CanFSCKer); !ok {
		return nil
	} else {
		return i.CanFSCK()
	}
}

func HasFSCK(fs any) bool {
	_, ok := fs.(FSCKer)
	return ok
}

func DevicesFSCK(ctx context.Context, fs any, dl subDeviceLister) error {
	i, ok := fs.(FSCKer)
	if !ok {
		return nil
	}
	devices := dl.SubDevices(ctx)
	for _, dev := range devices {
		devPath := dev.Path()

		// If the device is mounted anywhere, no need to fsck.
		// This avoids the exitcode 8 returned by e2fsck on a filesystem with
		// an active bind mounted file.
		if v, err := findmnt.HasDev(ctx, devPath); err != nil {
			return err
		} else if v {
			continue
		}

		if err := i.FSCK(ctx, devPath); err != nil {
			return err
		}
	}
	return nil
}

func DevicesFormated(ctx context.Context, fs any, dl subDeviceLister) (bool, error) {
	i, ok := fs.(IsFormateder)
	if !ok {
		return false, fmt.Errorf("isFormated: %w", ErrNotImplemented)
	}
	devices := dl.SubDevices(ctx)
	if len(devices) == 0 {
		return false, errors.New("no devices")
	}
	for _, dev := range devices {
		_, err := dev.Stat()
		if errors.Is(err, os.ErrNotExist) {
			// Return an error so the false is not cached.
			// The test will be executed again until the device appears.
			return false, err
		}
		v, err := i.IsFormated(ctx, dev.Path())
		if err != nil {
			return false, err
		}
		if !v {
			return false, nil
		}
	}
	return true, nil
}

func FromType(s string) I {
	if t, ok := db[s]; ok {
		return t.(I)
	}
	return &T{}
}

func Types() []string {
	return xmap.Keys(db)
}

type availTypesM map[string]any

func (m availTypesM) Has(s string) bool {
	if m == nil {
		return false
	}
	_, ok := m[s]
	return ok
}

func hasKMod(ctx context.Context, s string) bool {
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("modinfo"),
		command.WithVarArgs(s),
	)
	if err := cmd.Run(); err != nil {
		return false
	}
	return true
}

func availTypes() availTypesM {
	if availTypesCache != nil {
		return availTypesCache
	}
	m := make(availTypesM)
	f, err := os.Open("/proc/filesystems")
	if err != nil {
		return m
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		s := scanner.Text()
		fields := strings.Fields(s)
		n := len(fields)
		s = fields[n-1]
		if s != "" {
			m[s] = nil
		}
	}
	availTypesCache = m
	return m
}
