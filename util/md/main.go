package md

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/rs/zerolog"

	"github.com/opensvc/om3/v3/util/command"
	"github.com/opensvc/om3/v3/util/device"
	"github.com/opensvc/om3/v3/util/file"
	"github.com/opensvc/om3/v3/util/funcopt"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/sessioncache"
	"github.com/opensvc/om3/v3/util/sizeconv"
)

type (
	T struct {
		name string
		uuid string
		log  *plog.Logger
	}
)

// The commands, replaced by the tests.
var (
	mdadm string = "/sbin/mdadm"
	blkid string = "/sbin/blkid"
)

var (
	mdadmConfigFileCache string
)

func New(name string, uuid string, opts ...funcopt.O) *T {
	t := T{
		name: name,
		uuid: uuid,
	}
	_ = funcopt.Apply(&t, opts...)
	return &t
}
func WithLogger(log *plog.Logger) funcopt.O {
	return funcopt.F(func(i interface{}) error {
		t := i.(*T)
		t.log = log
		return nil
	})
}

func (t T) detailState(ctx context.Context) (string, error) {
	buff, err := t.detail(ctx)
	if err != nil {
		return "", nil
	}
	scanner := bufio.NewScanner(strings.NewReader(buff))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "State :") {
			continue
		}
		l := strings.SplitN(line, " : ", 2)
		return l[1], nil
	}
	return "", fmt.Errorf("md state not found in details")
}

func (t T) detailUUID(ctx context.Context) (string, error) {
	buff, err := t.detail(ctx)
	if err != nil {
		return "", nil
	}
	scanner := bufio.NewScanner(strings.NewReader(buff))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "UUID :") {
			continue
		}
		l := strings.SplitN(line, " : ", 2)
		if len(l) != 2 {
			return "", fmt.Errorf("md uuid unexpected format in details: %s", line)
		}
		return l[1], nil
	}
	return "", fmt.Errorf("md uuid not found in details")
}

func (t T) detail(ctx context.Context) (string, error) {
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName(mdadm),
		command.WithVarArgs("--detail", t.devpathFromName()),
		command.WithLogger(t.log),
		command.WithCommandLogLevel(zerolog.TraceLevel),
		command.WithStdoutLogLevel(zerolog.TraceLevel),
		command.WithStderrLogLevel(zerolog.TraceLevel),
		command.WithBufferedStdout(),
	)
	if out, err := cmd.Output(); err != nil {
		return "", err
	} else {
		return string(out), nil
	}
}

// Resync adds back to the raid1 array its removed legs: the faulty ones,
// and the configured devices absent from it whose superblock says they are
// a leg of this very array, as one an assembly left out for its superblock
// older than the one of the other legs. A faulty leg is removed first. Such a
// leg is re-added when its superblock allows it, else added as a spare the
// array rebuilds onto.
//
// A configured device holding the superblock of another array, or none, is
// not touched: it may be the device of someone else, and the configuration
// no longer telling it. Nor is a device in use: mdadm opens the device it
// adds back exclusively, and fails.
func (t T) Resync(ctx context.Context, configured []string) error {
	buff, err := t.detail(ctx)
	if err != nil {
		return err
	}
	added := 0
	removed := strings.Count(buff, "removed")
	if removed == 0 {
		t.log.Infof("skip: no removed device")
		return nil
	}
	if !strings.Contains(buff, "Raid Level : raid1") {
		t.log.Infof("skip: non-raid1 md")
		return nil
	}
	v, _, err := t.IsActive(ctx)
	if err != nil {
		return err
	}
	if !v {
		t.log.Infof("skip: non-assembled md")
		return nil
	}
	uuid, err := t.legsUUID(buff)
	if err != nil {
		return err
	}
	scanner := bufio.NewScanner(strings.NewReader(buff))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.Contains(line, "faulty") {
			l := strings.Fields(line)
			faultyDev := l[len(l)-1]
			if err := t.replaceFaulty(ctx, faultyDev, uuid); err != nil {
				return err
			}
			added = added + 1
		}
	}
	if removed > added {
		arrayUUIDOf := func(devpath string) (string, error) { return t.examineArrayUUID(ctx, devpath) }
		for _, devpath := range absentLegs(buff, configured, uuid, filepath.EvalSymlinks, arrayUUIDOf, t.log) {
			if added >= removed {
				break
			}
			if err := t.addBack(ctx, devpath); err != nil {
				return err
			}
			added = added + 1
		}
	}
	if removed > added {
		return fmt.Errorf("no faulty leg, nor configured leg absent, found to re-add to %s: %d removed legs remain", t.devpathFromName(), removed-added)
	}
	return nil
}

