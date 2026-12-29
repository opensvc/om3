//go:build linux

package resdisklv

import (
	"context"
	"fmt"
	"strings"

	"github.com/opensvc/om3/v3/core/actionrollback"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/drivers/resdisk"
	"github.com/opensvc/om3/v3/drivers/resdiskvg"
	"github.com/opensvc/om3/v3/util/device"
	"github.com/opensvc/om3/v3/util/lvm2"
	"github.com/opensvc/om3/v3/util/sizeconv"
	"github.com/opensvc/om3/v3/util/udevadm"
)

type (
	T struct {
		resdisk.T
		LVName        string   `json:"name"`
		VGName        string   `json:"vg"`
		Size          string   `json:"size"`
		CreateOptions []string `json:"create_options"`
		ThinPool      string   `json:"thin_pool"`
	}
	LVDriver interface {
		Activate(context.Context) error
		Deactivate(context.Context) error
		IsActive(context.Context) (bool, error)
		Exists(context.Context) (bool, error)
		FQN() string
		Devices(context.Context) (device.L, error)
		DriverName() string
	}
	// LVDriverResizer is implemented by the lv implementations that can
	// report and change their size. A resource whose implementation does not
	// is refused when a resize is planned, not when it is applied.
	LVDriverResizer interface {
		Size(context.Context) (int64, error)
		Resize(context.Context, int64) error
	}
	LVDriverProvisioner interface {
		Create(context.Context, string, []string) error
	}
	// LVDriverThinProvisioner is implemented by the lv implementations
	// that make thin volumes, in a thin pool of the volume group.
	LVDriverThinProvisioner interface {
		CreateThin(ctx context.Context, size, pool string, args []string) error
	}
	LVDriverUnprovisioner interface {
		Remove(context.Context, []string) error
	}
	LVDriverWiper interface {
		Wipe(context.Context) error
	}
	// LVDriverWipeActivater is implemented by the lv implementations whose
	// activation may be filtered, and that can do without the filter to wipe
	// a volume being removed.
	LVDriverWipeActivater interface {
		ActivateToWipe(context.Context) error
	}
	// LVDriverAutoActivationDisabler is implemented by the lv
	// implementations the system may activate by itself, unless told not to.
	LVDriverAutoActivationDisabler interface {
		DisableAutoActivation(context.Context) error
	}
	// LVDriverTailZeroer is implemented by the lv implementations that zero
	// the end of a volume they made, where a volume made before on the
	// same extents may have left metadata.
	LVDriverTailZeroer interface {
		ZeroTail(context.Context) error
	}
)

var _ resdiskvg.LogicalVolumer = (*T)(nil)

func New() resource.Driver {
	t := &T{}
	return t
}

func (t *T) Start(ctx context.Context) error {
	if v, err := t.isUp(ctx); err != nil {
		return err
	} else if v {
		t.Log().Infof("%s is already up", t.Label(ctx))
		return nil
	}
	if err := t.lv().Activate(ctx); err != nil {
		return err
	}
	actionrollback.Register(ctx, func(ctx context.Context) error {
		return t.lv().Deactivate(ctx)
	})
	return nil
}

// PoolCharge implements resource.PoolCharger. A logical volume takes its
// size of the volume group it is carved from, and a thin volume of the thin
// pool it is in, named as a pool of thin volumes names its head: the size
// it is seen with being the most it can take.
//
// A size that is a share of the group, "100%FREE" and the like, is not a
// number the group can be rationed by, and is answered as none. So is a size
// computed from the free space of the group when the volume is loaded: it is
// resolved at provision, and for the estimate of the claim, only. A size
// computed from the capacity of the group is a number, and is charged.
func (t *T) PoolCharge() (string, int64) {
	size, err := sizeconv.FromSize(t.Size)
	if err != nil {
		return "", 0
	}
	if t.ThinPool != "" {
		return t.VGName + "/" + t.ThinPool, size
	}
	return t.VGName, size
}

func (t *T) Info(ctx context.Context) (resource.InfoKeys, error) {
	m := resource.InfoKeys{
		{Key: "name", Value: t.LVName},
		{Key: "vg", Value: t.VGName},
	}
	if t.ThinPool != "" {
		m = append(m, resource.InfoKey{Key: "thin_pool", Value: t.ThinPool})
	}
	return m, nil
}

func (t *T) Stop(ctx context.Context) error {
	if v, err := t.isUp(ctx); err != nil {
		return err
	} else if !v {
		t.Log().Infof("%s is already down", t.Label(ctx))
		return nil
	}
	if err := t.removeHolders(ctx); err != nil {
		return err
	}
	udevadm.Settle()
	return t.lv().Deactivate(ctx)
}

