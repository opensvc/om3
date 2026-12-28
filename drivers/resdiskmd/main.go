//go:build linux

package resdiskmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/opensvc/om3/v3/core/actionrollback"
	"github.com/opensvc/om3/v3/core/keyop"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/core/vpath"
	"github.com/opensvc/om3/v3/drivers/resdisk"
	"github.com/opensvc/om3/v3/util/device"
	"github.com/opensvc/om3/v3/util/file"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/key"
	"github.com/opensvc/om3/v3/util/md"
	"github.com/opensvc/om3/v3/util/sizeconv"
	"github.com/opensvc/om3/v3/util/udevadm"
)

type (
	T struct {
		resdisk.T
		Bitmap string      `json:"bitmap"`
		Chunk  *int64      `json:"chunk"`
		Devs   []string    `json:"devs"`
		Layout string      `json:"layout"`
		Level  string      `json:"level"`
		Nodes  []string    `json:"nodes"`
		Path   naming.Path `json:"path"`
		Size   string      `json:"size"`
		Spares int         `json:"spares"`
		UUID   string      `json:"uuid"`
		Name   string      `json:"name"`
	}
	MDDriver interface {
		Activate(ctx context.Context) error
		Deactivate(ctx context.Context) error
		Resync(ctx context.Context, configured []string) error
		IsActive(ctx context.Context) (bool, string, error)
		Exists(ctx context.Context) (bool, error)
		Devices(ctx context.Context) (device.L, error)
		UUID() string
		KernelName() string
		IsAutoActivated() bool
		DisableAutoActivation() error
	}
	MDDriverProvisioner interface {
		Create(ctx context.Context, level string, devs []string, spares int, layout string, chunk *int64, bitmap string) error
		Remove(ctx context.Context) error
	}
	// MDDriverFreshExister says whether the array exists once the device
	// buffers dropped, at a price status does not pay.
	MDDriverFreshExister interface {
		ExistsFresh(ctx context.Context) (bool, error)
	}
	MDDriverUnprovisioner interface {
		Wipe(ctx context.Context) error
	}
	MDDriverResizer interface {
		Sizes(ctx context.Context) (md.Sizes, error)
		SetSize(ctx context.Context, perDev int64) error
		DevOverhead(ctx context.Context, devpath string) (int64, error)
	}
)

func New() resource.Driver {
	t := &T{}
	return t
}

func (t *T) GetName() string {
	if t.Name != "" {
		return t.Name
	} else if t.Path.Namespace != naming.NsRoot {
		return fmt.Sprintf(
			"%s.%s.%s",
			strings.ToLower(t.Path.Namespace),
			strings.Split(t.Path.Name, ".")[0],
			strings.ReplaceAll(t.RID(), "#", "."),
		)
	} else {
		return fmt.Sprintf(
			"%s.%s",
			strings.Split(t.Path.Name, ".")[0],
			strings.ReplaceAll(t.RID(), "#", "."),
		)
	}
}

func (t *T) Info(ctx context.Context) (resource.InfoKeys, error) {
	m := resource.InfoKeys{
		{Key: "name", Value: t.GetName()},
		{Key: "uuid", Value: t.UUID},
	}
	return m, nil
}

func (t *T) Start(ctx context.Context) error {
	dev := t.md()
	_ = dev.DisableAutoActivation()
	if v, err := t.isUp(ctx); err != nil {
		return err
	} else if v {
		t.Log().Infof("md %s is already assembled", t.Label(ctx))
		t.linkV2Name()
		return nil
	}
	if err := dev.Activate(ctx); err != nil {
		return err
	}
	actionrollback.Register(ctx, func(ctx context.Context) error {
		return dev.Deactivate(ctx)
	})
	t.linkV2Name()
	return nil
}

// linkV2Name makes <var>/dev/<rid>.0, the name v2 gave the array, a link to
// /dev/md/<name>: a configuration written then, as the one of a drbd, may name
// it, and the link v2 left leads to a /dev/mdN the kernel may have given to
// another array since. The array is up without it, so a failure is warned of.
func (t *T) linkV2Name() {
	dir := filepath.Join(filepath.Dir(t.VarDir()), "dev")
	p := filepath.Join(dir, strings.ReplaceAll(t.RID(), "#", ".")+".0")
	if err := replaceLink(p, "/dev/md/"+t.GetName()); err != nil {
		t.Log().Warnf("make the link of the v2 name of the array: %s", err)
	}
}

