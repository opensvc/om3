package rescontainerkvm

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rsa"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/antchfx/xmlquery"
	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/terminal"

	"github.com/opensvc/om3/v3/core/actioncontext"
	"github.com/opensvc/om3/v3/core/actionrollback"
	"github.com/opensvc/om3/v3/core/client"
	reqh2 "github.com/opensvc/om3/v3/core/client/requester/h2"
	"github.com/opensvc/om3/v3/core/console"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/core/topology"
	"github.com/opensvc/om3/v3/core/vsockauth"
	"github.com/opensvc/om3/v3/drivers/rescontainer"
	"github.com/opensvc/om3/v3/drivers/shared/netwarden"
	"github.com/opensvc/om3/v3/util/args"
	"github.com/opensvc/om3/v3/util/capabilities"
	"github.com/opensvc/om3/v3/util/command"
	"github.com/opensvc/om3/v3/util/device"
	"github.com/opensvc/om3/v3/util/file"
	"github.com/opensvc/om3/v3/util/ping"
	"github.com/opensvc/om3/v3/util/systemd"
	"github.com/opensvc/om3/v3/util/versioncmp"
	"github.com/opensvc/om3/v3/util/waitfor"
)

const (
	cpusetDir = "/sys/fs/cgroup/cpuset"

	DomStateBlocked = "blocked"
	DomStateCrashed = "crashed"
	DomStateNone    = "no state"
	DomStatePaused  = "paused"
	DomStateRunning = "running"
	DomStateShutOff = "shut off"
)

type (
	T struct {
		resource.T
		resource.Restart
		resource.SSH
		resource.SCSIPersistentReservation
		Path       naming.Path `json:"path"`
		ObjectID   uuid.UUID   `json:"object_id"`
		Peers      []string    `json:"peers"`
		EncapNodes []string    `json:"encapnodes"`
		DNS        []string    `json:"dns"`
		Topology   topology.T

		SCSIReserv          bool           `json:"scsireserv"`
		PromoteRW           bool           `json:"promote_rw"`
		OsvcRootPath        string         `json:"osvc_root_path"`
		GuestOS             string         `json:"guest_os"`
		Name                string         `json:"name"`
		Hostname            string         `json:"hostname"`
		RCmd                []string       `json:"rcmd"`
		StartTimeout        *time.Duration `json:"start_timeout"`
		StopTimeout         *time.Duration `json:"stop_timeout"`
		MigrateTimeout      *time.Duration `json:"migrate_timeout"`
		VirtInst            []string       `json:"virtinst"`
		QGA                 bool           `json:"qga"`
		QGAOperationalDelay *time.Duration `json:"qga_operational_delay"`
		VsockPort           int            `json:"vsock_port"`
		VCPUs               int            `json:"vcpus"`
		Memory              *int64         `json:"memory"`
		Disk                []string       `json:"disk"`
		Bridge              []string       `json:"bridge"`
		OSInfo              string         `json:"osinfo"`
		Image               string         `json:"image"`
		CDROM               string         `json:"cdrom"`
		CloudInit           string         `json:"cloud_init"`
		VirtInstArgs        []string       `json:"virtinst_args"`
		Network             []string       `json:"network"`
		NetworkFilter       bool           `json:"network_filter"`

		// Net is the rules restricting the network traffic of the
		// guest, net_rules.
		Net netwarden.T `json:"net"`
		//Snap           string         `json:"snap"`
		//SnapOf         string         `json:"snapof"`

		cache map[string]interface{}
	}

	exposedDevicer interface {
		ExposedDevices(context.Context) device.L
	}
	header interface {
		Head() string
	}
	resourceLister interface {
		Resources() resource.Drivers
	}
)

var (
	_ resource.Encaper    = (*T)(nil)
	_ resource.EncapAPIer = (*T)(nil)

	// vsockCIDRegexp reads the context id of a vsock device, allocated or
	// fixed: <cid auto='yes' address='3'/>.
	vsockCIDRegexp = regexp.MustCompile(`<cid\b[^>]*\baddress=['"](\d+)['"]`)

	// vsockDeviceRegexp matches a vsock device in a domain definition, with
	// the indent of its first line.
	vsockDeviceRegexp = regexp.MustCompile(`(?s)[ \t]*<vsock\b(?:[^>]*/>|.*?</vsock>)\n?`)

	// configDir holds the definitions of the domains, which libvirt keeps.
	configDir = "/etc/libvirt/qemu"

	// hostVsockDevice is the device qemu opens for a vsock device of a guest.
	hostVsockDevice = "/dev/vhost-vsock"
)

func isPartitionsCapable(ctx context.Context) bool {
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("virsh"),
		command.WithVarArgs("--version"),
		command.WithBufferedStdout(),
	)
	b, err := cmd.Output()
	if err != nil {
		return false
	}
	ok, err := versioncmp.AtLeast(string(b), "1.0.1")
	return err == nil && ok
}

func isHVMCapable(ctx context.Context) bool {
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("virsh"),
		command.WithVarArgs("capabilities"),
		command.WithBufferedStdout(),
	)
	b, err := cmd.Output()
	if err != nil {
		return false
	}
	if bytes.Contains(b, []byte("hvm")) {
		return true
	}
	return false
}

func New() resource.Driver {
	t := &T{
		cache: make(map[string]interface{}),
	}
	return t
}

func (t *T) configFile() string {
	return filepath.Join(configDir, t.Name+".xml")
}

func (t *T) autostartFile() string {
	return filepath.Join("/etc/libvirt/qemu/autostart/", t.Name+".xml")
}

func (t *T) configFiles() []string {
	files := make([]string, 0)
	if !t.IsShared() && t.Topology != topology.Failover {
		// don't send the container cf to nodes that won't run it
		return files
	}
	cf := t.configFile()
	if !file.Exists(cf) {
		return files
	}
	files = append(files, cf)
	if firmwareFiles, err := t.firmwareFiles(); err != nil {
		t.Log().Warnf("list firmware files: %s", err)
	} else {
		files = append(files, firmwareFiles...)
	}
	return files
}

// SyncScope is the name of the container: the files to sync are the
// ones of the container, which a name scoped per node makes another one on
// another node.
func (t *T) SyncScope() string {
	return t.Name
}

func (t *T) ToSync(ctx context.Context) []string {
	return t.configFiles()
}

func (t *T) checkCapabilities() bool {
	if !capabilities.Has(drvID.Cap() + ".hvm") {
		t.StatusLog().Warn("hvm not supported by host")
		return false
	}
	return true
}

func (t *T) hasEncap() bool {
	return slices.Contains(t.EncapNodes, t.GetHostname())
}

func (t *T) isOperational(ctx context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if t.QGA {
		return t.qgaPing(ctx)
	}
	cmd, err := t.EncapCmd(ctx, []string{"pwd"}, []string{}, nil)
	if err != nil {
		t.Log().Tracef("isOperational: %s", err)
		return false, nil
	}
	if err := cmd.Run(); err != nil {
		t.Log().Tracef("isOperational: %s", err)
		return false, nil
	}
	return true, nil
}

func (t *T) isPinging() (bool, error) {
	timeout := 1 * time.Second
	ip := t.GetHostname()
	return ping.Ping(ip, timeout)
}

func (t *T) define(ctx context.Context) error {
	return t.defineFile(ctx, t.configFile())
}

