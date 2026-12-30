//go:build linux

package lvm2

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/rs/zerolog"

	"github.com/opensvc/om3/v3/util/capabilities"
	"github.com/opensvc/om3/v3/util/command"
	"github.com/opensvc/om3/v3/util/device"
	"github.com/opensvc/om3/v3/util/file"
	"github.com/opensvc/om3/v3/util/funcopt"
	"github.com/opensvc/om3/v3/util/sizeconv"
)

type (
	LVInfo struct {
		LVName          string `json:"lv_name"`
		VGName          string `json:"vg_name"`
		LVAttr          string `json:"lv_attr"`
		LVSize          string `json:"lv_size"`
		Origin          string `json:"origin"`
		DataPercent     string `json:"data_percent"`
		CopyPercent     string `json:"copy_percent"`
		MetadataPercent string `json:"metadata_percent"`
		MetadataDevices string `json:"metadata_devices"`
		MovePV          string `json:"move_pv"`
		ConvertPV       string `json:"convert_pv"`
		MirrorLog       string `json:"mirror_log"`
		Devices         string `json:"devices"`

		// SegType is the type of the volume, as thin, which is not
		// snapshotted as a linear one is.
		SegType string `json:"segtype"`

		// PoolLV is the thin pool a thin volume is in, empty for
		// another volume.
		PoolLV string `json:"pool_lv"`
	}
	LV struct {
		driver
		LVName string
		VGName string
	}
	LVAttrIndex uint8
	LVAttrs     string
	LVAttr      rune
)

const (
	LVAttrIndexType        LVAttrIndex = 0
	LVAttrIndexPermissions LVAttrIndex = iota
	LVAttrIndexAllocationPolicy
	LVAttrIndexAllocationFixedMinor
	LVAttrIndexState
	LVAttrIndexDeviceOpen
	LVAttrIndexTargetType
	LVAttrIndexZeroDataBlocks
	LVAttrIndexVolumeHealth
	LVAttrIndexSkipActivation
)

const (
	// State attrs field (index 4)

	LVAttrStateActive                               LVAttr = 'a'
	LVAttrStateHistorical                           LVAttr = 'h'
	LVAttrStateSuspended                            LVAttr = 's'
	LVAttrStateInvalidSnapshot                      LVAttr = 'I'
	LVAttrStateSuspendedSnapshot                    LVAttr = 'S'
	LVAttrStateSnapshotMergeFailed                  LVAttr = 'm'
	LVAttrStateSuspendedSnapshotMergeFailed         LVAttr = 'M'
	LVAttrStateMappedDevicePresentWithoutTable      LVAttr = 'd'
	LVAttrStateMappedDevicePresentWithInactiveTable LVAttr = 'i'
	LVAttrStateThinPoolCheckNeeded                  LVAttr = 'c'
	LVAttrStateSuspendedThinPoolCheckNeeded         LVAttr = 'C'
	LVAttrStateUnknown                              LVAttr = 'X'

	// LVAttrSkipActivation flags a volume an activation skips, unless told
	// to ignore the flag.
	LVAttrSkipActivation LVAttr = 'k'
)

func DMDevPath(vg, lv string) string {
	return "/dev/mapper/" + DMName(vg, lv)
}

func DMName(vg, lv string) string {
	lv = strings.ReplaceAll(lv, "-", "--")
	vg = strings.ReplaceAll(vg, "-", "--")
	return vg + "-" + lv
}

func NewLV(vg string, lv string, opts ...funcopt.O) *LV {
	t := LV{
		VGName: vg,
		LVName: lv,
	}
	_ = funcopt.Apply(&t, opts...)
	return &t
}

func (t LV) FQN() string {
	return fmt.Sprintf("%s/%s", t.VGName, t.LVName)
}

func (t LV) DevPath() string {
	return fmt.Sprintf("/dev/%s/%s", t.VGName, t.LVName)
}

func (t *LV) Activate(ctx context.Context) error {
	return t.change(ctx, []string{"-ay"})
}

// DisableAutoActivation tells lvm not to activate the volume by itself, as the
// DisableAutoActivation of a volume group does. lvcreate refuses the option for
// the raid and the thin volumes, the pools and the snapshots, which lvchange
// takes: it is for a volume made already.
func (t *LV) DisableAutoActivation(ctx context.Context) error {
	if !capabilities.Has(AutoActivationCapability) {
		return nil
	}
	return t.change(ctx, []string{"--setautoactivation", "n"})
}

// SetsAutoActivation says the vgcreate or lvcreate options args choose the
// activation by lvm itself, which is then not to be changed.
func SetsAutoActivation(args []string) bool {
	return slices.ContainsFunc(args, func(s string) bool {
		return s == "--setautoactivation" || strings.HasPrefix(s, "--setautoactivation=")
	})
}

