//go:build linux

package lvm2

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/rs/zerolog"

	"github.com/opensvc/om3/v3/util/capabilities"
	"github.com/opensvc/om3/v3/util/command"
	"github.com/opensvc/om3/v3/util/device"
	"github.com/opensvc/om3/v3/util/file"
	"github.com/opensvc/om3/v3/util/funcopt"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/sessioncache"
	"github.com/opensvc/om3/v3/util/sizeconv"
)

type (
	VG struct {
		driver
		VGName string
		log    *zerolog.Logger
	}
	VGAttrIndex uint8
	VGAttrs     string
	VGAttr      rune
)

const (
	VGAttrIndexPermissions VGAttrIndex = 0
	VGAttrIndexResizeable  VGAttrIndex = iota
	VGAttrIndexExported
	VGAttrIndexPartial
	VGAttrIndexAllocationPolicy
	VGAttrIndexClusteredOrShared
)

const (
	// State attrs field

	VGAttrStateWriteable       VGAttr = 'w'
	VGAttrStateReadOnly        VGAttr = 'r'
	VGAttrStateResizeable      VGAttr = 'z'
	VGAttrStateExported        VGAttr = 'x'
	VGAttrStatePartial         VGAttr = 'p'
	VGAttrStateAllocContiguous VGAttr = 'c'
	VGAttrStateAllocCling      VGAttr = 'l'
	VGAttrStateAllocNormal     VGAttr = 'n'
	VGAttrStateAllocAnywhere   VGAttr = 'a'
	VGAttrStateClustered       VGAttr = 'c'
	VGAttrStateShared          VGAttr = 's'
)

func NewVG(vg string, opts ...funcopt.O) *VG {
	t := VG{
		VGName: vg,
	}
	_ = funcopt.Apply(&t, opts...)
	return &t
}

func (t *VG) FQN() string {
	return t.VGName
}

func (t *VG) Activate(ctx context.Context) error {
	return t.change(ctx, []string{"-ay"})
}

// ActivateLVs activates the volumes of the group named, and no other.
func (t *VG) ActivateLVs(ctx context.Context, names []string) error {
	return t.changeLVs(ctx, "-ay", names)
}

// DeactivateLVs deactivates the volumes of the group named, and no other.
func (t *VG) DeactivateLVs(ctx context.Context, names []string) error {
	return t.changeLVs(ctx, "-an", names)
}

func (t *VG) changeLVs(ctx context.Context, option string, names []string) error {
	if len(names) == 0 {
		return nil
	}
	args := []string{option}
	for _, name := range names {
		args = append(args, t.VGName+"/"+name)
	}
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("lvchange"),
		command.WithArgs(args),
		command.WithLogger(t.Log()),
		command.WithCommandLogLevel(zerolog.InfoLevel),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithStderrLogLevel(zerolog.ErrorLevel),
	)
	cmd.Run()
	clearCache()
	if cmd.ExitCode() != 0 {
		return fmt.Errorf("%s error %d", cmd, cmd.ExitCode())
	}
	return nil
}

func (t *VG) Deactivate(ctx context.Context) error {
	return t.change(ctx, []string{"-an"})
}

func (t *VG) ImportDevices(ctx context.Context) error {
	if v, err := file.ExistsAndRegular("/etc/lvm/devices/system.devices"); err != nil {
		return err
	} else if !v {
		return nil
	}
	return t.importDevices(ctx)
}

func (t *VG) importDevices(ctx context.Context) error {
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("vgimportdevices"),
		// --foreign for a vg of another system id, which the start imports
		// the devices of before it takes the vg.
		command.WithVarArgs("--foreign", t.VGName),
		command.WithLogger(t.Log()),
		command.WithCommandLogLevel(zerolog.InfoLevel),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithStderrLogLevel(zerolog.ErrorLevel),
	)
	err := cmd.Run()
	if errors.Is(err, exec.ErrNotFound) {
		// The lvm of the distribution does without the devices file.
		return nil
	}
	clearCache()
	if cmd.ExitCode() != 0 {
		return fmt.Errorf("%s error %d", cmd, cmd.ExitCode())
	}
	return nil
}

