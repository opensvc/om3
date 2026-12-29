//go:build linux

package resdiskvg

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/opensvc/om3/v3/core/actionrollback"
	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/core/vpath"
	"github.com/opensvc/om3/v3/drivers/resdisk"
	"github.com/opensvc/om3/v3/util/device"
	"github.com/opensvc/om3/v3/util/lvm2"
	"github.com/opensvc/om3/v3/util/sizeconv"
	"github.com/opensvc/om3/v3/util/udevadm"
)

type (
	T struct {
		resdisk.T
		Path    naming.Path
		VGName  string   `json:"vg"`
		Size    string   `json:"size"`
		Options []string `json:"options"`
		PVs     []string `json:"pvs"`
	}
	VGDriver interface {
		Activate(context.Context) error
		Deactivate(context.Context) error
		IsActive(context.Context) (bool, error)
		Exists(context.Context) (bool, error)
		FQN() string
		Devices(context.Context) (device.L, error)
		PVs(context.Context) (device.L, error)
		ActiveLVDevices() (device.L, error)
		DriverName() string
		AddTag(context.Context, string) error
		DelTag(context.Context, string) error
		HasTag(context.Context, string) (bool, error)
		Tags(context.Context) ([]string, error)
		ActivateLVs(ctx context.Context, names []string) error
		DeactivateLVs(ctx context.Context, names []string) error
		GetLVSummary(ctx context.Context, except ...string) (lvm2.LVSummary, error)
		NeedActivate(lvm2.LVSummary) bool
	}
	// LogicalVolumer is implemented by a resource activating a logical
	// volume.
	LogicalVolumer interface {
		LogicalVolume() (vg, name string)
	}
	VGDriverResizer interface {
		Size(context.Context) (int64, error)
		Free(context.Context) (int64, error)
		ExtentSize(context.Context) (int64, error)
		ResizePV(context.Context, string, int64) error
	}

	// VGDriverPEStarter is implemented by a volume group driver that says the
	// offset of the first extent of its physical volume, the bytes it keeps
	// for its metadata whatever the device holds.
	VGDriverPEStarter interface {
		PEStart(context.Context) (int64, error)
	}
	VGDriverProvisioner interface {
		Create(context.Context, string, []string, []string) error
	}
	VGDriverUnprovisioner interface {
		Remove(context.Context, []string) error
	}
	VGDriverPVRemover interface {
		RemovePVs(context.Context, device.L) error
	}
	VGDriverWiper interface {
		Wipe(context.Context) error
	}
	// VGDriverSystemIDer is implemented by a volume group driver whose groups
	// may belong to a node, which the others are refused until they take it.
	VGDriverSystemIDer interface {
		ForeignSystemID(context.Context) (string, error)
		ForeignTags(context.Context) ([]string, error)
		ForeignPVs(context.Context) (device.L, error)
		CheckTakeSystemID(context.Context) error
		TakeSystemID(context.Context) error
	}
	// VGDriverAutoActivationDisabler is implemented by a volume group driver
	// the system may activate the groups of by itself, unless told not to.
	VGDriverAutoActivationDisabler interface {
		DisableAutoActivation(context.Context) error
	}
	VGDriverImportDeviceser interface {
		ImportDevices(context.Context) error
	}
	// VGDriverHiddenLister is implemented by a volume group driver able to
	// list a group its node does not use, for its devices are not imported.
	VGDriverHiddenLister interface {
		ExistsHidden(context.Context) (bool, error)
	}
)

func New() resource.Driver {
	t := &T{}
	return t
}

func (t *T) Start(ctx context.Context) error {
	vg := t.vg()
	exists, err := vg.Exists(ctx)
	if err != nil {
		return err
	}
	if !exists {
		if err := lvm2.PVScan(t.Log()); err != nil {
			return err
		}
		if err := takeSystemID(ctx, vg); err != nil {
			return err
		}
	}
	if err := t.startTag(ctx); err != nil {
		return err
	}
	others := t.volumesOfOthers()
	if v, err := t.hasTag(ctx); err != nil {
		return err
	} else if v {
		if r, err := vg.GetLVSummary(ctx, others...); err != nil {
			// log the unexpected error, but we can continue (Activate will be called)
			t.Log().Warnf("can't detect if volume group has activable volumes: %s", err)
		} else if vg.NeedActivate(r) {
			t.Log().Debugf("Volume group %s need activation: has %d of %d volumes activated", t.Label(ctx), r.Activated, r.Total)
		} else {
			t.Log().Infof("Volume group %s is already up", t.Label(ctx))
			return nil
		}
	}
	rollback, err := activate(ctx, vg, others)
	if err != nil {
		return err
	}
	actionrollback.Register(ctx, rollback)
	return nil
}