func (t *T) defineFile(ctx context.Context, file string) error {
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("virsh"),
		command.WithVarArgs("define", file),
		command.WithLogger(t.Log()),
		command.WithCommandLogLevel(zerolog.InfoLevel),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithStderrLogLevel(zerolog.ErrorLevel),
	)
	return cmd.Run()
}

func (t *T) undefine(ctx context.Context) error {
	args := []string{"undefine", t.Name}
	if hasEFI, err := t.HasEFI(); err != nil {
		return err
	} else if hasEFI {
		args = append(args, "--nvram")
	}
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("virsh"),
		command.WithArgs(args),
		command.WithLogger(t.Log()),
		command.WithCommandLogLevel(zerolog.InfoLevel),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithStderrLogLevel(zerolog.ErrorLevel),
	)
	return cmd.Run()
}

// migrate moves the running domain to the node to, mirroring the content of
// the copied disks to the destination: the overlays over them when overlaid,
// the whole disks otherwise.
func (t *T) migrate(ctx context.Context, to string, copied []moveDisk, overlaid bool) error {
	toUri := fmt.Sprintf("qemu+ssh://%s/system", to)
	if sshKeyFile := t.GetSSHKeyFile(); sshKeyFile != "" {
		toUri += fmt.Sprintf("?keyfile=%s", sshKeyFile)
	}
	targets := make([]string, len(copied))
	for i, d := range copied {
		targets[i] = d.Target
	}
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("virsh"),
		command.WithArgs(migrateArgs(t.Name, toUri, targets, overlaid, len(targets) > 0 && virshHasSyncWrites(ctx))),
		command.WithLogger(t.Log()),
		command.WithCommandLogLevel(zerolog.InfoLevel),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithStderrLogLevel(zerolog.ErrorLevel),
		command.WithTimeout(migrateTimeout(t.MigrateTimeout, t.StopTimeout, len(targets) > 0)),
	)
	return cmd.Run()
}

// start starts the domain.
//
// The configuration file is synced between the nodes, so a hypervisor with no
// vsock support may get one holding a vsock device, and qemu would refuse to
// start it. The domain is then created from a copy without the device: its
// definition stays as it is, or this hypervisor would sync the loss of the
// device to the ones having it. The guest is reached through qga or rcmd here.
func (t *T) start(ctx context.Context) error {
	args := []string{"start", t.Name}
	if !hasHostVsock() {
		f, err := t.definitionWithoutVsock()
		if err != nil {
			return err
		}
		if f != "" {
			defer func() { _ = os.Remove(f) }()
			t.Log().Warnf("this hypervisor has no %s: start the domain without its vsock device", hostVsockDevice)
			args = []string{"create", f}
		}
	}
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("virsh"),
		command.WithArgs(args),
		command.WithLogger(t.Log()),
		command.WithCommandLogLevel(zerolog.InfoLevel),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithStderrLogLevel(zerolog.ErrorLevel),
		command.WithTimeout(*t.StartTimeout),
	)
	return cmd.Run()
}

func (t *T) stop(ctx context.Context) error {
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("virsh"),
		command.WithVarArgs("shutdown", t.Name),
		command.WithLogger(t.Log()),
		command.WithCommandLogLevel(zerolog.InfoLevel),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithStderrLogLevel(zerolog.ErrorLevel),
		command.WithTimeout(*t.StopTimeout),
	)
	return cmd.Run()
}

func (t *T) destroy(ctx context.Context) error {
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("virsh"),
		command.WithVarArgs("destroy", t.Name),
		command.WithLogger(t.Log()),
		command.WithCommandLogLevel(zerolog.InfoLevel),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithStderrLogLevel(zerolog.ErrorLevel),
		command.WithTimeout(*t.StopTimeout),
	)
	return cmd.Run()
}

func (t *T) containerStart(ctx context.Context) error {
	if !t.hasConfigFile() {
		return fmt.Errorf("%s not found", t.configFile())
	}
	if err := t.doPartitions(); err != nil {
		return err
	}
	if err := t.doSerialLog(); err != nil {
		return err
	}
	t.doHypervisorKey()
	if err := t.define(ctx); err != nil {
		return err
	}
	if err := t.start(ctx); err != nil {
		return err
	}
	return nil
}

// Configure names the guest after its resource when the configuration does
// not: the name of a domain is unique on a node, as this one is in a cluster.
func (t *T) Configure() error {
	if t.Name == "" {
		t.Name = defaultName(t.Path, t.RID())
	}
	return nil
}

// defaultName is the name of the domain of a resource, in the words of the
// container engines: ns..name.container.1 for a service. The two dots tell
// the namespace from the name, which neither holds.
func defaultName(p naming.Path, rid string) string {
	return p.Namespace + ".." + p.Name + "." + strings.ReplaceAll(rid, "#", ".")
}

// doPartitions has the domain run in the process group of the resource.
//
// libvirt places a guest in a partition of its own whatever the group of the
// command starting it, so the capping of the object would bound nothing of
// the guest, nor would the one of its namespace, without this.
//
// On a node that can not place a guest, the partition a node that can, or
// this one before it lost the partitions capability, wrote in the definition
// is removed: left there, libvirt would go on asking systemd for a placement
// om counts for nothing here, the guest landing in its group or out of it
// with no check of which. Without it, the guest runs in the partition of
// libvirt, and one counted on to be capped is refused before it starts.
func (t *T) doPartitions() error {
	partition := t.partition()
	if partition == "" {
		return unsetPartition(t.configFile())
	}
	return setPartition(t.configFile(), partition)
}

// partitionCapable says the node can place a guest in a partition: it runs
// systemd, and its libvirt takes partitions. A variable for the tests.
var partitionCapable = func() bool {
	return systemd.HasSystemd() && capabilities.Has(drvID.Cap()+".partitions")
}

// partition returns the libvirt partition of the process group of the
// resource, empty when the node can not place the guest in it.
func (t *T) partition() string {
	pg := t.GetPG()
	if pg == nil || pg.ID == "" || !partitionCapable() {
		return ""
	}
	return partitionOf(pg.ID)
}

// withPartition returns the virt-install command placing the guest in the
// process group of the resource from its first start.
//
// A virt-install older than 3.0 has no --xml option to say it with. A guest
// it imports is defined and started by the provision instead, see
// provisionDefined. One it installs, from a cdrom, a location or the network,
// runs its installer in the partition libvirt gives it, out of the caps,
// until its next start places it, as v2 did: the provision is refused when a
// claim or a cap counts on the guest being capped, and goes on otherwise,
// saying so.
func (t *T) withPartition(args []string) ([]string, error) {
	partition := t.partition()
	if partition == "" || !isVirtInstall(args) {
		return args, nil
	}
	if !hasVirtInstXML() {
		what, err := t.cappedBy()
		if err != nil {
			return nil, err
		}
		if what != "" {
			return nil, fmt.Errorf("%s, and the virt-install of this node has no --xml option to start the guest in its process group: upgrade virt-install to 3.0 or later, then om node capabilities scan", what)
		}
		t.Log().Infof("the virt-install of this node has no --xml option: the guest joins its process group at its next start")
		return args, nil
	}
	return append(slices.Clone(args), "--xml", "./resource/partition="+partition), nil
}