func (t *VG) change(ctx context.Context, args []string) error {
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("vgchange"),
		command.WithArgs(append(args, t.VGName)),
		command.WithLogger(t.Log()),
		command.WithCommandLogLevel(zerolog.InfoLevel),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithStderrLogLevel(zerolog.ErrorLevel),
	)
	cmd.Run()
	clearCache()
	if cmd.ExitCode() != 0 {
		return fmt.Errorf("%s error %d", cmd, cmd.ExitCode())
	}
	return nil
}

func (t *VG) AddNodeTag(ctx context.Context) error {
	return t.AddTag(ctx, "@"+hostname.Hostname())
}

func (t *VG) DelNodeTag(ctx context.Context) error {
	return t.DelTag(ctx, "@"+hostname.Hostname())
}

func (t *VG) DelTag(ctx context.Context, s string) error {
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("vgchange"),
		command.WithVarArgs("--deltag", s, t.VGName),
		command.WithLogger(t.Log()),
		command.WithCommandLogLevel(zerolog.InfoLevel),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithStderrLogLevel(zerolog.ErrorLevel),
	)
	cmd.Run()
	clearCache()
	if cmd.ExitCode() != 0 {
		return fmt.Errorf("%s error %d", cmd, cmd.ExitCode())
	}
	return nil
}

func (t *VG) AddTag(ctx context.Context, s string) error {
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("vgchange"),
		command.WithVarArgs("--addtag", s, t.VGName),
		command.WithLogger(t.Log()),
		command.WithCommandLogLevel(zerolog.InfoLevel),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithStderrLogLevel(zerolog.ErrorLevel),
	)
	cmd.Run()
	clearCache()
	if cmd.ExitCode() != 0 {
		return fmt.Errorf("%s error %d", cmd, cmd.ExitCode())
	}
	return nil
}

func (t *VG) CachedDevicesShow(ctx context.Context) (*VGInfo, error) {
	var (
		err error
		out []byte
	)
	data := ShowData{}
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("vgs"),
		command.WithArgs(reportArgs("-o", "devices")),
		command.WithLogger(t.Log()),
		command.WithCommandLogLevel(zerolog.TraceLevel),
		command.WithStdoutLogLevel(zerolog.TraceLevel),
		command.WithStderrLogLevel(zerolog.TraceLevel),
		command.WithBufferedStdout(),
	)
	if out, err = sessioncache.Output(cmd, "vgs-devices"); err != nil {
		return nil, err
	}
	if data, err = parseReport(out); err != nil {
		return nil, err
	}
	if len(data.Report) != 1 {
		return nil, fmt.Errorf("vgs: no report")
	}
	for _, d := range data.Report[0].VG {
		if d.VGName == t.VGName {
			return &d, nil
		}
	}
	return nil, fmt.Errorf("%w: %s", ErrExist, t.VGName)
}

