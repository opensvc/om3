//go:build linux

package lvm2

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/rs/zerolog"

	"github.com/opensvc/om3/v3/util/command"
	"github.com/opensvc/om3/v3/util/device"
	"github.com/opensvc/om3/v3/util/sessioncache"
)

var (
	// ErrNoSystemID is the error of taking the volume group of another
	// system id on a node lvm knows no system id of.
	ErrNoSystemID = errors.New("this node has no lvm system id")

	// systemIDRegexp is what lvm makes a system id of, dropping the other
	// characters. The one a volume group has is read from its disks, and is
	// given to lvm in a configuration string.
	systemIDRegexp = regexp.MustCompile(`^[a-zA-Z0-9.+_-]+$`)
)

// foreignShow returns the rows of the volume group, one per physical volume,
// when it belongs to an lvm system id this node is not, and none when it does
// not or is absent.
//
// lvm hides such a group from the commands, vgs included, unless --foreign is
// given. That option makes a node with lvmetad scan its devices each time, so
// it is only asked for a group the plain listing misses. It also tells the
// group of this node from one of the same name lvm sees on the disk of a guest.
func (t *VG) foreignShow(ctx context.Context) ([]VGInfo, error) {
	if exists, err := t.Exists(ctx); err != nil || exists {
		return nil, err
	}
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("vgs"),
		command.WithArgs(reportArgs("--foreign", "-o", "+tags,pv_name,systemid")),
		command.WithLogger(t.Log()),
		command.WithCommandLogLevel(zerolog.TraceLevel),
		command.WithStdoutLogLevel(zerolog.TraceLevel),
		command.WithStderrLogLevel(zerolog.TraceLevel),
		command.WithBufferedStdout(),
	)
	out, err := sessioncache.Output(cmd, "vgs-foreign")
	if err != nil && cmd.ExitCode() == exitInvalidCommandLine {
		// lvm before 2.02.117 knows neither the option nor the system ids.
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return foreignRows(out, t.VGName)
}

// foreignRows returns the rows of the volume group name having a system id in
// a report of vgs.
func foreignRows(b []byte, name string) ([]VGInfo, error) {
	data, err := parseReport(b)
	if err != nil {
		return nil, err
	}
	var l []VGInfo
	for _, report := range data.Report {
		for _, d := range report.VG {
			if d.VGName == name && d.VGSystemID != "" {
				l = append(l, d)
			}
		}
	}
	return l, nil
}

// ExistsHidden says the volume group is on the disks this node sees, the ones
// its lvm devices file does not list included.
func (t *VG) ExistsHidden(ctx context.Context) (bool, error) {
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("vgs"),
		command.WithArgs(reportArgs("--devicesfile", "", "--foreign", "-o", "vg_name")),
		command.WithLogger(t.Log()),
		command.WithCommandLogLevel(zerolog.InfoLevel),
		command.WithStdoutLogLevel(zerolog.TraceLevel),
		command.WithStderrLogLevel(zerolog.ErrorLevel),
		command.WithBufferedStdout(),
	)
	out, err := cmd.Output()
	if err != nil {
		return false, fmt.Errorf("list the volume groups of all the disks: %w", err)
	}
	return hasVG(out, t.VGName)
}

// hasVG says a report of vgs lists the volume group name.
func hasVG(b []byte, name string) (bool, error) {
	data, err := parseReport(b)
	if err != nil {
		return false, err
	}
	for _, report := range data.Report {
		for _, d := range report.VG {
			if d.VGName == name {
				return true, nil
			}
		}
	}
	return false, nil
}

// ForeignSystemID returns the lvm system id the volume group belongs to when
// it is not the one of this node, and an empty string when the group is
// usable on this node, or absent.
func (t *VG) ForeignSystemID(ctx context.Context) (string, error) {
	l, err := t.foreignShow(ctx)
	if err != nil || len(l) == 0 {
		return "", err
	}
	return l[0].VGSystemID, nil
}