func (t *T) exists(ctx context.Context) (bool, error) {
	return t.lv().Exists(ctx)
}

func (t *T) isUp(ctx context.Context) (bool, error) {
	return t.lv().IsActive(ctx)
}

func (t *T) removeHolders(ctx context.Context) error {
	return t.exposedDevice().RemoveHolders(ctx)
}

func (t *T) fqn() string {
	return t.lv().FQN()
}

func (t *T) Status(ctx context.Context) status.T {
	if t.ThinPool != "" {
		t.warnThinPoolUsage(ctx)
	}
	if v, err := t.isUp(ctx); err != nil {
		t.StatusLog().Error("%s", err)
		return status.Undef
	} else if v {
		return status.Up
	}
	return status.Down
}

// Label implements Label from resource.Driver interface,
// it returns a formatted short description of the Resource
func (t *T) Label(_ context.Context) string {
	return t.fqn()
}

func (t *T) ProvisionAsLeader(ctx context.Context) error {
	lv := t.lv()
	lvi, ok := lv.(LVDriverProvisioner)
	if !ok {
		return fmt.Errorf("lv %s %s driver does not implement provisioning", lv.FQN(), lv.DriverName())
	}
	exists, err := lv.Exists(ctx)
	if err != nil {
		return err
	}
	if exists {
		if err := t.checkThinPool(ctx); err != nil {
			return err
		}
		t.Log().Infof("%s is already provisioned", lv.FQN())
		return nil
	}
	if t.Size == "" {
		return fmt.Errorf("a logical volume is created with a size, and none is configured, or its expression could not be computed")
	}
	if t.ThinPool != "" {
		lvti, ok := lv.(LVDriverThinProvisioner)
		if !ok {
			return fmt.Errorf("lv %s %s driver does not implement thin volumes", lv.FQN(), lv.DriverName())
		}
		if err := lvti.CreateThin(ctx, t.Size, t.ThinPool, t.CreateOptions); err != nil {
			return err
		}
	} else if err := lvi.Create(ctx, t.Size, t.CreateOptions); err != nil {
		return err
	}
	resource.RegisterProvisionUndo(ctx, t, func(ctx context.Context) error {
		if lvi, ok := lv.(LVDriverWiper); ok && !createsFromAnOrigin(t.CreateOptions) {
			_ = lvi.Wipe(ctx)
		}
		if lvi, ok := lv.(LVDriverUnprovisioner); ok {
			return lvi.Remove(ctx, []string{"-f"})
		} else {
			return nil
		}
	})
	t.disableAutoActivation(ctx, lv)
	return t.blankTail(ctx, lv)
}

// disableAutoActivation leaves to om the activation of the volume just made,
// but when the create options say who activates it. The volume is usable
// without, so a failure is a warning.
func (t *T) disableAutoActivation(ctx context.Context, lv LVDriver) {
	lvi, ok := lv.(LVDriverAutoActivationDisabler)
	if !ok || lvm2.SetsAutoActivation(t.CreateOptions) {
		return
	}
	if err := lvi.DisableAutoActivation(ctx); err != nil {
		t.Log().Warnf("%s may be activated at boot: %s", lv.FQN(), err)
	}
}

// activateToWipe activates the volume of a stopped instance, so the wipe
// reaches it: the volume removed unwiped hands its signatures and the drbd
// metadata at its end to the next volume made on its extents. The volume is
// removed next, active or not.
func (t *T) activateToWipe(ctx context.Context, lv LVDriver) {
	if active, err := lv.IsActive(ctx); err != nil || active {
		return
	}
	activate := lv.Activate
	if lvi, ok := lv.(LVDriverWipeActivater); ok {
		activate = lvi.ActivateToWipe
	}
	if err := activate(ctx); err != nil {
		t.Log().Warnf("activate %s to wipe it: %s", lv.FQN(), err)
	}
}

// blankTail zeroes the end of the volume just made, as what a provision
// creates is blank: a drbd resource on it would otherwise adopt the metadata
// a removed volume left on the same extents, and handshake with generations
// its peers never had. A thin volume maps no block yet, and reads zeroes. A
// snapshot or a cache made by the create options ends with the data of its
// origin, which is no new volume's to erase.
func (t *T) blankTail(ctx context.Context, lv LVDriver) error {
	if t.ThinPool != "" {
		return nil
	}
	if createsFromAnOrigin(t.CreateOptions) {
		t.Log().Infof("%s is made from an origin: its end is not zeroed", lv.FQN())
		return nil
	}
	lvi, ok := lv.(LVDriverTailZeroer)
	if !ok {
		return nil
	}
	return lvi.ZeroTail(ctx)
}