// replaceLink makes p a link to target, in place of the link it is. What is
// there and no link is left, and is an error.
func replaceLink(p, target string) error {
	current, err := os.Readlink(p)
	switch {
	case err == nil && current == target:
		return nil
	case err == nil:
		if err := os.Remove(p); err != nil {
			return err
		}
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		return err
	}
	return os.Symlink(target, p)
}

func (t *T) Stop(ctx context.Context) error {
	dev := t.md()
	if v, err := t.isUp(ctx); err != nil {
		return err
	} else if !v {
		t.Log().Infof("md %s is already down", t.Label(ctx))
		return nil
	}
	if err := t.removeHolders(ctx); err != nil {
		return err
	}
	udevadm.Settle()
	if err := dev.Deactivate(ctx); err != nil {
		return err
	}
	return nil
}

func (t *T) exists(ctx context.Context) (bool, error) {
	return t.md().Exists(ctx)
}

// existsFresh says whether the array exists, made sure of on the devices,
// for a provision to create it or adopt it: a superblock zeroed may linger in
// the buffers of the devices.
func (t *T) existsFresh(ctx context.Context) (bool, error) {
	dev := t.md()
	if i, ok := dev.(MDDriverFreshExister); ok {
		return i.ExistsFresh(ctx)
	}
	return dev.Exists(ctx)
}

func (t *T) isUp(ctx context.Context) (bool, error) {
	active, _, err := t.md().IsActive(ctx)
	return active, err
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
	dev := t.md()
	v, msg, err := dev.IsActive(ctx)
	if err != nil {
		t.StatusLog().Error("%s", err)
		return status.Undef
	}
	if msg != "" {
		t.StatusLog().Warn("%s", msg)
	}
	if dev.IsAutoActivated() {
		t.StatusLog().Warn("auto-assemble is not disabled")
	}
	if v {
		if err := t.dumpCacheFile(ctx); err != nil {
			t.StatusLog().Warn("dump disks cache: %s", err)
		}
		return status.Up
	}
	t.downStateAlerts()
	return status.Down
}

// StatusInfo implements resource.StatusInfoer: the uuid of the array, and its
// kernel name while it is assembled, as "md127", the name /proc/mdstat gives
// it, for the md events of the daemon to refresh the instance holding it
// alone, an array assembled outside of the agent included.
func (t *T) StatusInfo(context.Context) map[string]any {
	data := make(map[string]any)
	if t.UUID != "" {
		data["uuid"] = t.UUID
	}
	if name := t.md().KernelName(); name != "" {
		data["dev"] = name
	}
	return data
}

// Label implements Label from resource.Driver interface,
// it returns a formatted short description of the Resource
func (t *T) Label(_ context.Context) string {
	if t.UUID != "" {
		return fmt.Sprintf("%s UUID=%s", t.GetName(), t.UUID)
	}
	return t.GetName()
}

func (t *T) ProvisionAsLeader(ctx context.Context) error {
	dev := t.md()
	devIntf, ok := dev.(MDDriverProvisioner)
	if !ok {
		return fmt.Errorf("md driver does not implement the provisioner interface")
	}
	exists, err := t.existsFresh(ctx)
	if err != nil {
		return err
	}
	if exists {
		t.Log().Infof("md %s already exists", t.Label(ctx))
		return nil
	}
	// A member written as the name of a vol of the namespace, or the id of a
	// resource of the object, is the device it exposes.
	devs, err := vpath.DevpathsOf(ctx, t.RID(), t.Devs, t.Path.Namespace, vpath.ResolverOf(t.GetObject()))
	if err != nil {
		return err
	}
	if err := devIntf.Create(ctx, t.Level, devs, t.Spares, t.Layout, t.Chunk, t.Bitmap); err != nil {
		return err
	}
	resource.RegisterProvisionUndo(ctx, t, func(ctx context.Context) error {
		return devIntf.Remove(ctx)
	})
	t.Log().Infof("md uuid is %s", dev.UUID())
	if err := t.SetUUID(ctx, dev.UUID()); err != nil {
		return err
	}
	actionrollback.Register(ctx, func(ctx context.Context) error {
		return t.UnsetUUID(ctx)
	})
	return t.blankTail()
}