// legsUUID returns the uuid the superblock of a leg of the array has to say: the
// one of the array itself, in its --detail output, as the configuration may say
// none. The configured one is used when mdadm says none, and has to be the same.
func (t T) legsUUID(detail string) (string, error) {
	uuid := examinedArrayUUID(detail)
	switch {
	case uuid == "" && t.uuid == "":
		return "", fmt.Errorf("the uuid of %s is not known: its legs can not be told from the ones of another array", t.devpathFromName())
	case uuid == "":
		return t.uuid, nil
	case t.uuid != "" && !sameUUID(uuid, t.uuid):
		return "", fmt.Errorf("%s is the array %s, not the configured one %s", t.devpathFromName(), uuid, t.uuid)
	}
	return uuid, nil
}

// sameUUID reports whether two array uuids are the same, written with their
// colons or without.
func sameUUID(a, b string) bool {
	return strings.EqualFold(strings.ReplaceAll(a, ":", ""), strings.ReplaceAll(b, ":", ""))
}

// replaceFaulty removes the faulty leg devpath from the array of uuid, then adds
// it back as an absent one.
//
// A --re-add of a leg still in the array, as faulty, is not refused by the
// kernel when the array has no bitmap: it takes the leg back in sync at once,
// without the writes made since it failed, which the reads it serves then miss.
// It also keeps the bad blocks the failure recorded, and may write a superblock
// telling some with an empty list, which another node refuses to assemble. Once
// removed, the superblock of the leg is read again and compared.
//
// The leg is left faulty, not removed, when its superblock is not read, as the
// one of a device still lost: the next resync finds it. So is a leg holding the
// superblock of another array, as one another node made on a shared device: it
// would be overwritten.
func (t T) replaceFaulty(ctx context.Context, devpath, uuid string) error {
	arrayUUID, err := t.examineArrayUUID(ctx, devpath)
	if err != nil {
		return fmt.Errorf("faulty leg %s of %s not added back: %w", devpath, t.devpathFromName(), err)
	}
	if !sameUUID(arrayUUID, uuid) {
		return fmt.Errorf("faulty leg %s of %s not added back: it holds the superblock of the array %s, not of this one %s", devpath, t.devpathFromName(), arrayUUID, uuid)
	}
	if err := t.manage(ctx, "--remove", devpath, nil); err != nil {
		return fmt.Errorf("failed to remove the faulty leg %s of %s: %w", devpath, t.devpathFromName(), err)
	}
	return t.addBack(ctx, devpath)
}

// addBack adds back to the array the absent leg devpath. It is re-added
// when its superblock allows it, as the bitmap of the array tells what it
// missed. Else it is added as a spare, which the degraded array rebuilds
// onto at once: what the leg holds is a past state of the array, which runs
// on its other legs, and mdadm refuses to re-add it.
func (t T) addBack(ctx context.Context, devpath string) error {
	err := t.manage(ctx, "--re-add", devpath, nil)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errNotRun):
		// mdadm did not say no: it did not run, as the action was
		// canceled, and would not run for --add-spare either.
		return fmt.Errorf("failed to add back %s to %s: %w", devpath, t.devpathFromName(), err)
	}
	t.log.Infof("%s is not re-added: add it as a spare, the array rebuilt onto it", devpath)
	if err := t.manage(ctx, "--add-spare", devpath, func(s string) bool { return strings.HasPrefix(s, "mdadm: added ") }); err != nil {
		return fmt.Errorf("failed to add back %s to %s: %w", devpath, t.devpathFromName(), err)
	}
	return nil
}

// errNotRun is the error of manage when mdadm did not run, as its context
// was canceled: not an answer of mdadm.
var errNotRun = errors.New("mdadm not run")