// CachedNormalShow retrieves cached volume group information, unmarshals the output data,
// and filters by the specified VGName.
//
// It uses the command: vgs --reportformat json -o "+tags,pv_name", or its text
// report on a lvm making no json one, see reportArgs.
// => The following cmd output will return 2 entries when t.VGName == "data"
//
//	{
//	  "report": [
//	    {"vg": [
//	       {"vg_name": "data", "pv_count": "1", "lv_count": "0", "snap_count": "0", "vg_attr": "wz--n-","vg_size": "<5.00g", "vg_free": "<5.00g", "vg_tags": "local", "pv_name": "/dev/vdb"},
//	       {"vg_name": "data", "pv_count": "1", "lv_count": "0", "snap_count": "0", "vg_attr": "wz--n-","vg_size": "<5.00g", "vg_free": "<5.00g", "vg_tags": "local", "pv_name": "/dev/vdc"},
//	       {"vg_name": "root", "pv_count": "1", "lv_count": "2", "snap_count": "0", "vg_attr": "wz--n-","vg_size": "<38.75g", "vg_free": "0 ", "vg_tags": "local", "pv_name": "/dev/vda3"}
//	   ]}
//	  ]
//	}
func (t *VG) CachedNormalShow(ctx context.Context) (l []VGInfo, err error) {
	var out []byte
	data := ShowData{}
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("vgs"),
		command.WithArgs(reportArgs("-o", "+tags,pv_name")),
		command.WithLogger(t.Log()),
		command.WithCommandLogLevel(zerolog.TraceLevel),
		command.WithStdoutLogLevel(zerolog.TraceLevel),
		command.WithStderrLogLevel(zerolog.TraceLevel),
		command.WithBufferedStdout(),
	)
	if out, err = sessioncache.Output(cmd, "vgs"); err != nil {
		return
	}
	if data, err = parseReport(out); err != nil {
		return
	}
	if len(data.Report) != 1 {
		err = fmt.Errorf("vgs: no report")
		return
	}
	for _, d := range data.Report[0].VG {
		if d.VGName == t.VGName {
			l = append(l, d)
		}
	}
	if len(l) == 0 {
		err = fmt.Errorf("%w: %s", ErrExist, t.VGName)
	}
	return
}

func (t *VG) Show(ctx context.Context, fields string) (*VGInfo, error) {
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("vgs"),
		// --units b --nosuffix because the default display rounds, and
		// prefixes a "<" when it rounded up.
		command.WithArgs(reportArgs("--units", "b", "--nosuffix", "-o", fields, t.VGName)),
		command.WithLogger(t.Log()),
		command.WithCommandLogLevel(zerolog.TraceLevel),
		command.WithStdoutLogLevel(zerolog.TraceLevel),
		command.WithStderrLogLevel(zerolog.TraceLevel),
		command.WithBufferedStdout(),
	)
	if err := cmd.Run(); err != nil {
		if cmd.ExitCode() == 5 {
			return nil, fmt.Errorf("%w: %s", ErrExist, t.VGName)
		}
		return nil, err
	}
	data, err := parseReport(cmd.Stdout())
	if err != nil {
		return nil, err
	}
	if len(data.Report) == 1 && len(data.Report[0].VG) == 1 {
		return &data.Report[0].VG[0], nil
	}
	return nil, fmt.Errorf("%w: %s", ErrExist, t.VGName)
}

// Size is the bytes the volume group offers to its logical volumes. It is
// less than what its physical volumes hold, by the metadata lvm keeps and by
// what does not fill a whole extent.
func (t *VG) Size(ctx context.Context) (int64, error) {
	info, err := t.Show(ctx, "vg_size")
	if err != nil {
		return 0, err
	}
	return info.Size()
}

// Free is the bytes of the group nothing has taken yet, rounded down to a
// whole number of extents.
//
// Rounded down, where every other size om asks for is rounded up: this is
// what is there, not what is wanted, and a caller asking for all of it must
// ask for a size that fits. lvcreate rounds a size up to the next extent, so
// a byte count that is not a whole number of them is one extent more than the
// group has.
func (t *VG) Free(ctx context.Context) (int64, error) {
	info, err := t.Show(ctx, "vg_free,vg_extent_size")
	if err != nil {
		return 0, err
	}
	free, err := info.Free()
	if err != nil {
		return 0, err
	}
	extent, err := sizeconv.FromSize(strings.TrimLeft(info.VGExtSize, "<>+"))
	if err != nil || extent <= 0 {
		return free, nil
	}
	return free / extent * extent, nil
}

// PEStart is the offset of the first extent of the physical volume of a group
// of one: the bytes the group keeps of its device for its metadata, before
// the extents it hands out.
//
// It is what the group keeps for itself whatever the device holds, where the
// gap between the device and the group counts, once the device has grown and
// the group has not been grown onto it, the growth itself. lvm reports the
// size of the physical volume as its extents, so that gap says nothing either.
func (t *VG) PEStart(ctx context.Context) (int64, error) {
	info, err := t.Show(ctx, "pe_start")
	if err != nil {
		return 0, err
	}
	return info.PEStartBytes()
}