// blankTail zeroes the end of the array just made, as what a provision
// creates is blank: the array data ends where the data of its members ends,
// and a drbd resource on it would otherwise adopt the metadata a former user
// of the members left there.
func (t *T) blankTail() error {
	path := "/dev/md/" + t.GetName()
	if !file.Exists(path) {
		t.Log().Warnf("skip zeroing the end of %s: it does not exist", path)
		return nil
	}
	t.Log().Infof("zero the last %d bytes of %s", device.TailWipeSize, path)
	if err := device.New(path, device.WithLogger(t.Log())).ZeroTail(device.TailWipeSize); err != nil {
		return fmt.Errorf("zero the end of %s: %w", path, err)
	}
	return nil
}

func (t *T) uuidKey() key.T {
	k := key.T{
		Section: t.RID(),
		Option:  "uuid",
	}
	if !t.Shared {
		k.Option = k.Option + "@" + hostname.Hostname()
	}
	return k
}

func (t *T) SetUUID(ctx context.Context, uuid string) error {
	// set in this driver
	t.UUID = uuid

	// set in the object config file
	obj, err := object.NewConfigurer(t.Path)
	if err != nil {
		return err
	}
	op := keyop.T{
		Key:   t.uuidKey(),
		Op:    keyop.Set,
		Value: uuid,
	}
	if err = obj.Set(ctx, op); err != nil {
		return err
	}
	return nil
}

func (t *T) UnsetUUID(ctx context.Context) error {
	// unset in the object config file
	obj, err := object.NewConfigurer(t.Path)
	if err != nil {
		return err
	}
	if err = obj.Unset(ctx, t.uuidKey()); err != nil {
		return err
	}
	t.Log().Infof("uuid unset from the resource configuration")

	// unset in this driver
	t.UUID = ""
	return nil
}

func (t *T) UnprovisionAsLeader(ctx context.Context) error {
	dev := t.md()
	exists, err := dev.Exists(ctx)
	if err != nil {
		return err
	}
	if !exists {
		t.Log().Infof("already unprovisioned")
		return nil
	}
	devIntf, ok := dev.(MDDriverUnprovisioner)
	if !ok {
		return fmt.Errorf("driver does not implement the provisioner interface")
	}
	if err := devIntf.Wipe(ctx); err != nil {
		return err
	}
	if err := t.UnsetUUID(ctx); err != nil {
		return err
	}
	return nil
}

func (t *T) Provisioned(ctx context.Context) (provisioned.T, error) {
	v, err := t.exists(ctx)
	return provisioned.FromBool(v), err
}

// CurrentSize implements resource.Sizer.
func (t *T) CurrentSize(ctx context.Context) (int64, error) {
	devs := t.ExposedDevices(ctx)
	if len(devs) == 0 {
		return 0, fmt.Errorf("md %s exposes no device, so its size cannot be read", t.GetName())
	}
	return devs[0].Size()
}

// ResizePlan implements resource.Resizer.
//
// An array hands out what its data members hold together, and how many of them
// that is depends on the level: one for a raid1, all of them for a raid0 or a
// linear, n-1 for a raid5, n-2 for a raid6, n divided by the copies for a
// raid10. Rather than enumerate the levels and the raid10 layouts, the array
// is asked what it already does: its size divided by what it uses on each
// member is exactly the number of members its size is made of.
//
// A member size is a whole number of chunks on a striped level, so it is
// rounded up to one, never down: the link above asked for a size it needs.
func (t *T) ResizePlan(ctx context.Context, to int64) (int64, error) {
	dataDevs, chunk, overhead, err := t.resizeUnits(ctx)
	if err != nil {
		return 0, err
	}
	return mdAsks(to, dataDevs, chunk, overhead), nil
}