// volumesOfOthers returns the names of the volumes of the group another resource
// of the object activates, on the nodes it is started on. Activated with a
// standby group, they would be up on the nodes the service does not run on.
func (t *T) volumesOfOthers() []string {
	l := make([]string, 0)
	for _, r := range t.GetObjectDriver().ResourcesByDrivergroups([]driver.Group{driver.GroupDisk}) {
		if r.IsDisabled() || r.IsEncap() {
			continue
		}
		if i, ok := r.(LogicalVolumer); ok {
			if vg, name := i.LogicalVolume(); vg == t.VGName && name != "" {
				l = append(l, name)
			}
		}
	}
	return l
}

// activate activates the volumes of the group but the ones in except, and
// returns what deactivates them. The ones in except may be active already, and
// lvm refuses to deactivate a group having a volume in use, which would end the
// rollback of the action there.
func activate(ctx context.Context, vg VGDriver, except []string) (func(context.Context) error, error) {
	if len(except) == 0 {
		return vg.Deactivate, vg.Activate(ctx)
	}
	r, err := vg.GetLVSummary(ctx, except...)
	if err != nil {
		return nil, err
	}
	rollback := func(ctx context.Context) error {
		return vg.DeactivateLVs(ctx, r.Inactive)
	}
	return rollback, vg.ActivateLVs(ctx, r.Inactive)
}

// resizer returns the volume group driver when it can report and change a
// size, and says which driver cannot when it does not.
func (t *T) resizer() (VGDriverResizer, error) {
	vg := t.vg()
	i, ok := vg.(VGDriverResizer)
	if !ok {
		return nil, fmt.Errorf("%s volume groups cannot be resized", vg.DriverName())
	}
	return i, nil
}

// CurrentSize implements resource.Sizer.
func (t *T) CurrentSize(ctx context.Context) (int64, error) {
	vg, err := t.resizer()
	if err != nil {
		return 0, err
	}
	return vg.Size(ctx)
}

// CurrentFree implements resource.Freer.
func (t *T) CurrentFree(ctx context.Context) (int64, error) {
	vg, err := t.resizer()
	if err != nil {
		return 0, err
	}
	return vg.Free(ctx)
}

// ResizePlan implements resource.Resizer.
//
// A volume group offers its logical volumes less than its physical volumes
// hold, by the metadata lvm keeps and by what does not fill a whole extent.
// What it asks of the device below is the size wanted plus what it keeps for
// itself today, which over-asks by at most one extent and never under-asks.
func (t *T) ResizePlan(ctx context.Context, to int64) (int64, error) {
	overhead, extent, err := t.resizeUnits(ctx)
	if err != nil {
		return 0, err
	}
	return vgAsks(to, overhead, extent), nil
}

// ResizeHandsOut implements resource.ResizeHandsOuter.
//
// A volume group given a physical volume of below hands out below less what
// it keeps for itself, in whole extents. It is the inverse of ResizePlan, so
// what it answers is no more than what lvm hands out: the cut it measures
// holds what did not fill an extent at the size the physical volume has now,
// and that part may fill one at another size.
func (t *T) ResizeHandsOut(ctx context.Context) (func(below int64) int64, error) {
	overhead, extent, err := t.resizeUnits(ctx)
	if err != nil {
		return nil, err
	}
	return func(below int64) int64 { return vgHandsOut(below, overhead, extent) }, nil
}

