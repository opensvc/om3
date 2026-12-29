package resdiskloop

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/google/uuid"

	"github.com/opensvc/om3/v3/core/actionrollback"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/drivers/resdisk"
	"github.com/opensvc/om3/v3/util/device"
	"github.com/opensvc/om3/v3/util/df"
	"github.com/opensvc/om3/v3/util/file"
	"github.com/opensvc/om3/v3/util/loop"
	"github.com/opensvc/om3/v3/util/sizeconv"
)

type (
	T struct {
		resdisk.T
		File     string    `json:"file"`
		Size     *int64    `json:"size"`
		ObjectID uuid.UUID `json:"object_id"`
	}
)

func New() resource.Driver {
	t := &T{}
	return t
}

func (t *T) loop() *loop.T {
	l := loop.New(
		loop.WithLogger(t.Log()),
	)
	return l
}

func (t *T) isUp(ctx context.Context, lo *loop.T) (bool, error) {
	return lo.FileExists(ctx, t.File)
}

func (t *T) Start(ctx context.Context) error {
	lo := t.loop()
	isUp, err := t.isUp(ctx, lo)
	if err != nil {
		return err
	}
	if isUp {
		stat, err := os.Stat(t.File)
		if err != nil {
			return err
		}
		if stat.Size() == 0 {
			return fmt.Errorf("%s exists but is empty", t.File)
		}
		t.Log().Infof("%s is already setup", t.Label(ctx))
		return t.linkDevice(ctx, lo)
	}
	if err := t.autoProvision(ctx); err != nil {
		return err
	}
	if err := lo.Add(ctx, t.File); err != nil {
		return err
	}
	actionrollback.Register(ctx, func(ctx context.Context) error {
		return t.detach(ctx, lo)
	})
	return t.linkDevice(ctx, lo)
}

// linkDevice makes the link to the loop device the file is set up with.
func (t *T) linkDevice(ctx context.Context, lo *loop.T) error {
	entry, err := lo.FileGet(ctx, t.File)
	if err != nil {
		return err
	}
	if entry == nil {
		return fmt.Errorf("%s has no loop device", t.File)
	}
	return t.link(ctx, lo, entry.Name)
}

// detach removes the link then the loop device: the other way round, an
// interruption would leave the link to a /dev/loopN free for another file. The
// link is made again when the device stays.
func (t *T) detach(ctx context.Context, lo *loop.T) error {
	entry, err := lo.FileGet(ctx, t.File)
	if err != nil {
		return err
	}
	if entry == nil {
		return nil
	}
	linked := t.isLinked(entry.Name)
	if !linked {
		// The file may have been given another device by hand.
		if err := t.unlinkGone(ctx, lo); err != nil {
			t.Log().Warnf("%s", err)
		}
	} else if err := t.unlink(entry.Name); err != nil {
		return err
	}
	if err := lo.Delete(ctx, entry.Name); err != nil {
		if linked {
			if linkErr := t.link(ctx, lo, entry.Name); linkErr != nil {
				t.Log().Warnf("link the loop device not deleted: %s", linkErr)
			}
		}
		return err
	}
	return nil
}

func (t *T) Stop(ctx context.Context) error {
	lo := t.loop()
	if v, err := t.isUp(ctx, lo); err != nil {
		return err
	} else if !v {
		t.Log().Infof("%s is already down", t.Label(ctx))
		if err := t.unlinkGone(ctx, lo); err != nil {
			t.Log().Warnf("%s", err)
		}
	} else if err := t.detach(ctx, lo); err != nil {
		return err
	}
	if err := t.autoUnprovision(ctx); err != nil {
		return err
	}
	return nil
}

func (t *T) Status(ctx context.Context) status.T {
	lo := t.loop()
	loInfo, err := lo.FileGet(ctx, t.File)
	if err != nil {
		t.StatusLog().Warn("%s", err)
		return status.Undef
	}
	if loInfo == nil {
		return status.Down
	}
	stat, err := os.Stat(t.File)
	if err != nil {
		t.StatusLog().Warn("backend file deleted")
		return status.Warn
	}
	if stat.Size() == 0 {
		t.StatusLog().Warn("file exists but is empty")
		return status.Warn
	}
	return status.Up
}

func (t *T) fileExists() (os.FileInfo, error) {
	info, err := os.Stat(t.File)
	switch {
	case os.IsNotExist(err):
		return nil, nil
	case file.IsNotDir(err):
		return nil, nil
	case err != nil:
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil
	}
	return info, nil
}