// ResizeHandsOut implements resource.ResizeHandsOuter.
//
// An array given members of below each hands out what its data members hold
// together, less what it keeps on each of them, and in whole chunks on a
// striped level: one member for a raid1, n-1 for a raid5. It is the inverse of
// ResizePlan, worked out from what the array already does the same way.
func (t *T) ResizeHandsOut(ctx context.Context) (func(below int64) int64, error) {
	dataDevs, chunk, overhead, err := t.resizeUnits(ctx)
	if err != nil {
		return nil, err
	}
	return func(below int64) int64 { return mdHandsOut(below, dataDevs, chunk, overhead) }, nil
}

// resizeUnits returns how many members the size of the array is made of, the
// chunk a member size is a whole number of, and what the array keeps on each
// member for itself.
func (t *T) resizeUnits(ctx context.Context) (dataDevs, chunk, overhead int64, err error) {
	i, ok := t.md().(MDDriverResizer)
	if !ok {
		return 0, 0, 0, fmt.Errorf("this md driver cannot resize")
	}
	sizes, err := i.Sizes(ctx)
	if err != nil {
		return 0, 0, 0, err
	}
	if !sizes.IsWhole() {
		// mdadm grows a degraded array without a word, and the space it adds
		// is as unprotected as the array it is added to.
		return 0, 0, 0, fmt.Errorf("md %s is %q, and an array is grown once it is whole: what a resize adds would be as unprotected, or as busy, as what it already holds", t.GetName(), sizes.State)
	}
	if sizes.UsedDev <= 0 {
		// A raid0 and a linear hand out everything their members hold, with
		// no data size of their own on each. mdadm answers "Cannot set device
		// size in this type of array": they grow by taking another member,
		// which is a reshape and not this.
		return 0, 0, 0, fmt.Errorf("a %s array uses no size of its own on each member, so it cannot be grown onto members that grew. This level grows by taking another member, which is a reshape", sizes.Level)
	}
	if sizes.Array <= 0 {
		return 0, 0, 0, fmt.Errorf("md %s does not report what it holds, so what to ask of its members cannot be worked out", t.GetName())
	}
	dataDevs = sizes.Array / sizes.UsedDev
	if dataDevs < 1 {
		dataDevs = 1
	}

	// A member holds what the array hands out from it plus what the array
	// keeps on it for itself.
	devs := t.SubDevices(ctx)
	if len(devs) == 0 {
		return 0, 0, 0, fmt.Errorf("md %s rests on no device this object knows", t.GetName())
	}
	overhead, err = i.DevOverhead(ctx, devs[0].Path())
	if err != nil {
		return 0, 0, 0, err
	}
	return dataDevs, sizes.Chunk, overhead, nil
}

// mdAsks is the size each member of an array has to hold for the array to
// hand out to: a share of to per data member, in whole chunks, plus what the
// array keeps on the member, in the kibibytes mdadm counts a member size in.
// Each rounding is up, never down: the link above asked for a size it needs.
func mdAsks(to, dataDevs, chunk, overhead int64) int64 {
	perDev := (to + dataDevs - 1) / dataDevs
	perDev = sizeconv.RoundUp(perDev, chunk)
	return sizeconv.RoundUp(perDev+overhead, 1024)
}

// mdHandsOut is the largest size an array asks no more than below of each of
// its members for: the inverse of mdAsks.
func mdHandsOut(below, dataDevs, chunk, overhead int64) int64 {
	perDev := sizeconv.RoundDown(sizeconv.RoundDown(below, 1024)-overhead, chunk)
	if perDev <= 0 {
		return 0
	}
	return perDev * dataDevs
}