// installerOptions are the options of virt-install naming an installer the
// guest boots first, on a definition that is not the one it keeps.
var installerOptions = []string{"--cdrom", "-c", "--location", "-l", "--pxe", "--install", "--unattended"}

// importsADisk says the virt-install command makes a guest with no install
// phase, booting the disk it is given: the definition --print-xml prints is
// then the one virt-install would have defined and started. A command that
// prints or tries already is left as it is.
func importsADisk(args []string) bool {
	if !isVirtInstall(args) || !slices.Contains(args, "--import") {
		return false
	}
	for _, arg := range args[1:] {
		name, _, _ := strings.Cut(arg, "=")
		if slices.Contains(installerOptions, name) || name == "--print-xml" || name == "--print-step" || name == "--dry-run" {
			return false
		}
	}
	return true
}

// definesWithoutXML says the provision makes the guest itself, from the
// definition virt-install prints: the guest is to run in its process group,
// the virt-install of the node has no --xml option to say so, and the guest
// has no install phase.
func (t *T) definesWithoutXML(args []string) bool {
	return t.partition() != "" && !hasVirtInstXML() && importsADisk(args)
}

// printXMLCommand returns the virt-install command printing the definition
// of the guest instead of defining and starting it. --print-xml is as old as
// virt-install 0.x, takes an optional step, so it is said last, and makes
// the storage the command asks for as a plain run does.
func printXMLCommand(args []string) []string {
	return append(slices.Clone(args), "--print-xml")
}

// provisionDefined does what virt-install does of a guest it imports, with
// the partition of the process group in the definition: virt-install prints
// the definition, the partition is written in it, and virsh defines and
// starts it. The guest runs capped from its first boot, on a virt-install
// with no --xml option to say the partition.
func (t *T) provisionDefined(ctx context.Context, args []string) error {
	partition := t.partition()
	t.Log().Infof("the virt-install of this node has no --xml option: define and start the guest it describes, in its process group")
	printXML := printXMLCommand(args)
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName(printXML[0]),
		command.WithArgs(printXML[1:]),
		command.WithLogger(t.Log()),
		command.WithCommandLogLevel(zerolog.InfoLevel),
		command.WithBufferedStdout(),
		command.WithStderrLogLevel(zerolog.WarnLevel),
	)
	if err := cmd.Run(); err != nil {
		return err
	}
	definition := cmd.Stdout()
	if n := bytes.Count(definition, []byte("<domain")); n != 1 {
		return fmt.Errorf("%s --print-xml printed %d domains, where one is expected of a guest with no install phase", virtInstall, n)
	}
	definition, err := definitionWithPartition(definition, partition)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp("", "om-kvm-define-*.xml")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if _, err := f.Write(definition); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := t.defineFile(ctx, f.Name()); err != nil {
		return err
	}
	if err := t.start(ctx); err != nil {
		// virt-install starts the guest before it defines it, and leaves
		// no domain of a guest that did not start: a definition left here
		// would say the guest provisioned to the next provision, which
		// would make nothing of the command, changed or not.
		if uerr := t.undefine(ctx); uerr != nil {
			t.Log().Warnf("undefine the guest that did not start: %s", uerr)
		}
		return err
	}
	return nil
}

var _ resource.ProvisionStarter = (*T)(nil)

// ProvisionStart starts the guest at the end of its provision on the
// placement leader only: see rescontainer.ProvisionStarts. Off the leader,
// the guest is not created yet, and its disks are on the resources the leader
// alone starts.
func (t *T) ProvisionStart(ctx context.Context) error {
	if !rescontainer.ProvisionStarts(ctx, t.IsStandby()) {
		t.Log().Tracef("skip the start of the provision off the placement leader")
		return nil
	}
	if err := t.Start(ctx); err != nil {
		return err
	}
	// The guest virt-install started is up already, which the start checks
	// nothing of: out of the caps counted on to hold it, it is stopped as a
	// failed start is rolled back, rather than left running uncapped.
	if err := t.placementError(); err != nil {
		if stopErr := t.Stop(ctx); stopErr != nil {
			t.Log().Warnf("stop the guest placed out of its process group: %s", stopErr)
		}
		return err
	}
	return nil
}

func (t *T) Start(ctx context.Context) error {
	if v, err := t.isUp(ctx); err != nil {
		return err
	} else if v {
		t.Log().Infof("container %s is already up", t.Name)
		return nil
	}
	// The start refuses what the status of the guest down says is wrong,
	// before it sets anything up: started all the same, the guest would
	// run under a cap that kills it, its status up and the error gone.
	if err := t.memCapError(); err != nil {
		return err
	}
	if err := t.doDrbd(ctx); err != nil {
		return err
	}
	// A guest down is past its installer, which a start does not resume.
	if err := t.removeCDROM(); err != nil {
		return err
	}
	if _, err := t.networkUp(ctx); err != nil {
		return err
	}
	if err := t.containerStart(ctx); err != nil {
		return err
	}
	actionrollback.Register(ctx, func(ctx context.Context) error {
		return t.Stop(ctx)
	})
	if !t.waitForUp(ctx, *t.StartTimeout, 2*time.Second) {
		return fmt.Errorf("waited too long for up")
	}
	// The start fails, and is rolled back, on a guest systemd placed out
	// of the caps counted on to hold it.
	if err := t.placementError(); err != nil {
		return err
	}
	if !t.hasEncap() {
		// No need to wait for ping exec access if we don't need to
		// execute anything in the vm.
		return nil
	}
	if !t.waitForPing(ctx, *t.StartTimeout, 2*time.Second) {
		return fmt.Errorf("waited too long for ping")
	}
	if !t.waitForOperational(ctx, *t.StartTimeout, 2*time.Second) {
		return fmt.Errorf("waited too long for operational")
	}
	return nil
}