// manage runs mdadm op on the array for devpath. What mdadm says on stderr
// is logged as an error, but the lines ok says are not, as its report of a
// success: with no ok, every line is logged as an info, the op being one a
// failure of is expected.
func (t T) manage(ctx context.Context, op, devpath string, ok func(string) bool) error {
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName(mdadm),
		command.WithVarArgs(op, t.devpathFromName(), devpath),
		command.WithLogger(t.log),
		command.WithCommandLogLevel(zerolog.InfoLevel),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithOnStderrLine(func(s string) {
			if ok == nil || ok(s) {
				t.log.Infof("%s", s)
				return
			}
			t.log.Errorf("%s", s)
		}),
	)
	err := cmd.Run()
	forgetProbes()
	switch code := cmd.ExitCode(); {
	case code == -1:
		// No exit code: mdadm did not start, or was killed, as its
		// context was canceled. Say why, rather than "error -1".
		if err == nil {
			err = errors.New("no exit code")
		}
		return fmt.Errorf("%w: %s: %w", errNotRun, cmd, err)
	case code != 0:
		return fmt.Errorf("%s error %d", cmd, code)
	}
	return nil
}

// absentLegs returns the configured devices absent from the array, whose
// --detail output is detail, that hold a superblock of the array of uuid:
// the legs an assembly left out. resolve gives the device a path names, as
// the md names it, and arrayUUIDOf the array uuid of the superblock of a
// device.
func absentLegs(detail string, configured []string, uuid string, resolve func(string) (string, error), arrayUUIDOf func(string) (string, error), log *plog.Logger) []string {
	members := make(map[string]bool)
	for _, line := range strings.Split(detail, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		devpath := fields[len(fields)-1]
		if !strings.HasPrefix(devpath, "/dev/") {
			continue
		}
		if resolved, err := resolve(devpath); err == nil {
			devpath = resolved
		}
		members[devpath] = true
	}
	var l []string
	for _, devpath := range configured {
		resolved, err := resolve(devpath)
		if err != nil {
			log.Warnf("configured leg %s not added back: %s", devpath, err)
			continue
		}
		if members[resolved] {
			continue
		}
		arrayUUID, err := arrayUUIDOf(devpath)
		if err != nil {
			log.Warnf("configured leg %s not added back: %s", devpath, err)
			continue
		}
		if !sameUUID(arrayUUID, uuid) {
			log.Warnf("configured leg %s not added back: it holds the superblock of the array %s, not of this one %s", devpath, arrayUUID, uuid)
			continue
		}
		l = append(l, devpath)
	}
	return l
}

// examineArrayUUID returns the array uuid the md superblock of devpath
// says, or an error when it has none.
func (t T) examineArrayUUID(ctx context.Context, devpath string) (string, error) {
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName(mdadm),
		command.WithVarArgs("--examine", devpath),
		command.WithLogger(t.log),
		command.WithCommandLogLevel(zerolog.TraceLevel),
		command.WithStdoutLogLevel(zerolog.TraceLevel),
		command.WithStderrLogLevel(zerolog.TraceLevel),
		command.WithBufferedStdout(),
	)
	b, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("no md superblock read: %w", err)
	}
	if uuid := examinedArrayUUID(string(b)); uuid != "" {
		return uuid, nil
	}
	return "", fmt.Errorf("no array uuid in its md superblock")
}

// examinedArrayUUID returns the array uuid of an mdadm --examine output, or
// "" when it says none. A 1.x superblock says it on its "Array UUID" line,
// apart from its "Device UUID" one; a 0.90 superblock on its "UUID" line,
// followed by "(local to host <name>)" for an array of this host.
func examinedArrayUUID(s string) string {
	for _, line := range strings.Split(s, "\n") {
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		switch strings.TrimSpace(name) {
		case "Array UUID", "UUID":
			if fields := strings.Fields(value); len(fields) > 0 {
				return fields[0]
			}
		}
	}
	return ""
}

func (t T) Wipe(ctx context.Context) error {
	devs, err := t.Devices(ctx)
	if err != nil {
		return err
	}
	if len(devs) == 0 {
		t.log.Infof("no devices to wipe md metadata from")
		return nil
	}
	for _, d := range devs {
		t.log.Tracef("wipe md metadata from %s", d.Path())
		if err := t.wipeDevice(ctx, d.Path()); err != nil {
			return err
		}
	}
	return nil
}