func (t *T) Provisioned(ctx context.Context) (provisioned.T, error) {
	stat, err := t.fileExists()
	if err != nil {
		return provisioned.Undef, err
	}
	if stat == nil {
		return provisioned.False, nil
	}
	return provisioned.True, nil
}

// Label implements Label from resource.Driver interface,
// it returns a formatted short description of the Resource
// PoolCharge implements resource.PoolCharger. A loop file takes its size of
// the directory it is created in.
func (t *T) PoolCharge() (string, int64) {
	if t.Size == nil || t.File == "" {
		return "", 0
	}
	return filepath.Dir(t.File), *t.Size
}

func (t *T) Label(_ context.Context) string {
	return t.File
}

func (t *T) Info(ctx context.Context) (resource.InfoKeys, error) {
	m := resource.InfoKeys{
		{Key: "file", Value: t.File},
	}
	if p := t.linkPath(); p != "" {
		m = append(m, resource.InfoKey{Key: "link", Value: p})
	}
	return m, nil
}

func (t *T) isVolatile(ctx context.Context) bool {
	return df.HasTypeMount(ctx, "tmpfs", t.File)
}

// autoProvision provisions the loop on start if the backing file is
// hosted on a tmpfs
func (t *T) autoProvision(ctx context.Context) error {
	if !t.isVolatile(ctx) {
		return nil
	}
	stat, err := t.fileExists()
	if err != nil {
		return err
	}
	if stat != nil {
		if err := t.removeEmptyBackendFile(ctx); err != nil {
			return err
		}
	}
	return t.provision(ctx)
}

// autoUnprovision unprovisions the loop on stop if the backing file is
// hosted on a tmpfs
func (t *T) autoUnprovision(ctx context.Context) error {
	if stat, err := t.fileExists(); err != nil {
		return err
	} else if stat == nil {
		return nil
	}
	if !t.isVolatile(ctx) {
		return nil
	}
	return t.unprovision(ctx)
}

func (t *T) removeEmptyBackendFile(ctx context.Context) error {
	lo := t.loop()
	if err := lo.Delete(ctx, t.File); err != nil {
		return err
	}
	t.Log().Infof("remove empty existing file %s", t.File)
	if err := os.Remove(t.File); err != nil {
		return err
	}
	return nil
}

func (t *T) ProvisionAsLeader(ctx context.Context) error {
	if stat, err := t.fileExists(); err != nil {
		return err
	} else if stat != nil {
		if stat.Size() == 0 {
			if err := t.removeEmptyBackendFile(ctx); err != nil {
				return err
			}
		}
	}
	return t.provision(ctx)
}

func (t *T) UnprovisionAsLeader(ctx context.Context) error {
	if stat, err := t.fileExists(); err != nil {
		return err
	} else if stat == nil {
		return nil
	}
	return t.unprovision(ctx)
}

func (t *T) provisionDir(ctx context.Context) error {
	dir := filepath.Dir(t.File)
	if v, err := file.ExistsAndDir(dir); err != nil {
		return err
	} else if v {
		return nil
	}
	t.Log().Infof("create dir %s", dir)
	if err := os.MkdirAll(dir, os.ModePerm); err != nil {
		return err
	}
	actionrollback.Register(ctx, func(ctx context.Context) error {
		t.Log().Infof("unlink dir %s", dir)
		return os.Remove(dir)
	})
	return nil
}

func (t *T) provision(ctx context.Context) error {
	var (
		err error
		f   *os.File
	)
	if t.Size == nil {
		return fmt.Errorf("a loop file is created with a size, and none is configured")
	}
	size := *t.Size
	if err = t.provisionDir(ctx); err != nil {
		return err
	}
	if v, err := file.ExistsAndRegular(t.File); err != nil {
		return err
	} else if v {
		t.Log().Infof("file already exists %s", t.File)
	} else {
		t.Log().Infof("create file %s", t.File)
		f, err = os.Create(t.File)
		if err != nil {
			return err
		}
		defer f.Close()
		resource.RegisterProvisionUndo(ctx, t, func(ctx context.Context) error {
			t.Log().Infof("unlink file %s", t.File)
			return os.Remove(t.File)
		})
		// Round up, never down, for the reason the resize rounds up: the
		// size asked for is a size something needs. Rounding down left a
		// file short of what it was configured to hold, which reads as a
		// resize that stopped part way and is one an immediate resize would
		// finish.
		offset := sizeconv.RoundUp(size, 512) - 1
		t.Log().Infof("seek/write file, offset %d", offset)
		if _, err = f.Seek(offset, 0); err != nil {
			return err
		}
		if _, err = f.Write([]byte{0}); err != nil {
			return err
		}
	}

	if err := t.setFileMode(); err != nil {
		return err
	}
	if err := t.setFileOwner(); err != nil {
		return err
	}
	return nil
}