// Move migrates the running guest to the node to.
//
// The disks the destination can not reach, held by fs.zfs and disk.zvol
// resources, are copied. The guest first writes them to overlays, under
// which they no longer change, so the resources holding them send to the
// destination a copy that is the disks as the guest left them, from the
// newest snapshot both nodes hold. What the migration has left to copy is
// what the guest wrote since: the overlays, into overlays the destination
// puts over its copy. The destination then merges its overlays into the
// disks and puts the guest back on them.
//
// A move that fails before the guest runs on the destination merges the
// overlays back on this node, so the guest runs on its disks as it did. One
// that fails after it is done all the same: the guest runs on the
// destination, and undoing the steps that brought it there would take its
// storage from under it.
func (t *T) Move(ctx context.Context, to string) (err error) {
	if len(t.Network) > 0 {
		return fmt.Errorf("a guest on an om network can not be moved live: its tap and filter are this node's, and the address of a per-node network too")
	}
	var (
		postMovers  []resource.PostMover
		rollbackers []resource.PreMoveRollbacker
		overlays    []moveOverlay
		definition  []byte
		migrated    bool
	)

	if err := t.checkPeerVsock(ctx, to); err != nil {
		return err
	}
	if err := t.checkMoveDrbd(ctx, to); err != nil {
		return err
	}

	defer func() {
		if err == nil || migrated {
			return
		}
		if len(overlays) > 0 {
			t.undoOverlays(ctx, to, overlays, definition)
		}
		// best effort to revert the pre-move action when something bad happens
		for _, r := range rollbackers {
			if err := r.PreMoveRollback(ctx, to); err != nil {
				t.Log().Warnf("pre-move rollback action failed: %s", err)
			}
		}
	}()

	resources, copied, err := t.moveResources(ctx)
	if err != nil {
		return err
	}
	for _, r := range resources {
		if err := resource.PRStop(ctx, r); err != nil {
			return err
		}
	}

	if len(copied) > 0 {
		if definition, err = t.inactiveDefinition(ctx); err != nil {
			return err
		}
		l := newMoveOverlays(t.Name, copied)
		if err := t.putOverlays(ctx, l); err != nil {
			return fmt.Errorf("put the overlays over the copied disks: %w", err)
		}
		overlays = l
	}

	for _, r := range resources {
		if i, ok := r.(resource.PreMover); ok {
			if err := i.PreMove(ctx, to); err != nil {
				return err
			}
			if i, ok := r.(resource.PreMoveRollbacker); ok {
				rollbackers = append(rollbackers, i)
			}
		}
		if i, ok := r.(resource.PostMover); ok {
			postMovers = append(postMovers, i)
		}
	}

	for _, o := range overlays {
		if err := t.remote(ctx, to, overlayCreateCmdline(o), nil); err != nil {
			return fmt.Errorf("create the overlay of %s on %s: %w", o.Target, to, err)
		}
	}

	t.Log().Infof("migrating container %s to %s", t.Name, to)
	if err := t.migrate(ctx, to, copied, len(overlays) > 0); err != nil {
		t.Log().Warnf("migrate container %s to %s: %s", t.Name, to, err)
		return fmt.Errorf("migrate container: %w", err)
	}
	migrated = true

	if len(overlays) > 0 {
		t.finishOverlays(ctx, to, overlays, definition)
	}

	// Reverse the order of post-move actions, so that the first one is executed first.
	slices.Reverse(postMovers)
	for _, dev := range postMovers {
		if err := dev.PostMove(ctx, to); err != nil {
			return err
		}
	}

	return nil
}

// finishOverlays ends a move that copied the overlays: the destination merges
// them into its disks and puts the guest back on them, and both nodes get the
// definition the guest had before the move back, and lose the overlay files.
//
// A destination failing to merge keeps the guest on its overlays, which hold
// what it wrote during the move: the overlays and the definition naming them
// are left there, as the guest needs them, and the error says how to merge
// them by hand. This node gets its definition back either way: the guest no
// longer runs here, and a definition naming the overlays would start it on a
// stale one.
func (t *T) finishOverlays(ctx context.Context, to string, overlays []moveOverlay, definition []byte) {
	var commitErrs []string
	for _, o := range overlays {
		cmdline := "virsh " + strings.Join(blockcommitArgs(t.Name, o.Target), " ")
		if err := t.remote(ctx, to, cmdline, nil); err != nil {
			commitErrs = append(commitErrs, err.Error())
		}
	}
	if len(commitErrs) > 0 {
		t.Log().Errorf("the guest runs on %s on overlays its disks %s are not merged with, until 'virsh blockcommit %s <disk> --active --pivot' is run there for each: %s",
			to, overlayTargets(overlays), t.Name, strings.Join(commitErrs, "; "))
	} else {
		if err := t.remote(ctx, to, "virsh define /dev/stdin", definition); err != nil {
			t.Log().Warnf("restore the definition of %s on %s: %s", t.Name, to, err)
		}
		if err := t.remote(ctx, to, removeOverlaysCmdline(overlays), nil); err != nil {
			t.Log().Warnf("remove the overlays on %s: %s", to, err)
		}
	}
	if err := t.defineFrom(ctx, definition); err != nil {
		t.Log().Warnf("restore the definition of %s: %s", t.Name, err)
	}
	removeOverlays(overlays)
}

// undoOverlays puts the guest still running here back on its disks after a
// move that failed: the overlays are merged into the disks, the definition is
// the one it had before, and the overlay files are removed on both nodes.
func (t *T) undoOverlays(ctx context.Context, to string, overlays []moveOverlay, definition []byte) {
	if err := t.commitOverlays(ctx, overlays); err != nil {
		t.Log().Errorf("the guest runs on overlays its disks %s are not merged with, until 'virsh blockcommit %s <disk> --active --pivot' is run for each: %s",
			overlayTargets(overlays), t.Name, err)
		return
	}
	if err := t.defineFrom(ctx, definition); err != nil {
		t.Log().Warnf("restore the definition of %s: %s", t.Name, err)
	}
	removeOverlays(overlays)
	if err := t.remote(ctx, to, removeOverlaysCmdline(overlays), nil); err != nil {
		t.Log().Warnf("remove the overlays on %s: %s", to, err)
	}
}

func (t *T) Stop(ctx context.Context) error {
	if v, err := t.isDown(ctx); err != nil {
		return err
	} else if v {
		t.Log().Infof("container %s is already down", t.Name)
		return t.networkDown(ctx)
	}
	if to := actioncontext.MoveTo(ctx); to != "" {
		return t.Move(ctx, to)
	}
	if err := t.containerStop(ctx); err != nil {
		return err
	}
	return t.networkDown(ctx)
}

func (t *T) waitForDown(ctx context.Context, timeout, interval time.Duration) bool {
	t.Log().Attr("timeout", timeout).Infof("wait for %s shutdown (timeout %s)", t.Name, timeout)
	return waitfor.TrueCtx(ctx, timeout, interval, func() bool {
		v, err := t.isDown(ctx)
		if err != nil {
			// The state is not known: not down, or a failing virsh would
			// make a stop report a guest down that is not.
			t.Log().Warnf("wait for %s shutdown: %s", t.Name, err)
			return false
		}
		return v
	})
}

// actOrDown runs an action stopping the domain, and says it done if it failed
// with the domain down all the same: the domain can power off on its own in
// the moment between the read of its state and the action, as a guest
// finishing its shutdown when the stop timeout expires, and the action then
// fails on a domain that is not running. Being down is what the stop asked
// for, so the state decides, not the error, whose text virsh translates.
func (t *T) actOrDown(ctx context.Context, name string, fn func(context.Context) error) error {
	err := fn(ctx)
	if err == nil {
		return nil
	}
	if down, stateErr := t.isDown(ctx); stateErr == nil && down {
		t.Log().Infof("%s %s failed, and the domain is down: %s", name, t.Name, err)
		return nil
	}
	return err
}

func (t *T) waitForUp(ctx context.Context, timeout, interval time.Duration) bool {
	t.Log().Attr("timeout", timeout).Infof("wait for %s up (timeout %s)", t.Name, timeout)
	return waitfor.TrueCtx(ctx, timeout, interval, func() bool {
		v, err := t.isUp(ctx)
		if err != nil {
			t.Log().Errorf("abort waiting for %s up: %s", t.Name, err)
			return true
		}
		return v
	})
}

func (t *T) waitForPing(ctx context.Context, timeout, interval time.Duration) bool {
	if t.QGA {
		return true
	}
	t.Log().Attr("timeout", timeout).Infof("wait for %s ping (timeout %s)", t.Name, timeout)
	return waitfor.TrueCtx(ctx, timeout, interval, func() bool {
		v, err := t.isPinging()
		if err != nil {
			t.Log().Errorf("abort waiting for %s ping: %s", t.Name, err)
			return true
		}
		return v
	})
}