func (t T) Remove(ctx context.Context) error {
	return nil
}

func (t T) IsActive(ctx context.Context) (bool, string, error) {
	if v, err := t.Exists(ctx); !v {
		return false, "", err
	}
	s, err := t.detailState(ctx)
	if err != nil {
		return false, "", err
	}
	if len(s) == 0 {
		return false, "", nil
	}
	states := strings.Split(s, ", ")
	msg := ""
	if len(states) > 1 {
		msg = s
	}
	for _, state := range states {
		var inactive bool
		switch state {
		case "Not Started":
			inactive = true
		case "devpath does not exist":
			inactive = true
		case "unable to find a devpath for md":
			inactive = true
		case "unknown":
			inactive = true
		}
		if inactive {
			t.log.Tracef("status eval'ed down because: %s", s)
			return false, msg, nil
		}
	}
	return true, msg, nil
}

// Exists says a device holds a superblock of the array, a path of a
// multipath device aside: blkid reads a path from its buffers, which a write
// through the multipath device leaves stale, so a path goes on reporting a
// superblock zeroed or overwritten. The multipath device itself says what the
// LUN holds.
func (t T) Exists(ctx context.Context) (bool, error) {
	buff, err := t.blkidOutput(ctx)
	if err != nil {
		return false, err
	}
	return len(t.members(buff)) > 0, nil
}

// ExistsFresh is Exists made sure of, for a provision about to create the
// array or to adopt it: the buffers of each device found are dropped, those
// of its paths included, and the device is probed again. A superblock zeroed
// from another node, or through another device, lingers in the buffers of
// this node blkid reads, and would be taken for an array to adopt. Status
// does not pay the price of the flushes.
func (t T) ExistsFresh(ctx context.Context) (bool, error) {
	buff, err := t.blkidScan(ctx)
	if err != nil {
		return false, err
	}
	for _, devpath := range t.members(buff) {
		if err := device.New(devpath, device.WithLogger(t.log)).FlushBufs(ctx); err != nil {
			t.log.Warnf("%s", err)
		}
		probed, err := t.blkidProbe(ctx, devpath)
		if err != nil {
			return false, err
		}
		if isRaidMember(probed) && t.ContainsUUIDOrName(probed) {
			return true, nil
		}
		t.log.Infof("%s holds no superblock of the array, once its buffers dropped", devpath)
	}
	return false, nil
}

// isRaidMember says a blkid answer is the one of an md member.
func isRaidMember(s string) bool {
	return strings.Contains(s, `TYPE="linux_raid_member"`)
}

func (t T) ContainsUUIDOrName(buff string) bool {
	if blkidUUID, err := t.AsBlkID(); err == nil {
		if strings.Contains(buff, "UUID=\""+blkidUUID+"\"") {
			return true
		}
	}
	if t.name != "" {
		// ignore hostname into the expected label: LABEL="<hostname>:<devname>"
		m := regexp.MustCompile(`LABEL="[^:]*:` + t.name + `"`)
		if m.MatchString(buff) {
			return true
		}
	}
	return false
}

func (t T) AsBlkID() (string, error) {
	clean := strings.ReplaceAll(t.uuid, ":", "")
	if len(clean) != 32 {
		return "", fmt.Errorf("invalid uuid '%s'", t.uuid)
	}
	return fmt.Sprintf("%s-%s-%s-%s-%s", clean[0:8], clean[8:12], clean[12:16], clean[16:20], clean[20:32]), nil
}

func (t T) String() string {
	return fmt.Sprintf("md name: %s, uuid: %s", t.name, t.uuid)
}

func (t T) Devices(ctx context.Context) (device.L, error) {
	l := make(device.L, 0)
	s, err := t.blkidOutput(ctx)
	if err != nil {
		return l, nil
	}
	for _, d := range t.members(s) {
		resolvedDev, err := filepath.EvalSymlinks(d)
		if err != nil {
			continue
		}
		l = append(l, device.New(resolvedDev, device.WithLogger(t.log)))
	}
	// members leaves out the paths of a multipath device, but an array on
	// arrays lists the devices of both: keep the top holders.
	return l.HolderEndpoints()
}