// ActivateToWipe activates the volume whatever volume_list in lvm.conf lets
// this node activate, as the volumes of the groups tagged with the node, which
// a stopped volume group is not, and whatever its activation skip flag. lvm
// filters or skips an activation silently, with an exit code of 0. The
// configuration given is for this command only.
//
// lvm before 2.02.99 knows neither the flag nor the option ignoring it.
func (t *LV) ActivateToWipe(ctx context.Context) error {
	args := []string{"-ay", "--config", fmt.Sprintf(`activation { volume_list=["%s"] }`, t.VGName)}
	code, err := t.changeCode(ctx, append(args, "-K"))
	if code == exitInvalidCommandLine {
		return t.change(ctx, args)
	}
	return err
}

func (t *LV) Deactivate(ctx context.Context) error {
	return t.change(ctx, []string{"-an"})
}

func (t *LV) change(ctx context.Context, args []string) error {
	_, err := t.changeCode(ctx, args)
	return err
}

// changeCode runs lvchange with args on the volume, and returns its exit code.
func (t *LV) changeCode(ctx context.Context, args []string) (int, error) {
	fqn := t.FQN()
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("lvchange"),
		command.WithArgs(append(args, fqn)),
		command.WithLogger(t.Log()),
		command.WithCommandLogLevel(zerolog.InfoLevel),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithStderrLogLevel(zerolog.ErrorLevel),
	)
	cmd.Run()

	// deactivating the last lv of a vg changes it's activation state
	clearCache()

	if cmd.ExitCode() != 0 {
		return cmd.ExitCode(), fmt.Errorf("%s error %d", cmd, cmd.ExitCode())
	}
	return 0, nil
}

func (t *LV) Show(ctx context.Context) (*LVInfo, error) {
	fqn := t.FQN()
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("lvs"),
		// --units b --nosuffix because the default display rounds, and
		// prefixes a "<" when it rounded up: a 5364514816 bytes volume
		// reports "<5.00g", which is neither parsable nor its size.
		command.WithArgs(reportArgs("--units", "b", "--nosuffix", "-o", "+segtype,pool_lv", fqn)),
		command.WithLogger(t.Log()),
		command.WithCommandLogLevel(zerolog.TraceLevel),
		command.WithStdoutLogLevel(zerolog.TraceLevel),
		command.WithStderrLogLevel(zerolog.TraceLevel),
		command.WithBufferedStdout(),
	)
	if err := cmd.Run(); err != nil {
		if cmd.ExitCode() == 5 {
			return nil, fmt.Errorf("%w: %s", ErrExist, fqn)
		}
		return nil, err
	}
	rows, err := lvRows(cmd.Stdout())
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("%w: %s", ErrExist, fqn)
	}
	// The rows differ by the fields of their segment only, and SegType is
	// the one a caller reads: a thin volume, or a thin pool, has a single
	// segment.
	return &rows[0], nil
}

// lvRows returns the rows of a report of lvs on one volume.
//
// lvs prints a row per segment of the volume when a field asked is one of the
// segments, as segtype and devices are. A volume extended has several, when
// the extents following its last ones are not free, or on another physical
// volume.
func lvRows(b []byte) ([]LVInfo, error) {
	data, err := parseReport(b)
	if err != nil {
		return nil, err
	}
	l := make([]LVInfo, 0)
	for _, report := range data.Report {
		l = append(l, report.LV...)
	}
	return l, nil
}

func (t *LV) Attrs(ctx context.Context) (LVAttrs, error) {
	lvInfo, err := t.Show(ctx)
	switch {
	case errors.Is(err, ErrExist):
		return "", nil
	case err != nil:
		return "", err
	default:
		return LVAttrs(lvInfo.LVAttr), nil
	}
}

func (t LVAttrs) Attr(index LVAttrIndex) LVAttr {
	if len(t) < int(index)+1 {
		return ' '
	}
	return LVAttr(t[index])
}

func (t *LV) Exists(ctx context.Context) (bool, error) {
	_, err := t.Show(ctx)
	switch {
	case errors.Is(err, ErrExist):
		return false, nil
	case err != nil:
		return false, err
	default:
		return true, nil
	}
}

func (t *LV) IsActive(ctx context.Context) (bool, error) {
	if attrs, err := t.Attrs(ctx); err != nil {
		return false, err
	} else {
		return attrs.Attr(LVAttrIndexState) == LVAttrStateActive, nil
	}
}

func (t *LV) Devices(ctx context.Context) (device.L, error) {
	l, err := t.devices(ctx, "devices,metadata_devices")
	if err != nil && !capabilities.Has(JSONCapability) {
		// lvm before 2.02.133 does not know the metadata_devices field.
		return t.devices(ctx, "devices")
	}
	return l, err
}