func (t *T) waitForOperational(ctx context.Context, timeout, interval time.Duration) bool {
	t.Log().Attr("timeout", timeout).Infof("wait for %s operational (timeout %s)", t.Name, timeout)
	return waitfor.TrueCtx(ctx, timeout, interval, func() bool {
		v, err := t.isOperational(ctx)
		if err != nil {
			t.Log().Errorf("abort waiting for %s operational: %s", t.Name, err)
			return true
		}
		if v && t.QGA && t.QGAOperationalDelay != nil {
			// qga is operational, but we have no generic method to ensure
			// the os is far enough in the boot for a encap start to succeed
			// (network, sssd, dockerd, ... may need to be started but we don't
			// know if they are managed by systemd, openrc, ...)
			time.Sleep(*t.QGAOperationalDelay)
		}
		return v
	})
}

func (t *T) containerStop(ctx context.Context) error {
	state, err := t.domState(ctx)
	if err != nil {
		return err
	}
	switch state {
	case DomStateShutOff, DomStateNone:
		return nil
	case DomStateRunning:
		if err := t.actOrDown(ctx, "shutdown", t.stop); err != nil {
			return err
		}
		return t.waitDownOrDestroy(ctx)
	case DomStateBlocked, DomStatePaused, DomStateCrashed:
		return t.actOrDown(ctx, "destroy", t.destroy)
	default:
		// A state no shutdown applies to, as "in shutdown", a qemu not
		// ending its power off, or "pmsuspended": waited for down, then
		// destroyed, as v2 did. Skipped, the stop reported the domain
		// stopped, and the resources under it were stopped with it up.
		t.Log().Infof("container state=%s: wait for it to go down", state)
		return t.waitDownOrDestroy(ctx)
	}
}

// waitDownOrDestroy waits for the domain to go down, and destroys it if it
// does not. The wait leaves the destroy time before the deadline of the
// action: ending with it, the destroy failed on the context expired, and the
// domain stayed up.
func (t *T) waitDownOrDestroy(ctx context.Context) error {
	if d := rescontainer.ShutdownWait(ctx, *t.StopTimeout); d > 0 && t.waitForDown(ctx, d, 2*time.Second) {
		return nil
	}
	// The domain may have gone down since the last look of the wait.
	if down, err := t.isDown(ctx); err == nil && down {
		return nil
	}
	t.Log().Warnf("waited too long for shutdown")
	return t.actOrDown(ctx, "destroy", t.destroy)
}

func (t *T) isUp(ctx context.Context) (bool, error) {
	state, err := t.domState(ctx)
	if err != nil {
		return false, err
	}
	return isUpFromState(state), nil
}

func isUpFromState(state string) bool {
	if state == DomStateRunning {
		return true
	}
	return false
}

func (t *T) isDown(ctx context.Context) (bool, error) {
	state, err := t.domState(ctx)
	if err != nil {
		return false, err
	}
	return isDownFromState(state), nil
}

func isDownFromState(state string) bool {
	switch state {
	case DomStateShutOff, DomStateNone:
		return true
	}
	return false
}

func (t *T) domState(ctx context.Context) (string, error) {
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName("virsh"),
		command.WithVarArgs("dominfo", t.Name),
		command.WithBufferedStdout(),
		command.WithBufferedStderr(),
		command.WithIgnoredExitCodes(0, 1),
	)
	err := cmd.Run()
	if err != nil {
		return "", err
	}
	if strings.Contains(string(cmd.Stderr()), "failed to get domain") {
		return DomStateNone, nil
	}
	return domStateFromReader(bytes.NewReader(cmd.Stdout()))
}

func domStateFromReader(r io.Reader) (string, error) {
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		s := scanner.Text()
		if strings.HasPrefix(s, "State:") {
			return strings.TrimSpace(s[len("State:"):]), nil
		}
	}
	return "", fmt.Errorf("state not found")
}

func (t *T) hasConfigFile() bool {
	p := t.configFile()
	return file.Exists(p)
}

func (t *T) hasAutostartFile() bool {
	p := t.autostartFile()
	return file.Exists(p)
}

func (t *T) firmwareFiles() ([]string, error) {
	files := make([]string, 0)
	cf := t.configFile()
	f, err := os.Open(cf)
	if err != nil {
		return files, err
	}
	defer f.Close()
	doc, err := xmlquery.Parse(f)
	if err != nil {
		return files, err
	}

	es, err := xmlquery.QueryAll(doc, "//domain/os/nvram")
	if err == nil && len(es) > 0 && es[0] != nil {
		files = append(files, es[0].Data)
	}

	es, err = xmlquery.QueryAll(doc, "//domain/os/loader")
	if err == nil && len(es) > 0 && es[0] != nil {
		files = append(files, es[0].Data)
	}

	return files, nil
}

func (t *T) HasEFI() (bool, error) {
	cf := t.configFile()
	f, err := os.Open(cf)
	if err != nil {
		return false, err
	}
	defer f.Close()
	doc, err := xmlquery.Parse(f)
	if err != nil {
		return false, err
	}
	es, err := xmlquery.QueryAll(doc, "//domain/os/nvram")
	if err != nil {
		return false, err
	}
	if len(es) > 0 {
		return true, nil
	}
	es, err = xmlquery.QueryAll(doc, "//domain/os")
	if err != nil {
		return false, err
	}
	for _, e := range es {
		return e.SelectAttr("firmware") == "efi", nil
	}
	return false, nil
}

func (t *T) SubDevices(ctx context.Context) device.L {
	l := make(device.L, 0)
	cf := t.configFile()
	f, err := os.Open(cf)
	if err != nil {
		return l
	}
	defer f.Close()
	doc, err := xmlquery.Parse(f)
	if err != nil {
		return l
	}
	es, err := xmlquery.QueryAll(doc, "//domain/devices/disk/source")
	if err != nil {
		t.Log().Warnf("SubDevices: %s", err)
		return l
	}
	for _, e := range es {
		if dev := e.SelectAttr("dev"); dev != "" {
			l = append(l, device.New(dev))
		}
	}
	return l
}

// ConfigError implements resource.ConfigErrorer: a kvm container defined
// for a node not kvm capable is an error of the configuration, which a
// change of its nodes fixes. The node has no virsh, which the start, and
// every action on the guest, run: om set nothing up there.
//
// A guest running all the same, started before the node lost virsh, holds
// what a change would leave behind: libvirt keeps the pid file of a running
// guest, and the error is not reported then.
//
// A memory cap below what the guest is defined with is one too: the guest
// would be killed the moment it touches enough of its memory, which it does
// by booting, and running looks like a crash of the guest.
//
// So are net_rules the node can not apply, as on a node without nft: the
// start refuses them before it sets anything up.
func (t *T) ConfigError(ctx context.Context) error {
	if t.hasGuestPIDFile() {
		return nil
	}
	if !capabilities.Has(drvID.Cap()) {
		return fmt.Errorf("this node is not kvm capable")
	}
	if err := t.netIssue(); err != nil {
		return err
	}
	return t.memCapError()
}