// createsFromAnOrigin says the lvcreate options make a volume on the data
// of an existing one: a snapshot, or a cache of the origin.
func createsFromAnOrigin(args []string) bool {
	for i, arg := range args {
		switch {
		case arg == "-s", arg == "--snapshot", arg == "-H", arg == "--cache":
			return true
		case strings.HasPrefix(arg, "--snapshot="), strings.HasPrefix(arg, "--cache="):
			return true
		case arg == "--type":
			if i+1 < len(args) && isOriginType(args[i+1]) {
				return true
			}
		case strings.HasPrefix(arg, "--type="):
			if isOriginType(strings.TrimPrefix(arg, "--type=")) {
				return true
			}
		}
	}
	return false
}

func isOriginType(s string) bool {
	switch s {
	case "snapshot", "cache", "writecache":
		return true
	}
	return false
}

func (t *T) UnprovisionAsLeader(ctx context.Context) error {
	lv := t.lv()
	if t.IsShared() {
		// A vg another node uses has its volumes in use there. One left to
		// the lvm system id of the node the instance last ran on hides them:
		// the lv would be left in the vg, unwiped.
		others, err := resdiskvg.OtherNodes(t.GetObject())
		if err != nil {
			return err
		}
		if err := resdiskvg.TakeUnusedVG(ctx, lvm2.NewVG(t.VGName, lvm2.WithLogger(t.Log())), others); err != nil {
			return err
		}
	}
	exists, err := lv.Exists(ctx)
	if err != nil {
		return err
	}
	if !exists {
		t.Log().Infof("%s is already unprovisioned", lv.FQN())
		return nil
	}
	if lvi, ok := lv.(LVDriverWiper); ok {
		t.activateToWipe(ctx, lv)
		// A volume removed unwiped hands what it held, as the drbd
		// metadata at its end, to the next volume made on its extents:
		// the unprovision fails rather than remove it.
		if err := lvi.Wipe(ctx); err != nil {
			return fmt.Errorf("wipe %s before its removal: %w", lv.FQN(), err)
		}
	} else {
		t.Log().Infof("%s wipe skipped: not implementing by %s", lv.FQN(), lv.DriverName())
	}
	lvi, ok := lv.(LVDriverUnprovisioner)
	if !ok {
		return fmt.Errorf("lv %s %s driver does not implement unprovisioning", lv.FQN(), lv.DriverName())
	}
	return lvi.Remove(ctx, []string{"-f"})
}

func (t *T) Provisioned(ctx context.Context) (provisioned.T, error) {
	v, err := t.exists(ctx)
	return provisioned.FromBool(v), err
}

// LogicalVolume returns the volume the resource activates, which the resource of
// its volume group leaves to it.
func (t *T) LogicalVolume() (vg, name string) {
	return t.VGName, t.LVName
}

func (t *T) exposedDevice() device.T {
	return device.New(fmt.Sprintf("/dev/%s", t.fqn()), device.WithLogger(t.Log()))
}

// ResizeRestsOn implements resource.ResizeRestsOn.
//
// A logical volume takes its space from its volume group, which no device
// leads to: what a volume group exposes is the logical volumes themselves.
func (t *T) ResizeRestsOn(_ context.Context) string {
	return "vg/" + t.VGName
}

func (t *T) ClaimedDevices(ctx context.Context) device.L {
	return t.ExposedDevices(ctx)
}

func (t *T) ExposedDevices(ctx context.Context) device.L {
	return device.L{t.exposedDevice()}
}

func (t *T) SubDevices(ctx context.Context) device.L {
	if l, err := t.lv().Devices(ctx); err != nil {
		t.Log().Tracef("%s", err)
		return device.L{}
	} else {
		return l
	}
}

func (t *T) Boot(ctx context.Context) error {
	return t.Stop(ctx)
}

func (t *T) resizer() (LVDriverResizer, error) {
	lv, ok := t.lv().(LVDriverResizer)
	if !ok {
		return nil, fmt.Errorf("the %s implementation cannot be resized", t.lv().DriverName())
	}
	return lv, nil
}

// CurrentSize implements resource.Sizer.
func (t *T) CurrentSize(ctx context.Context) (int64, error) {
	lv, err := t.resizer()
	if err != nil {
		return 0, err
	}
	return lv.Size(ctx)
}