// resizeUnits returns what the group keeps of its physical volume for itself,
// and the extent it hands out whole.
//
// What it keeps is the offset of its first extent, not the gap between the
// device and the group: once the device has grown and the group has not been
// grown onto it, that gap is the growth itself, and counting it as metadata
// asks for it a second time. What is left at the end of the device, less than
// an extent, is no part of either: the extents are handed out whole. The gap
// to the device stands in for a driver that cannot say.
func (t *T) resizeUnits(ctx context.Context) (overhead, extent int64, err error) {
	vg, err := t.resizer()
	if err != nil {
		return 0, 0, err
	}
	pvs, err := t.vg().PVs(ctx)
	if err != nil {
		return 0, 0, err
	}
	if len(pvs) != 1 {
		return 0, 0, fmt.Errorf("volume group %s has %d physical volumes: which of them to resize is not something this can decide",
			t.VGName, len(pvs))
	}
	if extent, err = vg.ExtentSize(ctx); err != nil {
		return 0, 0, err
	}
	if i, ok := vg.(VGDriverPEStarter); ok {
		if peStart, err := i.PEStart(ctx); err == nil && peStart > 0 {
			return peStart, extent, nil
		}
	}
	pvSize, err := pvs[0].Size()
	if err != nil {
		return 0, 0, err
	}
	vgSize, err := vg.Size(ctx)
	if err != nil {
		return 0, 0, err
	}
	overhead = pvSize - vgSize
	if overhead < 0 {
		overhead = 0
	}
	return overhead, extent, nil
}

// vgAsks is the size a physical volume has to hold for a group keeping
// overhead of it to hand out to.
//
// A group hands out whole extents, so a logical volume asking for a size that
// is not one gets the next one up: that is what is asked, or the group ends up
// one extent short of what the volume above it needs. A block device holds
// whole sectors, so that is what it asks for.
func vgAsks(to, overhead, extent int64) int64 {
	return sizeconv.RoundUp(sizeconv.RoundUp(to, extent)+overhead, 512)
}

// vgHandsOut is what a group keeping overhead of a physical volume of below
// hands out: the rest, in whole extents.
func vgHandsOut(below, overhead, extent int64) int64 {
	n := sizeconv.RoundDown(below-overhead, extent)
	if n < 0 {
		return 0
	}
	return n
}

// ResizeSpansBelow implements resource.ResizeSpansBelow.
//
// A volume group takes up the physical volume it is created on, keeping a cut
// of it for its own metadata and for what does not fill a whole extent.
func (t *T) ResizeSpansBelow() bool {
	return true
}

// Resize implements resource.Resizer.
//
// Growing takes the whole device, which the plan made sure is large enough.
// Shrinking sets the physical volume size explicitly, which lvm refuses if
// extents beyond it are in use.
func (t *T) Resize(ctx context.Context, to int64) error {
	vg, err := t.resizer()
	if err != nil {
		return err
	}
	pvs, err := t.vg().PVs(ctx)
	if err != nil {
		return err
	}
	if len(pvs) != 1 {
		return fmt.Errorf("volume group %s has %d physical volumes: which of them to resize is not something this can decide",
			t.VGName, len(pvs))
	}
	from, err := vg.Size(ctx)
	if err != nil {
		return err
	}
	size := int64(0)
	if to < from {
		// Give space back: the physical volume keeps what the group needs
		// plus what lvm keeps for itself, which is the same arithmetic the
		// plan did.
		if size, err = t.ResizePlan(ctx, to); err != nil {
			return err
		}
	}
	return vg.ResizePV(ctx, pvs[0].Path(), size)
}

func (t *T) Info(ctx context.Context) (resource.InfoKeys, error) {
	m := resource.InfoKeys{
		{Key: "name", Value: t.VGName},
	}
	return m, nil
}

func (t *T) Stop(ctx context.Context) error {
	if v, err := t.isUp(ctx); err != nil {
		return err
	} else if !v {
		t.Log().Infof("Volume group %s is already down", t.Label(ctx))
		return nil
	}
	if err := t.removeHolders(ctx); err != nil {
		return err
	}
	udevadm.Settle()
	if err := t.vg().Deactivate(ctx); err != nil {
		return err
	}
	if err := t.stopTag(ctx); err != nil {
		return err
	}
	return nil
}

func (t *T) exists(ctx context.Context) (bool, error) {
	return t.vg().Exists(ctx)
}

// isUp checks if the volume group is active by verifying the presence of a specific tag.
func (t *T) isUp(ctx context.Context) (bool, error) {
	return t.hasTag(ctx)
}

func (t *T) removeHolders(ctx context.Context) error {
	for _, dev := range t.ExposedDevices(ctx) {
		if err := dev.RemoveHolders(ctx); err != nil {
			return nil
		}
	}
	return nil
}

func (t *T) Status(ctx context.Context) status.T {
	if v, err := t.isUp(ctx); err != nil {
		t.StatusLog().Error("%s", err)
		return status.Undef
	} else if v {
		r, err := t.vg().GetLVSummary(ctx, t.volumesOfOthers()...)
		if err != nil {
			t.StatusLog().Error("%s", err)
			return status.Undef
		}
		if r.Activated != r.Total {
			t.StatusLog().Warn("%d of %d volumes are not activated", r.Total-r.Activated, r.Total)
		}
		return status.Up
	}
	if blocker := t.StartBlocker(ctx); blocker != nil {
		t.StatusLog().Warn("%s", blocker.Reason)
	}
	return status.Down
}