// hasGuestPIDFile says whether libvirt holds a pid file for the guest, which it
// does while the guest runs, and true when it can not tell.
func (t *T) hasGuestPIDFile() bool {
	for _, dir := range guestPIDDirs {
		_, err := os.Stat(filepath.Join(dir, t.Name+".pid"))
		if !errors.Is(err, os.ErrNotExist) {
			return true
		}
	}
	return false
}

func (t *T) Status(ctx context.Context) status.T {
	/* TODO
	if pg := t.GetPG(); pg != nil && pg.IsFrozen() {
		t.StatusLog().Info("pg %s is frozen", pg)
		return status.NotApplicable
	}
	*/
	if t.hasAutostartFile() {
		t.StatusLog().Warn("container auto boot is on")
	}
	if !capabilities.Has(drvID.Cap()) {
		t.StatusLog().Info("this node is not kvm capable")
		return status.Undef
	}
	state, err := t.domState(ctx)
	if err != nil {
		t.StatusLog().Error("%s", err)
		return status.Undef
	}
	switch {
	case isUpFromState(state):
		t.statusNetwork(ctx)
		if group := t.misplacedIn(); group != "" {
			t.StatusLog().Warn("the guest runs in %s, out of its process group: no cap holds it", group)
		}
		return status.Up
	case isDownFromState(state):
		return status.Down
	default:
		t.StatusLog().Warn("dom state is %s", state)
		return status.Warn
	}
}

// Label implements Label from resource.Driver interface,
// it returns a formatted short description of the Resource
func (t *T) Label(_ context.Context) string {
	return t.Name
}

func (t *T) provisioned(ctx context.Context) (bool, error) {
	if state, err := t.domState(ctx); err != nil {
		return false, err
	} else if state == DomStateNone {
		return false, nil
	} else {
		return true, nil
	}
}