// ExtentSize is the bytes of the unit a volume group hands out. A logical
// volume is a whole number of them, so a group asked for a size that is not
// has to round up or the volume does not fit.
func (t *VG) ExtentSize(ctx context.Context) (int64, error) {
	info, err := t.Show(ctx, "vg_extent_size")
	if err != nil {
		return 0, err
	}
	return sizeconv.FromSize(strings.TrimLeft(info.VGExtSize, "<>+"))
}

// ResizePV makes the volume group use the current size of one of its physical
// volumes.
//
// A size of 0 takes the whole device, which is what a group growing onto a
// device that just grew wants. A size is set explicitly to give space back,
// which lvm refuses if extents beyond it are in use.
func (t *VG) ResizePV(ctx context.Context, pv string, size int64) error {
	args := make([]string, 0)
	if size > 0 {
		args = append(args, "--setphysicalvolumesize", fmt.Sprintf("%db", sizeconv.RoundUp(size, 512)))
	}
	args = append(args, pv)
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("pvresize"),
		command.WithVarArgs(args...),
		command.WithLogger(t.Log()),
		command.WithCommandLogLevel(zerolog.InfoLevel),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithStderrLogLevel(zerolog.ErrorLevel),
	)
	if err := cmd.Run(); err != nil {
		return err
	}
	if cmd.ExitCode() != 0 {
		return fmt.Errorf("%s error %d", cmd, cmd.ExitCode())
	}
	return nil
}

func (t *VG) Attrs(ctx context.Context) (VGAttrs, error) {
	vgL, err := t.CachedNormalShow(ctx)
	switch {
	case errors.Is(err, ErrExist):
		return "", nil
	case err != nil:
		return "", err
	default:
		if len(vgL) == 0 {
			return "", ErrExist
		}
		return VGAttrs(vgL[0].VGAttr), nil
	}
}

func (t *VG) Tags(ctx context.Context) ([]string, error) {
	vgL, err := t.CachedNormalShow(ctx)
	switch {
	case errors.Is(err, ErrExist):
		return []string{}, nil
	case err != nil:
		return []string{}, err
	default:
		if len(vgL) == 0 {
			return []string{}, nil
		}
		return strings.Split(vgL[0].VGTags, ","), nil
	}
}

func (t *VG) HasTag(ctx context.Context, s string) (bool, error) {
	tags, err := t.Tags(ctx)
	if err != nil {
		return false, err
	}
	for _, tag := range tags {
		if tag == s {
			return true, nil
		}
	}
	return false, nil
}

func (t *VG) HasNodeTag(ctx context.Context) (bool, error) {
	return t.HasTag(ctx, hostname.Hostname())
}

func (t VGAttrs) Attr(index VGAttrIndex) VGAttr {
	if len(t) < int(index)+1 {
		return ' '
	}
	return VGAttr(t[index])
}

func (t *VG) Exists(ctx context.Context) (bool, error) {
	_, err := t.CachedNormalShow(ctx)
	switch {
	case errors.Is(err, ErrExist):
		return false, nil
	case err != nil:
		return false, err
	default:
		return true, nil
	}
}

func (t *VG) IsActive(ctx context.Context) (bool, error) {
	/*
		if attrs, err := t.Attrs(ctx); err != nil {
			return false, err
		} else {
			return attrs.Attr(VGAttrIndexState) == VGAttrStateActive, nil
		}
	*/
	return false, nil
}

func (t *VG) Devices(ctx context.Context) (device.L, error) {
	l := make(device.L, 0)
	data, err := t.CachedDevicesShow(ctx)
	if err != nil {
		return nil, err
	}
	for _, s := range strings.Fields(data.Devices) {
		path := strings.Split(s, "(")[0]
		dev := device.New(path, device.WithLogger(t.Log()))
		l = append(l, dev)
	}
	return l, nil
}