// Label implements Label from resource.Driver interface,
// it returns a formatted short description of the Resource
func (t *T) Label(_ context.Context) string {
	return t.VGName
}

// existsFresh says the volume group exists, checked once the lvm cache is
// refreshed, as a provision decides to create it or not. The cache is stale
// both ways:
//
//   - with lvmetad, the cache of a node keeps listing a vg of a shared
//     storage another node removed, as the leader of its unprovision, after
//     the followers, and the next provision would refuse it, or adopt a vg
//     gone;
//   - the vgs listing of the action, kept in its session cache, misses a vg
//     on a device attached since it was taken, as a loop disk of the same
//     provision: the provision would run vgcreate over the vg, refused.
func (t *T) existsFresh(ctx context.Context) (bool, error) {
	return existsFreshOf(ctx, t.vg(), func() error { return lvm2.PVScanContext(ctx, t.Log()) }, t.Log().Debugf)
}

// existsFreshOf says the volume group vg exists, once rescan refreshed the
// lvm cache.
//
// A rescan failing is logged by debugf, and the answer fails closed: the vg
// exists when it was listed before the rescan, or is listed after. A vg the
// cache listed is not taken for absent on the word of a scan failing, which
// would have the provision create it again, over its metadata. A ctx done is
// an error, no decision made.
func existsFreshOf(ctx context.Context, vg VGDriver, rescan func() error, debugf func(string, ...any)) (bool, error) {
	before, err := vg.Exists(ctx)
	if err != nil {
		return false, err
	}
	if rescanErr := rescan(); rescanErr != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return false, ctxErr
		}
		debugf("refresh the lvm cache: %s", rescanErr)
		after, err := vg.Exists(ctx)
		if err != nil {
			// The failure of the rescan is the likely cause of the
			// one of the check: both are told.
			return false, errors.Join(fmt.Errorf("refresh the lvm cache: %w", rescanErr), err)
		}
		return before || after, nil
	}
	return vg.Exists(ctx)
}

func (t *T) ProvisionAsFollower(ctx context.Context) error {
	if !t.IsShared() {
		return t.ProvisionAsLeader(ctx)
	}
	return lvm2.PVScan(t.Log())
}

func (t *T) ProvisionAsLeader(ctx context.Context) error {
	vg := t.vg()
	vgi, ok := vg.(VGDriverProvisioner)
	if !ok {
		return fmt.Errorf("Volume group %s provisioning skipped: not implemented by driver %s", vg.FQN(), vg.DriverName())
	}
	exists, err := t.existsFresh(ctx)
	if err != nil {
		return err
	}
	if !exists && t.IsShared() {
		// The start following the provision takes the vg.
		if exists, err = isForeign(ctx, vg); err != nil {
			return err
		}
	}
	if exists {
		t.Log().Infof("Volume group %s is already provisioned", vg.FQN())
		return nil
	}
	if pvs, err := vpath.DevpathsOf(ctx, t.RID(), t.PVs, t.Path.Namespace, vpath.ResolverOf(t.GetObject())); err != nil {
		return err
	} else if err := vgi.Create(ctx, t.Size, pvs, t.Options); err != nil {
		return err
	}
	t.disableAutoActivation(ctx, vg)
	return nil
}

// disableAutoActivation leaves to om the activation of the volume group just
// made, but when the create options say who activates it: a group activated at
// boot on a passive node, not tagged, is down for om, which does not deactivate
// it. The group is usable without, so a failure is a warning.
//
// A group made before is left as it is, as the node may need at boot one of its
// volumes, mounted from fstab.
func (t *T) disableAutoActivation(ctx context.Context, vg VGDriver) {
	i, ok := vg.(VGDriverAutoActivationDisabler)
	if !ok || lvm2.SetsAutoActivation(t.Options) {
		return
	}
	if err := i.DisableAutoActivation(ctx); err != nil {
		t.Log().Warnf("vg %s may be activated at boot: %s", vg.FQN(), err)
	}
}