// ForeignTags returns the tags of a volume group belonging to another system
// id, which Tags does not see.
func (t *VG) ForeignTags(ctx context.Context) ([]string, error) {
	l, err := t.foreignShow(ctx)
	if err != nil || len(l) == 0 || l[0].VGTags == "" {
		return nil, err
	}
	return strings.Split(l[0].VGTags, ","), nil
}

// ForeignPVs returns the physical volumes of a volume group belonging to
// another system id, which PVs does not see.
func (t *VG) ForeignPVs(ctx context.Context) (device.L, error) {
	rows, err := t.foreignShow(ctx)
	if err != nil {
		return nil, err
	}
	l := make(device.L, 0, len(rows))
	for _, row := range rows {
		l = append(l, device.New(row.PVName, device.WithLogger(t.Log())))
	}
	return l, nil
}

// localSystemID returns the lvm system id of this node, and an empty string
// when lvm.conf gives it none, as it does by default.
func (t *VG) localSystemID(ctx context.Context) (string, error) {
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("lvm"),
		command.WithVarArgs("systemid"),
		command.WithLogger(t.Log()),
		command.WithCommandLogLevel(zerolog.TraceLevel),
		command.WithStdoutLogLevel(zerolog.TraceLevel),
		command.WithStderrLogLevel(zerolog.TraceLevel),
		command.WithBufferedStdout(),
	)
	out, err := sessioncache.Output(cmd, "lvm-systemid")
	if err != nil {
		return "", fmt.Errorf("read the lvm system id of this node: %w", err)
	}
	return parseSystemID(string(out))
}

// parseSystemID returns the system id "lvm systemid" prints, as
// "  system ID: n1".
func parseSystemID(s string) (string, error) {
	for _, line := range strings.Split(s, "\n") {
		if _, id, ok := strings.Cut(line, "system ID:"); ok {
			return strings.TrimSpace(id), nil
		}
	}
	return "", fmt.Errorf("read the lvm system id of this node: unexpected output %q", s)
}

// CheckTakeSystemID returns the error TakeSystemID would refuse the volume
// group with, and nil when the group is usable on this node, or absent.
func (t *VG) CheckTakeSystemID(ctx context.Context) error {
	_, _, err := t.takeableSystemID(ctx)
	return err
}

// takeableSystemID returns the system id the volume group belongs to and the
// one of this node to take it with, both empty when there is nothing to take.
func (t *VG) takeableSystemID(ctx context.Context) (from, to string, err error) {
	if from, err = t.ForeignSystemID(ctx); err != nil || from == "" {
		return "", "", err
	}
	if !systemIDRegexp.MatchString(from) {
		return "", "", fmt.Errorf("vg %s belongs to the invalid lvm system id %q", t.VGName, from)
	}
	if to, err = t.localSystemID(ctx); err != nil {
		return "", "", err
	}
	if to == "" {
		return "", "", fmt.Errorf("vg %s belongs to the lvm system id %s: %w: set global/system_id_source=\"uname\" in lvm.conf",
			t.VGName, from, ErrNoSystemID)
	}
	return from, to, nil
}

// TakeSystemID gives this node a volume group belonging to another lvm system
// id, and does nothing of a group usable on this node, or absent. From then
// on, lvm refuses the group to the node it is taken from.
//
// A node with no system id is refused the group. Removing the id of the group
// would open it to that node, and to all the others, the former owner
// included, and lvm would never set it back.
func (t *VG) TakeSystemID(ctx context.Context) error {
	from, to, err := t.takeableSystemID(ctx)
	if err != nil || from == "" {
		return err
	}
	t.Log().Infof("take vg %s from the lvm system id %s", t.VGName, from)
	return t.change(ctx, takeSystemIDArgs(from, to))
}

// takeSystemIDArgs returns the vgchange options giving the system id to to a
// group of the system id from, which lvm lets this node change once told it
// is an extra system id of the node.
func takeSystemIDArgs(from, to string) []string {
	return []string{"--yes", "--config", fmt.Sprintf(`local/extra_system_ids=["%s"]`, from), "--systemid", to}
}