// pvName returns the name vgcreate knows the device pv by. lvm takes the names
// of the devices from udev, and a recent one (2.03.24 does, 2.03.16 does not)
// refuses a link udev did not make, as the one a disk.loop exposes its device
// by: a link to a loop device is given by the name of the kernel. The other
// links, as a /dev/mapper one, are the ones of udev and are left.
func pvName(pv string) string {
	dev, err := filepath.EvalSymlinks(pv)
	if err != nil || !strings.HasPrefix(filepath.Base(dev), "loop") {
		return pv
	}
	return dev
}

func (t *VG) Create(ctx context.Context, size string, pvs []string, options []string) error {
	if i, err := sizeconv.FromSize(size); err == nil {
		// default unit is not "B", explicitly tell
		size = fmt.Sprintf("%dB", i)
	}
	args := make([]string, 0)
	args = append(args, t.VGName)
	for _, pv := range pvs {
		args = append(args, pvName(pv))
	}
	args = append(args, options...)
	args = append(args, "--yes")
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("vgcreate"),
		command.WithArgs(args),
		command.WithLogger(t.Log()),
		command.WithCommandLogLevel(zerolog.InfoLevel),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithStderrLogLevel(zerolog.ErrorLevel),
	)
	cmd.Run()
	clearCache()
	if cmd.ExitCode() != 0 {
		return fmt.Errorf("%s error %d", cmd, cmd.ExitCode())
	}
	return nil
}

// DisableAutoActivation tells lvm not to activate the volumes of the group by
// itself, at boot or when their devices appear. An activation by om, a direct
// one, is not concerned. A lvm knowing no such property leaves the group as it
// is, and may activate it, as auto_activation_volume_list in lvm.conf allows.
func (t *VG) DisableAutoActivation(ctx context.Context) error {
	if !capabilities.Has(AutoActivationCapability) {
		return nil
	}
	return t.change(ctx, []string{"--setautoactivation", "n"})
}

func (t *VG) Wipe() error {
	return nil
}

func (t *VG) Remove(ctx context.Context, args []string) error {
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("vgremove"),
		command.WithArgs(append(args, t.VGName)),
		command.WithLogger(t.Log()),
		command.WithCommandLogLevel(zerolog.InfoLevel),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithStderrLogLevel(zerolog.ErrorLevel),
	)
	cmd.Run()
	clearCache()
	if cmd.ExitCode() != 0 {
		return fmt.Errorf("%s error %d", cmd, cmd.ExitCode())
	}
	return nil
}

// RemovePVs removes the lvm label of the physical volumes pvs, freed by the
// removal of their group. A vgcreate labels the devices it is given, so the
// group removed, the label is all that is left of it on them.
func (t *VG) RemovePVs(ctx context.Context, pvs device.L) error {
	if len(pvs) == 0 {
		return nil
	}
	args := []string{"--yes"}
	for _, pv := range pvs {
		args = append(args, pv.Path())
	}
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("pvremove"),
		command.WithArgs(args),
		command.WithLogger(t.Log()),
		command.WithCommandLogLevel(zerolog.InfoLevel),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithStderrLogLevel(zerolog.ErrorLevel),
	)
	cmd.Run()
	clearCache()
	if cmd.ExitCode() != 0 {
		return fmt.Errorf("%s error %d", cmd, cmd.ExitCode())
	}
	return nil
}

func (t *VG) PVs(ctx context.Context) (device.L, error) {
	l := make(device.L, 0)
	vgL, err := t.CachedNormalShow(ctx)
	switch {
	case errors.Is(err, ErrExist):
		return l, nil
	case err != nil:
		return l, err
	}
	for _, vg := range vgL {
		for _, s := range strings.Split(vg.PVName, ",") {
			l = append(l, device.New(s, device.WithLogger(t.Log())))
		}
	}
	return l, nil
}