func (t *T) UnprovisionAsLeader(ctx context.Context) error {
	vg := t.vg()
	if t.IsShared() {
		others, err := OtherNodes(t.GetObject())
		if err != nil {
			return err
		}
		if err := TakeUnusedVG(ctx, vg, others); err != nil {
			return err
		}
	}
	exists, err := vg.Exists(ctx)
	if err != nil {
		return err
	}
	if !exists {
		t.Log().Infof("Volume group %s is already unprovisioned", vg.FQN())
		return nil
	}
	if vgi, ok := vg.(VGDriverWiper); ok {
		_ = vgi.Wipe(ctx)
	} else {
		t.Log().Infof("Volume group %s wipe skipped: not implemented by driver %s", vg.FQN(), vg.DriverName())
	}
	vgi, ok := vg.(VGDriverUnprovisioner)
	if !ok {
		return fmt.Errorf("vg %s %s driver does not implement unprovisioning", vg.FQN(), vg.DriverName())
	}
	// The physical volumes are read before the group goes, which is what
	// lists them.
	pvs, err := vg.PVs(ctx)
	if err != nil {
		return fmt.Errorf("list the physical volumes of %s: %w", vg.FQN(), err)
	}
	args := []string{"-f"}
	if err := vgi.Remove(ctx, args); err != nil {
		return err
	}
	return t.removePVs(ctx, vg, pvs)
}

// removePVs removes the lvm label of the physical volumes pvs of the group
// just removed, so the unprovision leaves the devices as the provision found
// them: its vgcreate labeled them. A physical volume lvm misses is listed as
// "[unknown]", with no device to unlabel.
func (t *T) removePVs(ctx context.Context, vg VGDriver, pvs device.L) error {
	vgi, ok := vg.(VGDriverPVRemover)
	if !ok {
		t.Log().Infof("Volume group %s physical volumes removal skipped: not implemented by driver %s", vg.FQN(), vg.DriverName())
		return nil
	}
	l := make(device.L, 0, len(pvs))
	for _, pv := range pvs {
		if strings.HasPrefix(pv.Path(), "/") {
			l = append(l, pv)
		}
	}
	return vgi.RemovePVs(ctx, l)
}

func (t *T) Provisioned(ctx context.Context) (provisioned.T, error) {
	v, err := t.exists(ctx)
	return provisioned.FromBool(v), err
}

func (t *T) ExposedDevices(ctx context.Context) device.L {
	if l, err := t.vg().ActiveLVDevices(); err == nil {
		return l
	} else {
		return device.L{}
	}
}

// ResizeProvides implements resource.ResizeProvides, so the logical volumes
// of this group find it: no device leads from one to the other.
func (t *T) ResizeProvides(_ context.Context) string {
	return "vg/" + t.VGName
}

func (t *T) ClaimedDevices(ctx context.Context) device.L {
	return t.SubDevices(ctx)
}

// ImportDevices makes the physical volumes of the volume group known to lvm
// before the start lists them to reserve.
//
// With scsireserv, the lvm cache is refreshed first: lvm 2.03 lists the
// volume groups from its hints, which a node that never saw the volume group
// may not have, and an empty list of physical volumes would leave the start
// reserving nothing. As v2 did, rescanning before reading the devices of a
// reservation.
func (t *T) ImportDevices(ctx context.Context) error {
	return importDevicesOf(ctx, t.vg(), t.IsSCSIPersistentReservationEnabled(), func() error { return lvm2.PVScanContext(ctx, t.Log()) })
}

// importDevicesOf runs rescan when reserve, then the import of the devices
// of vg its driver implements.
func importDevicesOf(ctx context.Context, vg VGDriver, reserve bool, rescan func() error) error {
	if reserve {
		if err := rescan(); err != nil {
			return fmt.Errorf("rescan the physical volumes before reserving them: %w", err)
		}
	}
	if vgi, ok := vg.(VGDriverImportDeviceser); ok {
		return vgi.ImportDevices(ctx)
	}
	return nil
}

func (t *T) ReservableDevices(ctx context.Context) device.L {
	return t.SubDevices(ctx)
}

func (t *T) SubDevices(ctx context.Context) device.L {
	if l, err := pvsOf(ctx, t.vg()); err != nil {
		t.Log().Tracef("%s", err)
		return device.L{}
	} else {
		return l
	}
}

func (t *T) Boot(ctx context.Context) error {
	return t.Stop(ctx)
}

// VolumeGroupName is the name of the volume group, by which a check of its
// usage is attributed to the object.
func (t *T) VolumeGroupName() string {
	return t.VGName
}