// Resize implements resource.Resizer.
//
// It grows the array onto members that have grown already, and does not
// reshape: the members and the level stay as they are.
func (t *T) Resize(ctx context.Context, to int64) error {
	// The plan answers what a member must hold, which is the data size plus
	// what the array keeps on it. mdadm is told the data size.
	needBelow, err := t.ResizePlan(ctx, to)
	if err != nil {
		return err
	}
	devs := t.SubDevices(ctx)
	if len(devs) == 0 {
		return fmt.Errorf("md %s rests on no device this object knows", t.GetName())
	}
	i, ok := t.md().(MDDriverResizer)
	if !ok {
		return fmt.Errorf("this md driver cannot resize")
	}
	overhead, err := i.DevOverhead(ctx, devs[0].Path())
	if err != nil {
		return err
	}
	return i.SetSize(ctx, needBelow-overhead)
}

func (t *T) ExposedDevices(ctx context.Context) device.L {
	if t.UUID == "" {
		return device.L{}
	}
	if v, err := t.isUp(ctx); err == nil && v {
		return device.L{device.New("/dev/md/"+t.GetName(), device.WithLogger(t.Log()))}
	}
	return device.L{}
}

func (t *T) SubDevices(ctx context.Context) device.L {
	if l, err := t.md().Devices(ctx); err != nil {
		t.Log().Tracef("%s", err)
		return device.L{}
	} else {
		return l
	}
}

func (t *T) ReservableDevices(ctx context.Context) device.L {
	return t.SubDevices(ctx)
}

func (t *T) ClaimedDevices(ctx context.Context) device.L {
	return t.SubDevices(ctx)
}

func (t *T) Boot(ctx context.Context) error {
	return t.Stop(ctx)
}

func (t *T) Ingest(ctx context.Context) error {
	return t.md().DisableAutoActivation()
}

// Resync adds back to the array its removed legs: the faulty ones, and the
// devices the configuration names absent from it, when they hold a
// superblock of this array.
//
// Each member the configuration names is resolved on its own: one not
// resolved, as a resource down or a loop file not attached, is warned of
// and left out, not the others with it.
func (t *T) Resync(ctx context.Context) error {
	resolver := vpath.ResolverOf(t.GetObject())
	configured := make([]string, 0, len(t.Devs))
	for _, s := range t.Devs {
		devs, err := vpath.Devpaths(ctx, t.RID(), s, t.Path.Namespace, resolver)
		if err != nil {
			t.Log().Warnf("configured leg %s not added back: %s", s, err)
			continue
		}
		for _, dev := range devs {
			if dev == "" {
				t.Log().Warnf("configured leg %s not added back: no device", s)
				continue
			}
			configured = append(configured, dev)
		}
	}
	return t.md().Resync(ctx, configured)
}

func (t *T) ToSync(ctx context.Context) []string {
	if t.UUID == "" {
		return []string{}
	}
	if !t.IsShared() {
		return []string{}
	}
	return []string{t.cacheFile()}
}

func (t *T) cacheFile() string {
	return filepath.Join(t.VarDir(), "disks")
}

func (t *T) dumpCacheFile(ctx context.Context) error {
	p := t.cacheFile()
	dids := make([]string, 0)
	for _, dev := range t.SubDevices(ctx) {
		if did, err := dev.WWID(); did != "" && err == nil {
			dids = append(dids, did)
		}
	}
	f, err := os.Create(p)
	if err != nil {
		return err
	}
	defer f.Close()
	b, err := json.Marshal(dids)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		return err
	}
	return nil
}

func (t *T) loadCacheFile() ([]string, error) {
	p := t.cacheFile()
	data := make([]string, 0)
	b, err := os.ReadFile(p)
	if err != nil {
		return data, err
	}
	if err := json.Unmarshal(b, &data); err != nil {
		return data, err
	}
	return data, nil
}

func (t *T) downStateAlerts() error {
	if !t.IsShared() {
		return nil
	}
	dids, err := t.loadCacheFile()
	if err != nil {
		return err
	}
	var notFound []string
	for _, did := range dids {
		_, err = os.Stat("/dev/disk/by-id/scsi-" + did)
		if errors.Is(err, os.ErrNotExist) {
			notFound = append(notFound, did)
		}
	}
	if notFound != nil {
		slices.Sort(notFound)
		t.StatusLog().Warn("md members missing: %s", strings.Join(notFound, ","))
	}
	t.Log().Tracef("loaded disk ids from cache: %s", dids)
	return nil
}