func (t T) UUID() string {
	return t.uuid
}

func (t T) wipeDevice(ctx context.Context, devpath string) error {
	args := []string{"--brief", "--zero-superblock", devpath}
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName(mdadm),
		command.WithArgs(args),
		command.WithLogger(t.log),
		command.WithCommandLogLevel(zerolog.InfoLevel),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithStderrLogLevel(zerolog.ErrorLevel),
	)
	cmd.Run()
	forgetProbes()
	switch cmd.ExitCode() {
	case 0:
		// ok
	default:
		return fmt.Errorf("%s error %d", cmd, cmd.ExitCode())
	}
	// Exists finds an array by the superblocks blkid reports, which it
	// reads from the buffers of every device, the paths of a multipath
	// device included: the superblock zeroed through the multipath device
	// lingers there, and the next provision would find the array it is to
	// create already existing.
	if err := device.New(devpath, device.WithLogger(t.log)).FlushBufs(ctx); err != nil {
		t.log.Warnf("%s", err)
	}
	return nil
}

func (t T) Deactivate(ctx context.Context) error {
	if t.name == "" {
		return fmt.Errorf("name is required")
	}
	filterStderrFunc := func(s string) {
		switch {
		case strings.Contains(s, "stopped"):
			t.log.Infof(s)
			return
		}
		t.log.Errorf(s)
	}
	args := []string{"--stop", t.devpathFromName()}
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName(mdadm),
		command.WithArgs(args),
		command.WithLogger(t.log),
		command.WithCommandLogLevel(zerolog.InfoLevel),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithOnStderrLine(filterStderrFunc),
	)
	cmd.Run()
	forgetProbes()
	switch cmd.ExitCode() {
	case 0:
		// ok
	default:
		return fmt.Errorf("%s error %d", cmd, cmd.ExitCode())
	}
	return nil
}

func (t T) Activate(ctx context.Context) error {
	if t.name == "" {
		return fmt.Errorf("name is required")
	}
	filterStderrFunc := func(s string) {
		switch {
		case strings.Contains(s, "has been started"):
			t.log.Infof(s)
			return
		}
		t.log.Errorf(s)
	}
	args := []string{"--assemble", t.devpathFromName(), "-u", t.uuid}
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName(mdadm),
		command.WithArgs(args),
		command.WithLogger(t.log),
		command.WithCommandLogLevel(zerolog.InfoLevel),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithOnStderrLine(filterStderrFunc),
	)
	cmd.Run()
	forgetProbes()
	switch cmd.ExitCode() {
	case 0:
		// ok
	default:
		return fmt.Errorf("%s error %d", cmd, cmd.ExitCode())
	}
	return nil
}

func (t T) validateName() error {
	if t.name == "" {
		return fmt.Errorf("name is required")
	}
	if len(t.name) > 32 {
		return fmt.Errorf("device md name is too long, 32 chars max (name is %s)", t.name)
	}
	return nil
}

// devRoot is the root of the device files, a variable for the tests.
var devRoot = "/dev"

// KernelName returns the kernel name of the array, as "md127", the name
// /proc/mdstat gives it, while it is assembled: the target of its udev link
// by uuid, or of its link by name. It is empty when neither resolves to an md
// device, as an array stopped, or a node whose udev did not make the links.
func (t T) KernelName() string {
	links := []string{}
	if t.uuid != "" {
		links = append(links, filepath.Join(devRoot, "disk", "by-id", "md-uuid-"+t.uuid))
	}
	if t.name != "" {
		links = append(links, filepath.Join(devRoot, "md", t.name))
	}
	for _, link := range links {
		target, err := filepath.EvalSymlinks(link)
		if err != nil {
			continue
		}
		if name := filepath.Base(target); strings.HasPrefix(name, "md") {
			return name
		}
	}
	return ""
}