// ActiveLVDevices returns the device-mapper devices of the active logical
// volumes of the volume group, its own only: the name of a device-mapper
// device of a logical volume escapes a "-" of the group and of the volume
// names as "--", so the devices of the group "app-db", "app--db-lv", start
// as the ones of the group "app" do, and are told apart by the group their
// name says, dmVGName.
func (t *VG) ActiveLVDevices() (device.L, error) {
	l := make(device.L, 0)
	pattern := "/dev/mapper/" + strings.ReplaceAll(t.VGName, "-", "--") + "-*"
	matches, err := filepath.Glob(pattern)
	if err != nil {
		return l, err
	}
	for _, p := range matches {
		if vg, ok := dmVGName(filepath.Base(p)); !ok || vg != t.VGName {
			continue
		}
		switch {
		case strings.Contains(p, "_rimage_"), strings.Contains(p, "_rmeta_"):
			continue
		case strings.Contains(p, "_mimage_"), strings.Contains(p, "_mlog_"), strings.HasSuffix(p, "_mlog"):
			continue
		}
		l = append(l, device.New(p, device.WithLogger(t.Log())))
	}
	return l, nil
}

// dmVGName returns the volume group the name of the device-mapper device of
// a logical volume says, unescaped: what precedes the first "-" not doubled,
// a doubled one being a "-" of the name. A name with no such "-" is no
// logical volume one.
func dmVGName(name string) (string, bool) {
	for i := 0; i < len(name); i++ {
		if name[i] != '-' {
			continue
		}
		if i+1 < len(name) && name[i+1] == '-' {
			i++
			continue
		}
		return strings.ReplaceAll(name[:i], "--", "-"), true
	}
	return "", false
}

// LVInfos retrieves information about logical volumes (LVs) in the volume group (VG)
// as a list of LVInfo structures.
// It runs the "lvs" command with JSON output format and processes the result.
// Returns an error if the command fails.
func (t *VG) LVInfos(ctx context.Context) ([]LVInfo, error) {
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("lvs"),
		command.WithArgs(reportArgs(t.VGName)),
		command.WithLogger(t.Log()),
		command.WithCommandLogLevel(zerolog.TraceLevel),
		command.WithStdoutLogLevel(zerolog.TraceLevel),
		command.WithStderrLogLevel(zerolog.TraceLevel),
		command.WithBufferedStdout(),
	)
	if err := cmd.Run(); err != nil {
		if cmd.ExitCode() == 5 {
			return nil, ErrExist
		}
		return nil, err
	}
	data, err := parseReport(cmd.Stdout())
	if err != nil {
		return nil, err
	}
	if len(data.Report) == 1 {
		return data.Report[0].LV, nil
	}
	return nil, nil
}

// GetLVSummary counts the volumes of the group an activation of the group
// activates: not the ones flagged to be skipped, as the snapshots the syncs keep,
// nor the ones named in except.
func (t *VG) GetLVSummary(ctx context.Context, except ...string) (LVSummary, error) {
	lvInfos, err := t.LVInfos(ctx)
	if err != nil {
		return LVSummary{}, err
	}
	return summaryOf(lvInfos, except), nil
}

func summaryOf(lvInfos []LVInfo, except []string) LVSummary {
	var result LVSummary
	for _, lvInfo := range lvInfos {
		attrs := LVAttrs(lvInfo.LVAttr)
		if attrs.Attr(LVAttrIndexSkipActivation) == LVAttrSkipActivation || slices.Contains(except, lvInfo.LVName) {
			continue
		}
		result.Total++
		if attrs.Attr(LVAttrIndexState) == LVAttrStateActive {
			result.Activated++
		} else {
			result.Inactive = append(result.Inactive, lvInfo.LVName)
		}
	}
	return result
}

func (t *VG) NeedActivate(s LVSummary) bool {
	return s.Total > 0 && s.Activated < s.Total
}