// devices returns the devices the fields of lvs say the volume is on.
func (t *LV) devices(ctx context.Context, fields string) (device.L, error) {
	fqn := t.FQN()
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("lvs"),
		command.WithArgs(reportArgs("-o", fields, fqn)),
		command.WithLogger(t.Log()),
		command.WithStdoutLogLevel(zerolog.TraceLevel),
		command.WithStderrLogLevel(zerolog.TraceLevel),
		command.WithBufferedStdout(),
	)
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	rows, err := lvRows(cmd.Stdout())
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("lv %s not found", fqn)
	}
	l := make(device.L, 0)
	for _, path := range t.devicePaths(rows) {
		l = append(l, device.New(path, device.WithLogger(t.Log())))
	}
	return l, nil
}

// devicePaths returns the paths of the devices the segments of the volume are
// on, each once: the segments of a volume extended in its volume group are
// often on the same physical volume.
func (t *LV) devicePaths(rows []LVInfo) []string {
	l := make([]string, 0)
	for _, row := range rows {
		devices := strings.Split(row.Devices, ",")
		devices = append(devices, strings.Split(row.MetadataDevices, ",")...)
		for _, s := range devices {
			if s == "" {
				continue
			}
			path := strings.Split(s, "(")[0]
			if !strings.HasPrefix(path, "/") {
				// implicitly a lv name in the same vg
				// convert to a DeviceMapper devpath
				// (rmeta are not exposed as /dev/<vg>/<lv>)
				path = DMDevPath(t.VGName, path)
			}
			if !slices.Contains(l, path) {
				l = append(l, path)
			}
		}
	}
	return l
}

// create runs lvcreate with args, its stderr logged at stderrLevel.
//
// lvm before 2.02.99 has no activation skip flag, thus no -k, and lvcreate has
// --yes since a later one, which asks before it wipes the signatures it finds.
func (t *LV) create(ctx context.Context, args []string, stderrLevel zerolog.Level) error {
	run := func(args []string) (int, error) {
		cmd := command.New(
			command.WithContext(ctx),
			command.WithName("lvcreate"),
			command.WithArgs(args),
			command.WithLogger(t.Log()),
			command.WithCommandLogLevel(zerolog.InfoLevel),
			command.WithStdoutLogLevel(zerolog.InfoLevel),
			command.WithStderrLogLevel(stderrLevel),
		)
		cmd.Run()
		if code := cmd.ExitCode(); code != 0 {
			return code, fmt.Errorf("%s error %d", cmd, code)
		}
		return 0, nil
	}
	code, err := run(args)
	if code == exitInvalidCommandLine && !capabilities.Has(JSONCapability) {
		_, err = run(slices.DeleteFunc(slices.Clone(args), func(s string) bool {
			return s == "--yes" || s == "-kn"
		}))
	}
	return err
}

// Create makes the logical volume, of the size given as the configuration
// spells it.
//
// A share of the volume group is what lvm2 computes, from an extent count, so
// it is handed over as written. Everything else is a count of bytes, and the
// unit is spelled out because lvcreate does not default to bytes.
func (t *LV) Create(ctx context.Context, size string, args []string) error {
	if strings.Contains(size, "%") {
		args = append(args, "-l", size)
	} else if i, err := sizeconv.FromSize(size); err == nil {
		args = append(args, "-L", fmt.Sprintf("%dB", i))
	} else {
		args = append(args, "-L", size)
	}
	return t.create(ctx, append(args, "--yes", "-n", t.LVName, t.VGName), zerolog.ErrorLevel)
}

// CreateThin makes the logical volume a thin volume of the thin pool named
// pool, in the same volume group, of the size it is seen with. A share of the
// volume group is no size a thin volume is made with.
func (t *LV) CreateThin(ctx context.Context, size string, pool string, args []string) error {
	i, err := sizeconv.FromSize(size)
	if err != nil {
		return fmt.Errorf("thin volume size %s: %w", size, err)
	}
	args = append(args, "-V", fmt.Sprintf("%dB", i), "--thinpool", pool)
	// lvm warns on stderr of a pool the volumes overcommit, which the
	// sysadmin chose, and a failure is the error returned.
	return t.create(ctx, append(args, "--yes", "-n", t.LVName, t.VGName), zerolog.WarnLevel)
}