func (t *T) UnprovisionAsFollower(ctx context.Context) error {
	if err := t.releaseAddrs(); err != nil {
		return err
	}
	if err := t.removeCDROM(); err != nil {
		return err
	}
	if err := t.removeSerialLog(); err != nil {
		return err
	}
	isProvisioned, err := t.provisioned(ctx)
	if err != nil {
		return err
	}
	if !isProvisioned {
		t.Log().Infof("skip kvm unprovision: container is not provisioned")
		// A definition another node sent is a file libvirt did not load. Left
		// behind, it says the domain is defined to the next provision.
		if err := os.Remove(t.configFile()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if t.hasConfigFile() {
		if err := t.undefine(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (t *T) UnprovisionAsLeader(ctx context.Context) error {
	if err := t.UnprovisionAsFollower(ctx); err != nil {
		return err
	}
	return nil
}

// ProvisionAsFollower leaves a guest the keywords describe to the leader: the
// image would be written over a disk the nodes may share, or hold a copy of, and
// a second guest started on it. The definition reaches this node as the one of
// any guest does. A guest made by a command stays that command's: it runs on
// the nodes the resource is not shared by.
func (t *T) ProvisionAsFollower(ctx context.Context) error {
	if t.hasSpec() || t.IsShared() {
		t.Log().Infof("skip kvm provision: the placement leader makes the guest")
		return nil
	}
	return t.ProvisionAsLeader(ctx)
}

func (t *T) ProvisionAsLeader(ctx context.Context) (err error) {
	isProvisioned, err := t.provisioned(ctx)
	if err != nil {
		return err
	}
	if isProvisioned {
		t.Log().Infof("skip kvm provision: container is provisioned")
		return nil
	}
	if err := t.memCapError(); err != nil {
		return err
	}
	// An installer no guest went on with is not kept, as large as a disk may be.
	defer func() {
		if err == nil {
			return
		}
		if rerr := t.removeCDROM(); rerr != nil {
			t.Log().Warnf("%s", rerr)
		}
	}()
	base := t.VirtInst
	if t.hasSpec() {
		l, cleanup, err := t.specCommand(ctx)
		defer cleanup()
		if err != nil {
			return err
		}
		base = l
	}
	if len(base) == 0 {
		return fmt.Errorf("the 'virtinst' parameter must be set, or the keywords describing the guest")
	}
	// virt-install starts the guest, which is to run capped from then on.
	if err := t.ApplyPG(ctx); err != nil {
		return err
	}
	virtInst := t.virtInstWithVsock(ctx, base)
	if t.definesWithoutXML(virtInst) {
		return t.provisionDefined(ctx, virtInst)
	}
	virtInst, err = t.withPartition(virtInst)
	if err != nil {
		return err
	}
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName(virtInst[0]),
		command.WithArgs(virtInst[1:]),
		command.WithLogger(t.Log()),
		command.WithCommandLogLevel(zerolog.InfoLevel),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		// virt-install tells its advice there, of a provision going well: its
		// failure is told by its exit code.
		command.WithStderrLogLevel(zerolog.WarnLevel),
		//command.WithTimeout(*t.ProvisionTimeout),
	)
	return cmd.Run()
}

func (t *T) Unprovision(ctx context.Context) error {
	return nil
}

func (t *T) Provisioned(ctx context.Context) (provisioned.T, error) {
	if t.hasConfigFile() {
		return provisioned.True, nil
	}
	return provisioned.False, nil
}

func (t *T) rcmd() ([]string, error) {
	var l []string
	if len(t.RCmd) > 0 {
		l = t.RCmd
	}
	if len(l) == 0 {
		return nil, fmt.Errorf("unable to identify a remote command method, install ssh or set the rcmd keyword")
	}
	a := args.New(l...)
	if strings.Contains(l[0], "ssh") {
		a.DropOptionAndAnyValue("-i")
		if sshKeyFile := t.GetSSHKeyFile(); sshKeyFile != "" {
			a.Append("-i", sshKeyFile)
		}
	}
	a.Append(t.GetHostname())
	return a.Get(), nil
}

// Enter opens a shell in the guest: through vsock when the guest serves it,
// through the rcmd otherwise. What the session started failing is not a
// reason to enter the other way.
func (t *T) Enter(ctx context.Context) error {
	err := t.enterViaVsock(ctx)
	if err == nil {
		return nil
	}
	if !errors.Is(err, console.ErrNoSession) {
		return err
	}
	t.Log().Debugf("enter through vsock: %s", err)
	rcmd, err := t.rcmd()
	if err != nil {
		return err
	}
	return t.enterViaRCmd(rcmd)
}

// enterViaVsock runs a shell of the guest on this terminal, and returns
// console.ErrNoSession when nothing ran in the guest.
func (t *T) enterViaVsock(ctx context.Context) error {
	url, err := t.EncapAPIURL(ctx)
	if err != nil {
		return fmt.Errorf("%w: %w", console.ErrNoSession, err)
	}
	if url == "" {
		return fmt.Errorf("%w: no vsock", console.ErrNoSession)
	}
	bearer, err := t.EncapAPIBearer(ctx)
	if err != nil {
		return fmt.Errorf("%w: %w", console.ErrNoSession, err)
	}
	c, err := client.New(client.WithURL(url), client.WithBearer(bearer), client.WithTimeout(0))
	if err != nil {
		return fmt.Errorf("%w: %w", console.ErrNoSession, err)
	}
	result, err := c.VsockShell(ctx, t.GetHostname(), os.Stdin, os.Stdout)
	switch {
	case err != nil:
		return err
	case result.Reason == console.ReasonError:
		return errors.New(result.Text)
	case result.Code != 0:
		return console.ExitStatus(result.Code)
	}
	return nil
}

func (t *T) execViaRCmd(ctx context.Context, args []string) error {
	cmd := command.New(
		command.WithContext(ctx),
		command.WithName(args[0]),
		command.WithArgs(args[1:]),
		command.WithLogger(t.Log()),
		command.WithStdoutLogLevel(zerolog.TraceLevel),
		command.WithStderrLogLevel(zerolog.TraceLevel),
		command.WithCommandLogLevel(zerolog.TraceLevel),
	)
	return cmd.Run()
}

func (t *T) enterViaRCmd(rcmd []string) error {
	width, height, err := terminal.GetSize(0)
	if err != nil {
		return err
	}
	_ = width
	_ = height
	return syscall.Exec(rcmd[0], rcmd, os.Environ())
}

func (t *T) GetHostname() string {
	if t.Hostname != "" {
		return t.Hostname
	}
	return t.Name
}

func (t *T) obj() (interface{}, error) {
	return object.New(t.Path, object.WithVolatile(true))
}

func (t *T) resourceHandlingDevice(ctx context.Context, p device.T) (resource.Driver, error) {
	obj, err := t.obj()
	if err != nil {
		return nil, err
	}
	return obj.(object.Actor).ResourceHandlingDevice(ctx, p)
}

/*
func (t *Path) ContainerHead() (string, error) {
	return t.rootDir()
}
*/

// cgroupDir returns the container resource cgroup path, relative to a controller head.
func (t *T) cgroupDir() string {
	return t.GetPGID()
}

func (t *T) Abort(ctx context.Context) bool {
	if v, err := t.isUp(ctx); err != nil {
		t.Log().Warnf("abort? dom state test failed: %s", err)
		return false
	} else if v {
		// the local instance is already up.
		// let the local start report the unnecessary start steps
		// but skip further abort tests
		return false
	} else {
		hn := t.GetHostname()
		return t.abortPing(hn) || t.abortPeerUp(hn)
	}
}

func (t *T) abortPing(hn string) bool {
	if t.QGA {
		return false
	}
	timeout := 5 * time.Second
	t.Log().Infof("abort? checking %s availability with ping (%s)", hn, timeout)
	isAlive, err := ping.Ping(hn, timeout)
	if err != nil {
		t.Log().Errorf("abort? ping failed: %s", err)
		return true
	}
	if isAlive {
		t.Log().Errorf("abort! %s is alive", hn)
		return true
	} else {
		t.Log().Tracef("abort? %s is not alive", hn)
		return false
	}
}

func (t *T) abortPeerUp(hn string) bool {
	if n, err := t.upPeer(); err != nil {
		return false
	} else if n != "" {
		t.Log().Infof("abort! %s is up on %s", hn, n)
		return true
	}
	return false
}

func (t *T) upPeer() (string, error) {
	isPeerUp := func(n string) (bool, error) {
		client, err := t.NewSSHClient(n)
		if err != nil {
			return false, err
		}
		defer client.Close()
		session, err := client.NewSession()
		if err != nil {
			return false, err
		}
		defer session.Close()
		var b bytes.Buffer
		session.Stdout = &b
		cmd := fmt.Sprintf("virsh dominfo %s", t.Name)
		err = session.Run(cmd)
		if err != nil {
			ee := err.(*ssh.ExitError)
			ec := ee.Waitmsg.ExitStatus()
			return ec == 0, err
		}
		state, err := domStateFromReader(io.Reader(&b))
		if err != nil {
			return false, err
		}
		return isUpFromState(state), err
	}
	for _, n := range t.Peers {
		if n == t.Hostname {
			continue
		}
		if v, err := isPeerUp(n); err != nil {
			t.Log().Tracef("ssh abort check on %s: %s", n, err)
			continue
		} else if v {
			return n, nil
		}
	}
	return "", nil
}

func (t *T) EncapCmd(ctx context.Context, args []string, envs []string, stdin io.Reader) (resource.Commander, error) {
	if t.QGA {
		return t.EncapCmdWithQGA(ctx, args, envs, stdin)
	} else {
		return t.EncapCmdWithRCmd(ctx, args, envs, stdin)
	}
}

func (t *T) EncapCmdWithQGA(ctx context.Context, args []string, envs []string, stdin io.Reader) (*qgaCommand, error) {
	if len(args) < 1 {
		return nil, fmt.Errorf("EncapCmdWithQGA call with empty a 'args []string' argument")
	}
	cmd := &qgaCommand{
		Ctx:    ctx,
		Name:   t.Name,
		Path:   args[0],
		Args:   args[1:],
		Envs:   envs,
		Stdin:  stdin,
		varDir: t.VarDir(),
		logger: t.Log(),
	}
	return cmd, nil
}

func (t *T) EncapCmdWithRCmd(ctx context.Context, args []string, envs []string, stdin io.Reader) (*exec.Cmd, error) {
	baseArgs, err := t.rcmd()
	if err != nil {
		return nil, err
	}
	baseArgs = append(baseArgs, envs...)
	baseArgs = append(baseArgs, args...)
	cmd := exec.CommandContext(ctx, baseArgs[0], baseArgs[1:]...)
	cmd.Stdin = stdin
	return cmd, nil
}

func (t *T) rcmdCp(ctx context.Context, src, dst string) error {
	baseArgs, err := t.rcmd()
	if err != nil {
		return err
	}
	baseArgs[0] = strings.Replace(baseArgs[0], "ssh", "scp", 1)
	baseArgs = append(baseArgs[:len(baseArgs)-1], src, t.GetHostname()+":"+dst)
	cmd := exec.CommandContext(ctx, baseArgs[0], baseArgs[1:]...)
	return cmd.Run()
}

func (t *T) EncapCp(ctx context.Context, src, dst string) error {
	if t.QGA {
		return qgaCp(ctx, t.Name, src, dst)
	}
	return t.rcmdCp(ctx, src, dst)
}

// EncapAPIURL implements resource.EncapAPIer: the vsock address of the guest
// daemon, empty with no port configured or no vsock device.
//
// The context id is read from the running domain at each call, never stored:
// libvirt allocates it per hypervisor, and a start or a live migration may
// change it.
func (t *T) EncapAPIURL(ctx context.Context) (string, error) {
	if t.VsockPort <= 0 {
		return "", nil
	}
	b, err := t.liveDefinition(ctx)
	if err != nil {
		return "", err
	}
	cid, ok := vsockCID(b)
	if !ok {
		return "", nil
	}
	return fmt.Sprintf("%s%d:%d", reqh2.VsockPrefix, cid, t.VsockPort), nil
}

// EncapAPIBearer implements resource.EncapAPIer: a token of the key of the
// cluster, for this domain. A process of this node that can bind a reserved
// port, but not read that key, has none.
func (t *T) EncapAPIBearer(ctx context.Context) (string, error) {
	b, err := t.liveDefinition(ctx)
	if err != nil {
		return "", err
	}
	guest := domainUUID(b)
	if guest == "" {
		return "", fmt.Errorf("the definition of %s has no uuid", t.Name)
	}
	key, err := clusterSignKey()
	if err != nil {
		return "", err
	}
	return vsockauth.NewToken(key, guest)
}

// StatusInfo implements resource.StatusInfoer: the name of the domain, and the
// context id of its vsock device while it runs. It tells what the guest is
// reached at now, for an operator: a user of it reads the running domain,
// a status being stale after a live migration.
func (t *T) StatusInfo(ctx context.Context) map[string]any {
	m := map[string]any{"name": t.Name}
	if addrs := t.guestAddrs(); len(addrs) > 0 {
		m[resource.IPAddrInfoKey] = addrs[0]
		if len(addrs) > 1 {
			m[resource.IPAddrsInfoKey] = addrs
		}
	}
	if t.VsockPort <= 0 {
		return m
	}
	if b, err := t.liveDefinition(ctx); err == nil {
		if cid, ok := vsockCID(b); ok {
			m["vsock_cid"] = cid
		}
	}
	return m
}

// virtInstWithVsock returns the virtinst command, with the vsock device the
// master prefers to reach the guest through, when the command can add it. A
// custom script, or a virt-install too old for the option, is run as it is:
// the guest is reached the other ways.
func (t *T) virtInstWithVsock(ctx context.Context, args []string) []string {
	if t.VsockPort <= 0 || !isVirtInstall(args) {
		return args
	}
	if slices.Contains(args, "--vsock") {
		// The command says the device. The guest still has to know the key.
		return withHypervisorKey(args, t.oemStringOrWarn())
	}
	if !hasHostVsock() {
		t.Log().Infof("this hypervisor has no %s: the guest has no vsock device", hostVsockDevice)
		return args
	}
	if !hasVirtInstOption(virtInstVsockCap) {
		t.Log().Infof("%s has no --vsock option: the guest has no vsock device", args[0])
		return args
	}
	return withHypervisorKey(withVsockDevice(args), t.oemStringOrWarn())
}

// oemStringOrWarn returns the OEM string of the key, empty when it can not tell.
func (t *T) oemStringOrWarn() string {
	oem, err := hypervisorOEMString()
	if err != nil {
		t.Log().Warnf("the daemon of the guest will not trust this node on vsock: %s", err)
		return ""
	}
	return oem
}

func isVirtInstall(args []string) bool {
	return len(args) > 0 && filepath.Base(args[0]) == "virt-install"
}

func withVsockDevice(args []string) []string {
	return append(slices.Clone(args), "--vsock", "cid.auto=yes")
}

// withHypervisorKey returns the virt-install command writing the OEM string in
// the firmware of the guest. A command saying its own --sysinfo is left to the
// start, which adds the string to what it says: virt-install does not merge two.
func withHypervisorKey(args []string, oem string) []string {
	if oem == "" || slices.Contains(args, "--sysinfo") {
		return args
	}
	return append(slices.Clone(args), "--sysinfo", "oemStrings.entry0="+oem)
}

// clusterSignKey returns the key the cluster signs the vsock tokens with,
// the private key of the cluster authority.
func clusterSignKey() (*rsa.PrivateKey, error) {
	b, err := object.ClusterCAPrivateKey()
	if err != nil {
		return nil, err
	}
	return vsockauth.ParseSignKey(b)
}

// hypervisorOEMString returns the string of the firmware of a guest naming the
// key of the cluster, empty when it can not tell: the daemon of the guest then
// grants nothing, and the guest is reached the other ways.
func hypervisorOEMString() (string, error) {
	key, err := clusterSignKey()
	if err != nil {
		return "", err
	}
	return vsockauth.OEMString(&key.PublicKey)
}

// doHypervisorKey writes the key its daemon verifies this node with in the
// firmware of a guest served on vsock, for a guest defined before it had one.
// The key is a public one, as it shows on the qemu command line.
//
// The port having a default, most guests come here with no vsock device: they
// are left as they are, a qemu too old for vsock also refusing the OEM strings.
func (t *T) doHypervisorKey() {
	if t.VsockPort <= 0 || !hasHostVsock() {
		return
	}
	b, err := os.ReadFile(t.configFile())
	if err == nil && !vsockDeviceRegexp.Match(b) {
		return
	}
	var oem string
	if err == nil {
		oem, err = hypervisorOEMString()
	}
	if err == nil {
		err = setHypervisorKey(t.configFile(), oem)
	}
	if err != nil {
		t.Log().Warnf("the daemon of the guest will not trust this node on vsock: %s", err)
	}
}

// vsockCID returns the context id of the domain definition b.
func vsockCID(b []byte) (int, bool) {
	m := vsockCIDRegexp.FindSubmatch(b)
	if m == nil {
		return 0, false
	}
	cid, err := strconv.Atoi(string(m[1]))
	if err != nil {
		return 0, false
	}
	return cid, true
}

// hasHostVsock says whether this hypervisor can give a guest a vsock device.
// libvirt has no capability telling, and this is what qemu opens: the kernel
// creates the node when it has the vhost_vsock module, and loads it at open.
func hasHostVsock() bool {
	return file.Exists(hostVsockDevice)
}

// checkPeerVsock refuses a move of a guest running with a vsock device to a
// hypervisor with no vsock support, which libvirt refuses only once the move
// has released the resources of the guest. A device can not be dropped from a
// running guest: it moves once stopped. A peer that can not be asked is left
// for libvirt to judge.
func (t *T) checkPeerVsock(ctx context.Context, to string) error {
	b, err := t.liveDefinition(ctx)
	if err != nil || !vsockDeviceRegexp.Match(b) {
		return nil
	}
	client, err := t.NewSSHClient(to)
	if err != nil {
		t.Log().Debugf("check %s on %s: %s", hostVsockDevice, to, err)
		return nil
	}
	defer func() { _ = client.Close() }()
	session, err := client.NewSession()
	if err != nil {
		t.Log().Debugf("check %s on %s: %s", hostVsockDevice, to, err)
		return nil
	}
	defer func() { _ = session.Close() }()
	var exitErr *ssh.ExitError
	if err := session.Run("test -e " + hostVsockDevice); errors.As(err, &exitErr) {
		return fmt.Errorf("the guest runs with a vsock device and %s has no %s: stop it to move it there", to, hostVsockDevice)
	}
	return nil
}

// definitionWithoutVsock writes the configuration file without its vsock
// device to a temporary file, and returns its path, empty when it has no such
// device.
func (t *T) definitionWithoutVsock() (string, error) {
	b, err := os.ReadFile(t.configFile())
	if err != nil {
		return "", err
	}
	stripped, ok := dropVsockDevice(b)
	if !ok {
		return "", nil
	}
	f, err := os.CreateTemp("", t.Name+".*.xml")
	if err != nil {
		return "", err
	}
	_, err = f.Write(stripped)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// dropVsockDevice returns the domain definition b without its vsock device,
// and whether it had one.
func dropVsockDevice(b []byte) ([]byte, bool) {
	if !vsockDeviceRegexp.Match(b) {
		return b, false
	}
	return vsockDeviceRegexp.ReplaceAll(b, nil), true
}

func (t *T) GetOsvcRootPath() string {
	if t.OsvcRootPath != "" {
		return filepath.Join(t.OsvcRootPath, "bin", "om")
	}
	return filepath.Join(rawconfig.Paths.Bin, "om")
}

func (t *T) qgaPing(ctx context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err := qgaPing(ctx, t.Name)
	if err != nil {
		t.Log().Tracef("qgaPing: %s", err)
		return false, nil
	}
	return true, nil
}