func (t *T) unprovision(ctx context.Context) error {
	t.Log().Infof("unlink file %s", t.File)
	return os.RemoveAll(t.File)
}

// CurrentSize implements resource.Sizer.
//
// The size is read from the loop device when the file is set up, because that
// is what the resources above rest on: a file grown without a capacity refresh
// is larger than the device still exposing the size it was set up with.
func (t *T) CurrentSize(ctx context.Context) (int64, error) {
	if dev := t.loopDevice(ctx, t.loop()); dev != nil {
		return dev.Size()
	}
	stat, err := t.fileExists()
	if err != nil {
		return 0, err
	}
	if stat == nil {
		// No device set up and no file, which is a resource nothing has been
		// provisioned for. Saying so beats answering a size it does not hold.
		return 0, fmt.Errorf("%s does not exist yet, so its size cannot be read", t.File)
	}
	return stat.Size(), nil
}

// ResizePlan implements resource.Resizer.
//
// A loop device rests on a file of a filesystem the object does not own, so
// there is no link below to ask for anything. What that filesystem cannot take
// is refused here, while the chain is still being planned, rather than by a
// write failing long after the resize was reported done.
func (t *T) ResizePlan(ctx context.Context, to int64) (int64, error) {
	from, err := t.CurrentSize(ctx)
	if err != nil {
		return 0, err
	}
	if to <= from {
		return to, nil
	}
	need := to - from
	entries, err := df.ContainingMountUsage(ctx, filepath.Dir(t.File))
	if err != nil {
		return 0, err
	}
	if len(entries) == 0 {
		return 0, fmt.Errorf("%s is not on a mounted filesystem", t.File)
	}
	if entries[0].Free < need {
		return 0, fmt.Errorf("growing to %s needs %s more on %s, which has %s free",
			sizeconv.BSizeCompact(float64(to)),
			sizeconv.BSizeCompact(float64(need)),
			entries[0].MountPoint,
			sizeconv.BSizeCompact(float64(entries[0].Free)))
	}
	return to, nil
}

// ResizeHandsOut implements resource.ResizeHandsOuter.
//
// A loop device rests on a file of a filesystem the object does not own, so no resource of a chain is below it: it is the bottom, and is asked
// for the size a chain is given. It hands out what it is given.
func (t *T) ResizeHandsOut(_ context.Context) (func(below int64) int64, error) {
	return resource.HandsOutWhatIsBelow, nil
}

// ResizeUnit implements resource.ResizeUniter: a loop device exposes whole
// sectors of its file.
func (t *T) ResizeUnit(_ context.Context) (int64, error) {
	return 512, nil
}

// Resize implements resource.Resizer.
func (t *T) Resize(ctx context.Context, to int64) error {
	// The loop device exposes whole sectors, so a file that is not a round
	// number of them exposes less than it holds. Round up, never down: the
	// link above asked for a size it needs.
	to = sizeconv.RoundUp(to, 512)
	t.Log().Infof("resize file %s to %d", t.File, to)
	if err := os.Truncate(t.File, to); err != nil {
		return err
	}
	dev := t.loopDevice(ctx, t.loop())
	if dev == nil {
		// Not set up: the device takes the size of the file when it is.
		return nil
	}
	return t.loop().SetCapacity(ctx, dev.Path())
}

// loopDevice returns the loop device the file is set up with, by the
// /dev/loopN the kernel gives it, nil when it is not.
func (t *T) loopDevice(ctx context.Context, lo *loop.T) *device.T {
	i, err := lo.FileGet(ctx, t.File)
	if err != nil {
		return nil
	}
	if i == nil {
		return nil
	}
	dev := device.New(i.Name, device.WithLogger(t.Log()))
	return &dev
}

// ExposedDevices returns the loop device by its link, a name it keeps, or by
// its /dev/loopN when it has none, as one set up by an agent not making it.
func (t *T) ExposedDevices(ctx context.Context) device.L {
	dev := t.loopDevice(ctx, t.loop())
	if dev == nil {
		return device.L{}
	}
	if t.isLinked(dev.Path()) {
		return device.L{device.New(t.linkPath(), device.WithLogger(t.Log()))}
	}
	return device.L{*dev}
}