// CreateSnapshot creates the snapshot name of the volume, and returns it. A
// thin volume is snapshotted in its pool, and size is ignored. A thick one is
// given size bytes to hold what is written to the volume while the snapshot
// lives: lvm drops a snapshot running out of it.
//
// Taking the snapshot suspends the volume, which freezes the filesystem on it
// first, so the snapshot holds a clean filesystem.
func (t *LV) CreateSnapshot(ctx context.Context, name string, size int64) (*LV, error) {
	info, err := t.Show(ctx)
	if err != nil {
		return nil, err
	}
	args := []string{"--yes", "-s", "-n", name}
	if info.SegType == "thin" {
		// Activated, which a thin snapshot is not by default.
		args = append(args, "-kn")
	} else {
		// lvm takes a size in sectors, and rounds it up to its extents.
		const mib = 1024 * 1024
		args = append(args, "-L", fmt.Sprintf("%dm", (size+mib-1)/mib))
	}
	// lvm warns on stderr of what it does anyway, as a thin pool
	// overcommitted, and a failure is the error returned.
	if err := t.create(ctx, append(args, t.FQN()), zerolog.WarnLevel); err != nil {
		return nil, err
	}
	return NewLV(t.VGName, name, WithLogger(t.Log())), nil
}

// LVOfDevice returns the logical volume dev is, and nil when it is none, or
// when lvm is not installed.
func LVOfDevice(ctx context.Context, dev string, opts ...funcopt.O) (*LV, error) {
	if _, err := exec.LookPath("lvs"); err != nil {
		return nil, nil
	}
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("lvs"),
		command.WithArgs(reportArgs("-o", "vg_name,lv_name", dev)),
		command.WithCommandLogLevel(zerolog.TraceLevel),
		command.WithStdoutLogLevel(zerolog.TraceLevel),
		command.WithStderrLogLevel(zerolog.TraceLevel),
		command.WithBufferedStdout(),
	)
	if err := cmd.Run(); err != nil {
		// lvs refuses a device that is no logical volume, with a code
		// depending on the version, which is no error of the caller's.
		return nil, nil
	}
	data, err := parseReport(cmd.Stdout())
	if err != nil {
		return nil, err
	}
	if len(data.Report) != 1 || len(data.Report[0].LV) != 1 {
		return nil, nil
	}
	info := data.Report[0].LV[0]
	return NewLV(info.VGName, info.LVName, opts...), nil
}

// Wipe erases the signatures of the volume, and zeroes its end, so the
// extents it frees hand nothing of what it held to the next volume made on
// them.
func (t *LV) Wipe(ctx context.Context) error {
	path := t.DevPath()
	if !file.Exists(path) {
		t.Log().Infof("skip wipe: %s does not exist", path)
		return nil
	}
	if err := t.ZeroTail(ctx); err != nil {
		return err
	}
	dev := device.New(path, device.WithLogger(t.Log()))
	return dev.Wipe(ctx)
}

// ZeroTail zeroes the last device.TailWipeSize bytes of the volume. lvcreate wipes
// the signatures its libblkid knows, and zeroes the first 4 KiB: on an older
// distribution, the drbd metadata a volume left at the end of its extents is
// found by the next volume made on them, and taken for its own.
func (t *LV) ZeroTail(_ context.Context) error {
	path := t.DevPath()
	if !file.Exists(path) {
		t.Log().Infof("skip zeroing the end of %s: it does not exist", path)
		return nil
	}
	t.Log().Infof("zero the last %d bytes of %s", device.TailWipeSize, path)
	if err := device.New(path, device.WithLogger(t.Log())).ZeroTail(device.TailWipeSize); err != nil {
		return fmt.Errorf("zero the end of %s: %w", path, err)
	}
	return nil
}

func (t *LV) Remove(ctx context.Context, args []string) error {
	bdev := t.DevPath()
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("lvremove"),
		command.WithArgs(append(args, bdev)),
		command.WithLogger(t.Log()),
		command.WithCommandLogLevel(zerolog.InfoLevel),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithStderrLogLevel(zerolog.ErrorLevel),
	)
	cmd.Run()
	if cmd.ExitCode() != 0 {
		return fmt.Errorf("%s error %d", cmd, cmd.ExitCode())
	}
	return nil
}

// Size is the bytes the logical volume holds.
func (t *LV) Size(ctx context.Context) (int64, error) {
	info, err := t.Show(ctx)
	if err != nil {
		return 0, err
	}
	if info == nil {
		return 0, fmt.Errorf("%w: %s", ErrExist, t.FQN())
	}
	size, err := strconv.ParseInt(info.LVSize, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s: parse lv_size %s: %w", t.FQN(), info.LVSize, err)
	}
	return size, nil
}

// Resize sets the size of the logical volume, in bytes.
//
// The filesystem on it is not touched. Which of the things stacked on a volume
// to resize, and in which order, is the caller's to decide, where
// lvresize --resizefs would decide it here.
func (t *LV) Resize(ctx context.Context, size int64) error {
	fqn := t.FQN()
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("lvresize"),
		command.WithVarArgs("--size", fmt.Sprintf("%db", sizeconv.RoundUp(size, 512)), "--force", fqn),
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