// ResizePlan implements resource.Resizer.
//
// A logical volume takes what it grows by from the free space of its volume
// group, which holds other volumes too: it asks the group for the space the
// group has taken, plus that growth, rounded up to whole extents. A group
// with the free space holds that already, and is not asked to grow. Asking
// it for the size of the volume alone said a group of other volumes held it,
// with no free space left.
//
// A thin volume is carved from its thin pool, which over-commits: it asks
// the size it is given. So does a volume whose group can not be read.
func (t *T) ResizePlan(ctx context.Context, to int64) (int64, error) {
	lv, err := t.resizer()
	if err != nil {
		return 0, err
	}
	if err := t.refuseShareSize(); err != nil {
		return 0, err
	}
	if t.ThinPool != "" {
		return to, nil
	}
	from, err := lv.Size(ctx)
	if err != nil {
		return to, nil
	}
	vg := lvm2.NewVG(t.VGName, lvm2.WithLogger(t.Log()))
	size, err := vg.Size(ctx)
	if err != nil {
		return to, nil
	}
	free, err := vg.Free(ctx)
	if err != nil {
		return to, nil
	}
	extent, _ := vg.ExtentSize(ctx)
	return vgNeed(size, free, from, to, extent), nil
}

// ResizeHandsOut implements resource.ResizeHandsOuter.
//
// A logical volume given a volume group of below takes what the group would
// have free then, on top of what it holds: what the other volumes of the group
// hold stays theirs. It is the inverse of ResizePlan, in whole extents.
//
// A thin volume is carved from its thin pool, which over-commits, and a
// volume whose group can not be read cannot say: both answer what is below
// them, as their plan asks it.
func (t *T) ResizeHandsOut(ctx context.Context) (func(below int64) int64, error) {
	lv, err := t.resizer()
	if err != nil {
		return nil, err
	}
	if err := t.refuseShareSize(); err != nil {
		return nil, err
	}
	if t.ThinPool != "" {
		return resource.HandsOutWhatIsBelow, nil
	}
	from, err := lv.Size(ctx)
	if err != nil {
		return resource.HandsOutWhatIsBelow, nil
	}
	vg := lvm2.NewVG(t.VGName, lvm2.WithLogger(t.Log()))
	size, err := vg.Size(ctx)
	if err != nil {
		return resource.HandsOutWhatIsBelow, nil
	}
	free, err := vg.Free(ctx)
	if err != nil {
		return resource.HandsOutWhatIsBelow, nil
	}
	extent, _ := vg.ExtentSize(ctx)
	return func(below int64) int64 { return lvHandsOut(size, free, from, below, extent) }, nil
}

// ResizeUnit implements resource.ResizeUniter: a logical volume is a whole
// number of the extents of its group.
func (t *T) ResizeUnit(ctx context.Context) (int64, error) {
	vg := lvm2.NewVG(t.VGName, lvm2.WithLogger(t.Log()))
	return vg.ExtentSize(ctx)
}

// lvHandsOut is the size a volume of from, in a volume group of size with free
// bytes unused, can grow to when the group grows to below: what it holds,
// plus the space of the group the other volumes do not take, in whole
// extents. It is the inverse of vgNeed.
func lvHandsOut(size, free, from, below, extent int64) int64 {
	room := below - (size - free)
	grow := sizeconv.RoundDown(room, extent)
	if room < 0 {
		// Less than the group holds taken: the volume gives back whole
		// extents too, so no more than it is left holding is answered.
		grow = -sizeconv.RoundUp(-room, extent)
	}
	if from+grow < 0 {
		return 0
	}
	return from + grow
}

// vgNeed is the size a volume group of size, with free bytes unused, has to
// hold for a volume of it to grow from from to to: what it has taken, plus
// the growth, rounded up to whole extents.
func vgNeed(size, free, from, to, extent int64) int64 {
	grow := to - from
	if grow < 0 {
		grow = 0
	}
	if extent > 0 && grow%extent != 0 {
		grow = (grow/extent + 1) * extent
	}
	return size - free + grow
}

// refuseShareSize stops a resize of a logical volume whose size is written as
// a share of its volume group.
//
// lvm2 computes that share, once, when the volume is created, and om never
// learns what it came out as. A resize writes the size it reached back into
// the keyword it grew, and writing a count of bytes over "100%FREE" would
// answer a question nobody asked: the configuration says take what is left,
// and what is left is not that number.
//
// It is refused here, while the chain is still being planned, so nothing
// below has been grown by the time the answer comes.
func (t *T) refuseShareSize() error {
	if !strings.Contains(t.Size, "%") {
		return nil
	}
	return fmt.Errorf("its size is %s, a share of the volume group that lvm2 computes, which a resize cannot grow: write it as a size, or as an expression over the capacity of the volume group resource, like $(50%% * {disk#vg.capacity})", t.Size)
}

// Resize implements resource.Resizer.
func (t *T) Resize(ctx context.Context, to int64) error {
	lv, err := t.resizer()
	if err != nil {
		return err
	}
	return lv.Resize(ctx, to)
}