// UUIDOfKernelName returns the uuid of the array of kernel name, as "md127",
// from the udev link by uuid leading to it, empty when none does.
func UUIDOfKernelName(name string) string {
	const prefix = "md-uuid-"
	links, err := filepath.Glob(filepath.Join(devRoot, "disk", "by-id", prefix+"*"))
	if err != nil {
		return ""
	}
	for _, link := range links {
		target, err := filepath.EvalSymlinks(link)
		if err != nil {
			continue
		}
		if filepath.Base(target) == name {
			return strings.TrimPrefix(filepath.Base(link), prefix)
		}
	}
	return ""
}

func (t T) devpathFromUUID() string {
	return "/dev/disk/by-id/md-uuid-" + t.uuid
}

func (t T) devpathFromName() string {
	return "/dev/md/" + t.name
}

func (t *T) Create(ctx context.Context, level string, devs []string, spares int, layout string, chunk *int64, bitmap string) error {
	dataDevsCount := len(devs) - spares
	if dataDevsCount < 1 {
		return fmt.Errorf("at least one device is required to create a md")
	}
	if err := t.validateName(); err != nil {
		return err
	}
	args := []string{"--create", t.devpathFromName(), "--force", "--quiet", "--metadata=default", "-n", strconv.Itoa(dataDevsCount)}
	if level != "" {
		args = append(args, "-l", level)
	}
	if spares > 0 {
		args = append(args, "-x", strconv.Itoa(spares))
	}
	if chunk != nil && *chunk > 0 {
		// convert to kb and round to the greater multiple of 4
		n := int(math.Round(float64(*chunk)/1024/4)) * 4
		c := strconv.Itoa(n)
		args = append(args, "-c", c)
	}
	if layout != "" {
		args = append(args, "-p", layout)
	}
	if bitmap == "none" || bitmap == "internal" {
		args = append(args, "--bitmap="+bitmap)
	}
	args = append(args, devs...)

	cmd := command.New(
		command.WithContext(ctx),
		command.WithName(mdadm),
		command.WithArgs(args),
		command.WithLogger(t.log),
		command.WithCommandLogLevel(zerolog.InfoLevel),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithStderrLogLevel(zerolog.ErrorLevel),
	)
	cmd.Run()
	forgetProbes()
	if cmd.ExitCode() != 0 {
		return fmt.Errorf("%s error %d", cmd, cmd.ExitCode())
	}
	if uuid, err := t.detailUUID(ctx); err != nil {
		return err
	} else {
		t.uuid = uuid
	}
	return nil
}

func mdadmConfigFile() string {
	if mdadmConfigFileCache == "" {
		if file.Exists("/etc/mdadm") {
			mdadmConfigFileCache = "/etc/mdadm/mdadm.conf"
		} else {
			mdadmConfigFileCache = "/etc/mdadm.conf"
		}
	}
	return mdadmConfigFileCache
}

func (t T) IsAutoActivated() bool {
	if t.uuid == "" {
		return false
	}
	cf := mdadmConfigFile()
	if !file.Exists(cf) {
		return true
	}
	if f, err := os.Open(cf); err == nil {
		defer f.Close()
		scanner := bufio.NewScanner(f)
		for scanner.Scan() {
			line := scanner.Text()
			words := strings.Fields(line)
			if len(words) < 2 {
				continue
			}
			if words[0] == "AUTO" && slices.Contains(words, "-all") {
				return false
			}
			if words[0] == "ARRAY" && words[1] == "<ignore>" && slices.Contains(words, "UUID="+t.uuid) {
				return false
			}
		}
	}
	return true
}

func (t T) DisableAutoActivation() error {
	if t.uuid == "" {
		return nil
	}
	if !t.IsAutoActivated() {
		return nil
	}
	cf := mdadmConfigFile()
	t.log.Infof("disable auto-assemble in %s", cf)
	f, err := os.OpenFile(cf, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err = f.WriteString(fmt.Sprintf("ARRAY <ignore> UUID=%s\n", t.uuid)); err != nil {
		return err
	}
	return nil
}

// blkidCacheSig is the session cache entry of the md members of the node.
const blkidCacheSig = "md-blkid-members"

// forgetProbes drops the md members of the node the session cache holds, for
// the next caller to probe the devices again: a create, a wipe or a re-add
// changes them.
func forgetProbes() {
	_ = sessioncache.Clear(blkidCacheSig)
	_ = sessioncache.Clear("mdadm-E-scan-v")
}

// blkidOutput lists the md members of the node, as blkidScan probes them,
// once per session: the status of each md resource of an object, evaluated
// before and after an action, asked it 3 times a resource, 27 times for an
// ingest of 3 arrays, each probe reading every device of the node, its paths
// included. The arrays the session creates, wipes or re-adds a device to
// forget it. ExistsFresh, a provision making sure of what it adopts, probes
// again.
func (t T) blkidOutput(ctx context.Context) (string, error) {
	out, err := sessioncache.Output(t.blkidCommand(ctx), blkidCacheSig)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// blkidScan probes the md members of the node, bypassing the session cache.
// The blkid cache is not used either: it answers what a device held when
// last probed.
func (t T) blkidScan(ctx context.Context) (string, error) {
	out, err := t.blkidCommand(ctx).Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func (t T) blkidCommand(ctx context.Context) *command.T {
	return command.New(
		command.WithContext(ctx),
		command.WithName(blkid),
		command.WithVarArgs("-c", "/dev/null", "-t", "TYPE=linux_raid_member"),
		command.WithLogger(t.log),
		command.WithCommandLogLevel(zerolog.TraceLevel),
		command.WithStdoutLogLevel(zerolog.TraceLevel),
		command.WithStderrLogLevel(zerolog.TraceLevel),
		command.WithIgnoredExitCodes(0, 2), // 2 is the exit code of blkid when no match is found
		command.WithBufferedStdout(),
	)
}

// blkidProbe probes devpath for its superblocks, bypassing the blkid cache.
func (t T) blkidProbe(ctx context.Context, devpath string) (string, error) {
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName(blkid),
		command.WithVarArgs("-p", "-c", "/dev/null", devpath),
		command.WithLogger(t.log),
		command.WithCommandLogLevel(zerolog.DebugLevel),
		command.WithStdoutLogLevel(zerolog.DebugLevel),
		command.WithStderrLogLevel(zerolog.DebugLevel),
		command.WithIgnoredExitCodes(0, 2), // 2 is the exit code of blkid when nothing is found
		command.WithBufferedStdout(),
	)
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// isMultipathPath says devpath is a path of a multipath device.
var isMultipathPath = func(devpath string) bool {
	if resolved, err := filepath.EvalSymlinks(devpath); err == nil {
		devpath = resolved
	}
	parent, err := device.New(devpath).MultipathParent()
	return err == nil && parent != nil
}

// members are the devices of a blkid output holding a superblock of the
// array, the paths of a multipath device aside: see Exists.
func (t T) members(s string) []string {
	var l []string
	for _, devpath := range t.devsFromBlkidOutput(s) {
		if isMultipathPath(devpath) {
			continue
		}
		l = append(l, devpath)
	}
	return l
}

// devsFromBlkidOutput parses blkid command output and extracts device names
// from lines containing UUIDs or names.
func (t T) devsFromBlkidOutput(s string) []string {
	var l []string
	scanner := bufio.NewScanner(strings.NewReader(s))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if t.ContainsUUIDOrName(line) {
			words := strings.SplitN(line, ":", 2)
			if len(words) != 2 {
				continue
			}
			l = append(l, words[0])
		}
	}
	return l
}

type (
	// Sizes are what an array hands out, what it uses on each of the members
	// it hands it out from, and what it is doing while it does.
	Sizes struct {
		// Level is the raid level, to say which array cannot do what.
		Level string

		// State is what mdadm reports the array is: "clean", "active", and
		// what it is missing or busy with when it is either of those and
		// something else. An array is grown once it is whole, so this is what
		// says whether it is.
		State string

		// Array is what the array device holds.
		Array int64

		// UsedDev is what the array uses on each member device. The array
		// size divided by it is the number of members the size is made of:
		// one for a raid1, n-1 for a raid5, n-2 for a raid6, n/copies for a
		// raid10. Measuring it is how the rule of every level and every
		// raid10 layout is had without enumerating them.
		UsedDev int64

		// Chunk is the stripe unit, which a member size has to be a whole
		// number of on a striped level.
		Chunk int64
	}
)

// Sizes reads what the array hands out and what it uses on each member.
func (t T) Sizes(ctx context.Context) (Sizes, error) {
	var sizes Sizes
	buff, err := t.detail(ctx)
	if err != nil {
		return sizes, err
	}
	for _, line := range strings.Split(buff, "\n") {
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		switch strings.TrimSpace(name) {
		case "Raid Level":
			sizes.Level = value
		case "State":
			sizes.State = value
		case "Array Size":
			sizes.Array, err = kiloBytesField(value)
		case "Used Dev Size":
			sizes.UsedDev, err = kiloBytesField(value)
		case "Chunk Size":
			sizes.Chunk, err = sizeconv.FromSize(value)
		default:
			continue
		}
		if err != nil {
			return sizes, fmt.Errorf("%s: parse %s: %w", t, name, err)
		}
	}
	return sizes, nil
}

// IsWhole says the array holds every member it is made of and is doing
// nothing to the space it already has.
//
// mdadm grows a degraded array without a word, and the space that adds is as
// unprotected as the array it is added to: a raid5 missing a member grows onto
// members that have no parity for the new space and no member to rebuild it
// from. An array rebuilding, resyncing or reshaping is busy with what it
// holds, and is not asked for more while it is.
func (t Sizes) IsWhole() bool {
	for _, word := range strings.Split(t.State, ",") {
		switch strings.TrimSpace(word) {
		case "clean", "active", "":
		default:
			return false
		}
	}
	return true
}

// kiloBytesField reads a "407552 (398.00 MiB 417.33 MB)" detail value, whose
// first field counts kibibytes.
func kiloBytesField(s string) (int64, error) {
	s, _, _ = strings.Cut(s, " ")
	if s == "" || s == "unknown" {
		return 0, nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, err
	}
	return n * 1024, nil
}

// SetSize sets the bytes the array uses on each of its member devices, which
// is how it is grown onto members that have grown.
//
// It does not reshape: the members and the level stay as they are.
func (t T) SetSize(ctx context.Context, perDev int64) error {
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName(mdadm),
		command.WithVarArgs("--grow", t.devpathFromName(), fmt.Sprintf("--size=%dK", perDev/1024)),
		command.WithLogger(t.log),
		command.WithCommandLogLevel(zerolog.InfoLevel),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		// mdadm says what it did on stderr, so a grow that worked was
		// reported as an error:
		//
		//	ERR disk#1: stderr: mdadm: component size of
		//	    /dev/md/system.v1.disk.1 has been set to 104448K
		//
		// The exit code is what says whether it worked, and it is read below.
		// A grow that failed is the error this returns, logged by whoever
		// asked for it.
		command.WithStderrLogLevel(zerolog.InfoLevel),
	)
	if err := cmd.Run(); err != nil {
		return err
	}
	if cmd.ExitCode() != 0 {
		return fmt.Errorf("%s error %d", cmd, cmd.ExitCode())
	}
	return nil
}

// DevOverhead is what the array keeps on a member before the data it hands
// out: its superblock, and the room left for a bitmap to grow into.
//
// It is read from the metadata written when the array was made, so it does not
// change when a member grows. The gap between what a member holds and what the
// array uses on it would: a member grown ahead of the array reads as all
// overhead, and asking for it again compounds every pass.
func (t T) DevOverhead(ctx context.Context, devpath string) (int64, error) {
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName(mdadm),
		command.WithVarArgs("--examine", devpath),
		command.WithLogger(t.log),
		command.WithCommandLogLevel(zerolog.TraceLevel),
		command.WithStdoutLogLevel(zerolog.TraceLevel),
		command.WithStderrLogLevel(zerolog.TraceLevel),
		command.WithBufferedStdout(),
	)
	b, err := cmd.Output()
	if err != nil {
		return 0, err
	}
	for _, line := range strings.Split(string(b), "\n") {
		name, value, ok := strings.Cut(line, ":")
		if !ok || strings.TrimSpace(name) != "Data Offset" {
			continue
		}
		field, _, _ := strings.Cut(strings.TrimSpace(value), " ")
		sectors, err := strconv.ParseInt(field, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("%s: parse data offset %s: %w", devpath, field, err)
		}
		return sectors * 512, nil
	}
	return 0, fmt.Errorf("%s reports no data offset", devpath)
}
