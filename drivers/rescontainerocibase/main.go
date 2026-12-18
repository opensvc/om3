// Package rescontainerocibase provides base settings for to implement resource
// container oci drivers.
//
// It Defines BT that may help container oci composition for resource container
// oci driver interface.
//
// It Defines Executor that implements Executer interface.
//
// It Defines ExecutorArg that implements ExecutorArgser interface.
package rescontainerocibase

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/kballard/go-shellquote"
	"golang.org/x/sys/unix"

	"github.com/opensvc/om3/v3/core/actioncontext"
	"github.com/opensvc/om3/v3/core/actionrollback"
	"github.com/opensvc/om3/v3/core/datarecv"
	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/resourceid"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/core/vpath"
	"github.com/opensvc/om3/v3/drivers/rescontainer"
	"github.com/opensvc/om3/v3/drivers/shared/netwarden"
	"github.com/opensvc/om3/v3/util/args"
	"github.com/opensvc/om3/v3/util/envprovider"
	"github.com/opensvc/om3/v3/util/pg"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/stringslice"
	"github.com/opensvc/om3/v3/util/ulimit"
)

type (
	BT struct {
		resource.T
		resource.Restart
		resource.SCSIPersistentReservation
		ObjectDNSDomain string         `json:"object_dns_domain"`
		PG              pg.Config      `json:"pg"`
		Path            naming.Path    `json:"path"`
		ObjectID        uuid.UUID      `json:"object_id"`
		SCSIReserv      bool           `json:"scsireserv"`
		PromoteRW       bool           `json:"promote_rw"`
		NoPreemptAbort  bool           `json:"no_preempt_abort"`
		OsvcRootPath    string         `json:"osvc_root_path"`
		GuestOS         string         `json:"guest_os"`
		Name            string         `json:"name"`
		Hostname        string         `json:"hostname"`
		Image           string         `json:"image"`
		ImagePullPolicy string         `json:"image_pull_policy"`
		ImagePrefetch   string         `json:"image_prefetch"`
		CWD             string         `json:"cwd"`
		User            string         `json:"user"`
		Command         []string       `json:"command"`
		DNS             []string       `json:"dns"`
		DNSExtra        []string       `json:"dns_extra"`
		DNSSearch       []string       `json:"dns_search"`
		RunArgs         []string       `json:"run_args"`
		Entrypoint      []string       `json:"entrypoint"`
		Detach          bool           `json:"detach"`
		Remove          bool           `json:"remove"`
		Privileged      bool           `json:"privileged"`
		AppArmorProfile string         `json:"apparmor_profile"`
		Init            bool           `json:"init"`
		Interactive     bool           `json:"interactive"`
		TTY             bool           `json:"tty"`
		VolumeMounts    []string       `json:"volume_mounts"`
		Env             []string       `json:"environment"`
		SecretsEnv      []string       `json:"secrets_environment"`
		ConfigsEnv      []string       `json:"configs_environment"`
		Devices         []string       `json:"devices"`
		NetNS           string         `json:"netns"`
		UserNS          string         `json:"userns"`
		PIDNS           string         `json:"pidns"`
		IPCNS           string         `json:"ipcns"`
		UTSNS           string         `json:"utsns"`
		ReadOnly        string         `json:"read_only"`
		RegistryCreds   string         `json:"registry_creds"`
		Registry        string         `json:"registry"`
		PullTimeout     *time.Duration `json:"pull_timeout"`
		StartTimeout    *time.Duration `json:"start_timeout"`
		StopTimeout     *time.Duration `json:"stop_timeout"`
		QuiesceCmd      string         `json:"quiesce"`
		QuiesceInput    string         `json:"quiesce_input"`
		QuiesceReady    string         `json:"quiesce_ready"`
		ResumeInput     string         `json:"resume_input"`
		QuiesceTimeout  *time.Duration `json:"quiesce_timeout"`
		Sysctl          []string       `json:"sysctl"`
		Limit           ulimit.Config  `json:"limit"`
		CapAdd          []string       `json:"cap_add"`
		CapDrop         []string       `json:"cap_drop"`
		LogOutputs      bool           `json:"log_outputs"`
		UXGrant         []string       `json:"uxgrant"`

		// QuietRunOutput leaves the output of the commands running the
		// container unlogged as it comes: a task reads it after the run,
		// from the logs of the container, when its log keyword asks.
		QuietRunOutput bool `json:"-"`

		// Net are the rules of net_rules filtering the network
		// of the container.
		Net netwarden.T `json:"net"`

		// imageEngine and imageStore are the engine of the container
		// and the store its image is pulled to: see SetImageStore.
		imageEngine string
		imageStore  string

		executer   Executer
		xContainer map[string]containerNamer
	}

	BindMount struct {
		Source string
		Target string
		Option string
	}
)

type (
	// ExecuteContainer interface defines the functions used to manage container
	// lifecycle.
	ExecuteContainer interface {
		Enter(context.Context) error
		Start(context.Context) error
		Stop(context.Context) error
		Remove(context.Context) error
		Run(context.Context) error
	}

	ExecuteEncaper interface {
		EncapCp(context.Context, string, string) error
		EncapCmd(context.Context, []string, []string, io.Reader) (*exec.Cmd, error)
	}

	// ExecuteImager interface defines the functions used to manage container
	// image lifecycle.
	ExecuteImager interface {
		HasImage(context.Context) (bool, string, error)
		Pull(ctx context.Context, auth []byte) error

		// LoadImage loads in the store the archive of an image, as
		// the save of an engine wrote it.
		LoadImage(context.Context, io.Reader) error

		// RemoveImage removes from the store the name the container
		// runs its image by.
		RemoveImage(context.Context) error
	}

	// ExecuteInspecter interface defines the functions used to retrieve container
	// inspecter.
	ExecuteInspecter interface {
		Inspect(context.Context) (Inspecter, error)
		InspectRefresh(context.Context) (Inspecter, error)
	}

	// ExecuteWaiter interface defines the functions used to manage container
	// wait functions.
	ExecuteWaiter interface {
		WaitNotRunning(context.Context) error
		WaitRemoved(context.Context) error
	}

	// ExecuteLogger interface defines the functions used to get container logs.
	ExecuteLogger interface {
		Logs(context.Context, bool, int) (<-chan []byte, error)
	}

	// Executer defines interfaces for container operations. It must be
	// implemented by container executors.
	Executer interface {
		ExecuteContainer
		ExecuteImager
		ExecuteInspecter
		ExecuteWaiter
		ExecuteEncaper
		ExecuteLogger
	}

	// ExecutorBaseArgser is an optional interface executor may implement to
	// add base args to all doExecRun commands.
	ExecutorBaseArgser interface {
		ExecBaseArgs() []string
	}

	// ExecutorContainerArgser defines interfaces functions that provides
	// args for container resource operations.
	ExecutorContainerArgser interface {
		CpCmdArgs(string, string) []string
		ExecCmdArgs([]string, []string, bool) []string
		EnterCmdArgs(shell, marker string, tty bool) []string
		RemoveArgs() *args.T
		RunArgsBase(ctx context.Context) (*args.T, error)
		RunArgsImage() (*args.T, error)
		RunArgsCommand() (*args.T, error)
		RunCmdEnv() (map[string]string, error)
		StartArgs(ctx context.Context) (*args.T, error)
		StopArgs() *args.T
		PauseArgs() *args.T
		UnpauseArgs() *args.T
	}

	// ExecutePauser is an executer freezing and thawing the processes of
	// the container.
	ExecutePauser interface {
		Pause(context.Context) error
		Unpause(context.Context) error
	}

	// ExecutorInspectArgser defines interfaces functions that provides
	// args for container resource inspect operations.
	ExecutorInspectArgser interface {
		HasImageArgs() *args.T
		InspectArgs() *args.T
		InspectParser([]byte) (Inspecter, error)
	}

	// ExecutorLogArgser defines interfaces functions that provides
	// args for container resource log operations.
	ExecutorLogArgser interface {
		LogsArgs(follow bool, lines int) *args.T
	}

	// ExecutorImageArgser defines interfaces functions that provides args for
	// image operations.
	ExecutorImageArgser interface {
		PullArgs() *args.T
		RemoveImageArgs() *args.T
	}

	// ExecutorArgser defines interfaces for container executor args.
	// The ExecutorArgser interface is meant to define the required arguments
	// or methods that a container executor should have, focusing on resource
	// information. These arguments are used by executors to manage containers.
	ExecutorArgser interface {
		ExecutorContainerArgser
		ExecutorImageArgser
		ExecutorInspectArgser
		ExecutorLogArgser
		ExecuteWaiter
	}

	// Inspecter defines interfaces functions that a container inspector must
	// provide.
	Inspecter interface {
		BindSources() []string
		Config() *InspectDataConfig
		Defined() bool
		ID() string
		ImageID() string
		HostConfig() *InspectDataHostConfig
		AppArmorProfile() string
		ExitCode() int
		PID() int
		Running() bool
		SandboxKey() string
		Status() string
	}

	Logger interface {
		Log() *plog.Logger
	}
)

type (
	ExecuterGetter interface {
		Executer() Executer
	}

	ExecutorArgserGetter interface {
		ExecutorArgser() ExecutorArgser
	}
)

// defines used internal interfaces
type (
	containerNamer interface {
		ContainerName() string
	}

	containerIDer interface {
		ContainerID(ctx context.Context) string
	}

	containerInspectRefresher interface {
		ContainerInspectRefresh(context.Context) (Inspecter, error)
	}
)

const (
	imagePullPolicyAlways = "always"
	imagePullPolicyOnce   = "once"
)

var _ resource.Encaper = (*BT)(nil)

func (t *BT) Configure() error {
	// The image is an operand of the engine command lines, after their
	// options: one starting with a '-' would be read as an option.
	if strings.HasPrefix(t.Image, "-") {
		return fmt.Errorf("invalid image %q: an image does not start with a '-'", t.Image)
	}
	// A restart policy of the engine would restart the container with no
	// network filter: it is a configuration error of a container with
	// one, said before a start is tried.
	if err := t.netRestartIssue(); err != nil {
		return err
	}
	// So is an option placing the container out of the slice the filter
	// is set on.
	if err := t.netPlacementIssue(); err != nil {
		return err
	}
	l := t.T.Log().Attr("container_name", t.ContainerName())
	t.SetLoggerForTest(l)
	if !t.Detach {
		t.Remove = true
	}
	return nil
}

func (t *BT) IsAlwaysImagePullPolicy() bool {
	return t.ImagePullPolicy == imagePullPolicyAlways
}

// ContainerID returns the container inspect ID, or ""
func (t *BT) ContainerID(ctx context.Context) string {
	if t.executer == nil {
		t.Log().Tracef("can't get container id from undefined executer")
		return ""
	}
	if i, err := t.executer.Inspect(ctx); err != nil {
		return ""
	} else if i == nil {
		return ""
	} else {
		return i.ID()
	}
}

// Implement the resource.Hostnamer interface,
// used by ip resources to obtain a hostname-based DNS record
func (t *BT) GetHostname() string {
	return t.Hostname
}

// ContainerName formats a docker container name
func (t *BT) ContainerName() string {
	if t.Name != "" {
		return t.Name
	}
	return containerName("", t.Path, t.ResourceID.String())
}

// containerName returns name, or the name of the container of the resource
// rid of the object at p when name is empty: <namespace>..<name>.<rid>, the
// rid's # turned into a dot.
func containerName(name string, p naming.Path, rid string) string {
	if name != "" {
		return name
	}
	var s string
	switch p.Namespace {
	case naming.NsRoot, "":
		s = ""
	default:
		s = p.Namespace + ".."
	}
	return s + p.Name + "." + strings.ReplaceAll(rid, "#", ".")
}

func (t *BT) ContainerInspect(ctx context.Context) (Inspecter, error) {
	if t.executer == nil {
		return nil, errors.New("can't get inspect from undefined executer")
	}
	return t.executer.Inspect(ctx)
}

func (t *BT) ContainerInspectRefresh(ctx context.Context) (Inspecter, error) {
	if t.executer == nil {
		return nil, errors.New("can't get refresh inspect from undefined executer")
	}
	return t.executer.InspectRefresh(ctx)
}

func (t *BT) Enter(ctx context.Context) error {
	if t.executer == nil {
		return t.logMainAction("enter", errors.New("undefined executer"))
	}
	return t.executer.Enter(ctx)
}

func (t *BT) FormatNS(s string) (string, error) {
	switch s {
	case "", "none", "host":
		return s, nil
	}
	if !strings.HasPrefix(s, "container#") {
		// "", "none", "container:..."
		return s, nil
	}

	rid, err := resourceid.Parse(s)
	if err != nil {
		return "", fmt.Errorf("invalid value %s (must be none, host or container#<n>)", s)
	}
	r := t.GetObjectDriver().ResourceByID(rid.String())
	if r == nil {
		return "", fmt.Errorf("resource %s not found", s)
	}
	if i, ok := r.(containerNamer); ok {
		name := i.ContainerName()
		return "container:" + name, nil
	}
	return "", fmt.Errorf("resource %s has no ns", s)
}

// GenEnv returns the list of environment variables from the resource/object and
// its ConfigsEnv: []string{"PUBLICVAR1=Value", ...}
// secret var names from its SecretsEnv are added to the list: "SECRETVAR1", "SECRETVAR2",...
// values for secrets are added to the returned envM: {"SECRETVAR1":"SECRETVALUE1", ...}
// It may be used by executorArgser to prepare run args and run command environment.
func (t *BT) GenEnv(ctx context.Context) (envL []string, envM map[string]string, err error) {
	envM = make(map[string]string)
	envL = []string{
		"OPENSVC_RID=" + t.RID(),
		"OPENSVC_NAME=" + t.Path.String(),
		"OPENSVC_KIND=" + t.Path.Kind.String(),
		"OPENSVC_ID=" + t.ObjectID.String(),
		"OPENSVC_NAMESPACE=" + t.Path.Namespace,
	}
	ignoreCallback := func(err error) {
		t.Log().Infof("ignore env %s", err)
	}
	if len(t.Env) > 0 {
		// The secrets are passed by name, their values out of the
		// command line of the engine.
		l, secrets, err := datarecv.Environment(t.Env, t.Path.Namespace, func(err error) error {
			ignoreCallback(err)
			return nil
		})
		if err != nil {
			return nil, nil, err
		}
		for _, s := range l {
			name, value, _ := strings.Cut(s, "=")
			if secrets[name] {
				envM[name] = value
				envL = append(envL, name)
			} else {
				envL = append(envL, s)
			}
		}
	}
	if tempEnv, err := envprovider.From(t.ConfigsEnv, t.Path.Namespace, "cfg", envprovider.IgnoreExpected(ignoreCallback)); err != nil {
		return nil, nil, err
	} else {
		envL = append(envL, tempEnv...)
	}
	if tempEnv, err := envprovider.From(t.SecretsEnv, t.Path.Namespace, "sec", envprovider.IgnoreExpected(ignoreCallback)); err != nil {
		return nil, nil, err
	} else {
		for _, s := range tempEnv {
			kv := strings.SplitN(s, "=", 2)
			if len(kv) != 2 {
				return nil, nil, fmt.Errorf("can't prepare env from secrets")
			}
			envM[kv[0]] = kv[1]
			envL = append(envL, kv[0])
		}
	}

	// add environment variables from the "task run" commandline (--env)
	envL = append(envL, actioncontext.Env(ctx)...)

	return envL, envM, nil
}

// Label implements Label from resource.Driver interface,
// it returns a formatted short description of the Resource
func (t *BT) Label(_ context.Context) string {
	return t.Image
}

func (t *BT) Labels() map[string]string {
	data := make(map[string]string)
	data["com.opensvc.id"] = t.containerLabelID()
	data["com.opensvc.path"] = t.Path.String()
	data["com.opensvc.namespace"] = t.Path.Namespace
	data["com.opensvc.kind"] = t.Path.Kind.String()
	data["com.opensvc.name"] = t.Path.Name
	data["com.opensvc.rid"] = t.ResourceID.String()
	return data
}

func (t *BT) LinkNames() []string {
	return []string{t.RID()}
}

func (t *BT) Mounts(ctx context.Context) ([]BindMount, error) {
	mounts := make([]BindMount, 0)
	for i, s := range t.VolumeMounts {
		if isTmpfsMount(s) {
			continue
		}
		source, target, opt, err := parseVolumeMount(s)
		if err != nil {
			return mounts, err
		}
		if !strings.HasPrefix(source, "/") {
			// A volume source is mounted through its staging mount, which
			// the start made: see stageVolumeMounts.
			target, err := volumeTarget(t, source)
			if err != nil {
				return mounts, err
			}
			if newOpt, err := mangleVolMountOptions(opt, target.Vol); err != nil {
				return mounts, fmt.Errorf("can't prepare volume options for volume mount '%s': %w", s, err)
			} else {
				opt = newOpt
			}
			source = t.stagingPath(i)
		}
		mounts = append(mounts, BindMount{Source: source, Target: target, Option: opt})
	}
	return mounts, nil
}

// mountsStaged reports whether an existing container mounts every volume
// source of its volume_mounts through its staging mount.
func (t *BT) mountsStaged(inspect Inspecter) bool {
	sources := inspect.BindSources()
	for i, s := range t.VolumeMounts {
		if isTmpfsMount(s) {
			continue
		}
		source, _, _, err := parseVolumeMount(s)
		if err != nil || strings.HasPrefix(source, "/") {
			continue
		}
		if !slices.Contains(sources, t.stagingPath(i)) {
			return false
		}
	}
	return true
}

// warnMountsByPath says, in the status, that the container mounts its volume
// sources by their path in the volume, as an agent without staging mounts
// made it: a link planted in the volume leads the engine out of it when it
// mounts them again.
func (t *BT) warnMountsByPath(inspect Inspecter) {
	var fix string
	if t.Remove {
		fix = "restart it to mount them through staging mounts"
	} else {
		fix = fmt.Sprintf("the container is kept, and will not start again: unprovision it with 'om %s instance unprovision --rid %s', which loses what it wrote outside its volumes, and start it again", t.Path, t.RID())
	}
	state := "stopped"
	if inspect.Running() {
		state = "running"
	}
	t.StatusLog().Warn("the %s container mounts its volume sources by their path in the volume, where a link planted in the volume leads the engine out of it: %s", state, fix)
}

// unstageAfterStop removes the staging mounts of a container that no longer
// runs. A container still running keeps them, for an engine restarting it.
func (t *BT) unstageAfterStop(ctx context.Context) {
	if inspect, err := t.executer.InspectRefresh(ctx); err == nil && inspect != nil && inspect.Running() {
		return
	}
	if err := t.unstageVolumeMounts(); err != nil {
		t.Log().Warnf("remove the staging mounts: %s", err)
	}
}

// netnsResource returns the resource whose network namespace the container
// joins: the container its netns keyword names, else the container itself.
func (t *BT) netnsResource() string {
	if id, err := resourceid.Parse(t.NetNS); err == nil && id.DriverGroup() == driver.GroupContainer {
		return t.NetNS
	}
	return t.RID()
}

// networkNameservers returns the nameservers of the networks the addresses
// of the network namespace of the container are on, none when they name none.
func (t *BT) networkNameservers() []string {
	o, ok := t.GetObject().(interface{ Resources() resource.Drivers })
	if !ok {
		return nil
	}
	addrs := make([]rescontainer.NetNSAddresser, 0)
	for _, r := range o.Resources() {
		if a, ok := r.(rescontainer.NetNSAddresser); ok {
			addrs = append(addrs, a)
		}
	}
	return rescontainer.NetworkNameservers(t.netnsResource(), addrs)
}

// tmpfsSource is the source of a volume_mounts entry asking a memory
// filesystem of the container's own, which the engine mounts: nothing of the
// node, nor of a volume, is mounted.
const tmpfsSource = "tmpfs"

// isTmpfsMount says whether the volume_mounts entry asks a memory filesystem,
// as tmpfs:/var/lib/opensvc:size=16m.
func isTmpfsMount(s string) bool {
	return strings.HasPrefix(s, tmpfsSource+":")
}

// tmpfsMountArg returns the value of the --tmpfs option of the engine a
// tmpfs volume_mounts entry asks: the target, and the tmpfs options if any.
func tmpfsMountArg(s string) (string, error) {
	l := strings.Split(strings.TrimPrefix(s, tmpfsSource+":"), ":")
	target := l[0]
	switch {
	case len(l) > 2:
		return "", fmt.Errorf("invalid volume_mounts entry: %s: tmpfs:<target>[:<options>]", s)
	case !strings.HasPrefix(target, "/"):
		return "", fmt.Errorf("invalid volume_mounts entry: %s: the target of a tmpfs is an absolute path", s)
	case len(l) == 2 && l[1] != "":
		return target + ":" + l[1], nil
	default:
		return target, nil
	}
}

// parseVolumeMount splits a volume_mounts entry into its source, its target
// and its options.
//
// A source in a resource of the object, as volume#1:/etc/nginx, holds a ':'
// of its own, and spans the first two fields.
func parseVolumeMount(s string) (source, target, opt string, err error) {
	l := strings.Split(s, ":")
	if len(l) > 1 && vpath.IsResourceRef(l[0]) {
		l = append([]string{l[0] + ":" + l[1]}, l[2:]...)
	}
	switch len(l) {
	case 2:
		source, target, opt = l[0], l[1], "rw"
	case 3:
		source, target, opt = l[0], l[1], l[2]
	default:
		return "", "", "", fmt.Errorf("invalid volumes_mount entry: %s: 1-2 column-characters allowed", s)
	}
	if len(source) == 0 {
		return "", "", "", fmt.Errorf("invalid volumes_mount entry: %s: empty source", s)
	}
	if len(target) == 0 {
		return "", "", "", fmt.Errorf("invalid volumes_mount entry: %s: empty target", s)
	}
	return source, target, opt, nil
}

// volumeTarget is what a volume source names: the path of the node, under
// the mount point of the vol or of the resource of the object it names, and
// that vol.
func volumeTarget(t *BT, source string) (vpath.Target, error) {
	return vpath.Resolve(context.Background(), source, t.Path.Namespace, vpath.ResolverOf(t.GetObject()))
}

// NeedPreStartRemove return true when container has Remove or not Detach.
// During Start existing container (with Remove true or Detach false) must be removed,
func (t *BT) NeedPreStartRemove() bool {
	return t.Remove || !t.Detach
}

// NetNSPath returns the container inspect SandboxKey, else the network
// namespace of the container process, else "".
//
// A container not running has no namespace: an engine may still report the
// SandboxKey of its last run, as docker 26 does, whose namespace is gone,
// and the ip resources in it would fail to stop on it, as they would fail a
// purge.
//
// An engine may report no SandboxKey for a container it gave no network,
// as podman 1.6 does for --net none: the namespace is then the one of the
// running process, unless it is the one of the node, as for --net host,
// which no address is plugged in.
func (t *BT) NetNSPath(ctx context.Context) (string, error) {
	if t.executer == nil {
		return "", fmt.Errorf("NetNSPath: undefined executer")
	}
	if i, err := t.executer.Inspect(ctx); err != nil {
		return "", nil
	} else if i == nil {
		return "", nil
	} else if !i.Running() || i.PID() <= 0 {
		return "", nil
	} else if s := i.SandboxKey(); s != "" {
		return s, nil
	} else if pid := i.PID(); pid > 0 {
		return privateNetNSPathOf(pid), nil
	} else {
		return "", nil
	}
}

// privateNetNSPathOf returns the path of the network namespace of pid, or ""
// when it is the one of the node, or can not be told apart from it.
func privateNetNSPathOf(pid int) string {
	p := fmt.Sprintf("/proc/%d/ns/net", pid)
	ns, err := os.Readlink(p)
	if err != nil {
		return ""
	}
	if nodeNS, err := os.Readlink("/proc/self/ns/net"); err != nil || ns == nodeNS {
		return ""
	}
	return p
}

// PID returns the container inspect PID or 0
func (t *BT) PID(ctx context.Context) int {
	if t.executer == nil {
		t.Log().Tracef("PID called with undefined executer")
		return 0
	}
	if i, err := t.executer.Inspect(ctx); err != nil {
		t.Log().Tracef("PID inspect: %s", err)
		return 0
	} else if i == nil {
		return 0
	} else {
		return i.PID()
	}
}

func (t *BT) Provision(_ context.Context) error {
	return nil
}

var _ resource.ProvisionStarter = (*BT)(nil)

// ProvisionStart starts the container at the end of its provision on the
// placement leader only: see rescontainer.ProvisionStarts.
func (t *BT) ProvisionStart(ctx context.Context) error {
	if !rescontainer.ProvisionStarts(ctx, t.IsStandby()) {
		t.Log().Tracef("skip the start of the provision off the placement leader")
		return nil
	}
	return t.Start(ctx)
}

func (t *BT) Provisioned(ctx context.Context) (provisioned.T, error) {
	return provisioned.NotApplicable, nil
}

// Signal implements object.Signaler
func (t *BT) Signal(ctx context.Context, sig syscall.Signal) error {
	name := t.ContainerName()
	if t.executer == nil {
		return fmt.Errorf("signal: undefined executer")
	}
	inspect, err := t.executer.InspectRefresh(ctx)
	if err != nil {
		t.Log().Errorf("signal: inspect refresh container %s: %s", name, err)
		return err
	} else if inspect == nil {
		t.Log().Infof("skip signal: container %s not found", name)
		return nil
	}
	if !inspect.Running() {
		t.Log().Infof("skip signal: container %s not running", name)
		return nil
	}
	pid := inspect.PID()
	if pid == 0 {
		t.Log().Infof("skip signal: can't detect container %s pid", name)
	}
	t.Log().Infof("send %s signal to container %s (pid %d)", unix.SignalName(sig), name, pid)
	return syscall.Kill(pid, sig)
}

func (t *BT) Start(ctx context.Context) error {
	name := t.ContainerName()
	log := t.Log()

	if deadline, ok := ctx.Deadline(); ok {
		log.Debugf("Start deadline in %s", deadline.Sub(time.Now()))
	}

	logError := func(err error) error {
		return t.logMainAction("start", err)
	}

	if t.executer == nil {
		return t.logMainAction("start", errors.New("undefined executer"))
	}

	// The filter is set on the slice the engine places the container in
	// before it is started: no process of the container runs unfiltered.
	// A container already running has the filter of its slice set to
	// what the rules resolve to now.
	filtered, err := t.netApply(ctx)
	if err != nil {
		return logError(err)
	}

	callAndRegisterRollbackOnSuccess := func(ctx context.Context, f func(context.Context) error) error {
		if err := t.stageVolumeMounts(); err != nil {
			return logError(err)
		}
		if err := f(ctx); err != nil {
			// The staging mounts are kept: a start that timed out may
			// still be carried out by the engine, which would then mount
			// an empty directory in place of the volume source. The next
			// start or stop removes them.
			return logError(err)
		} else if filtered && t.Detach {
			// A container that returned, as the one of a task, has no
			// process left to ask the kernel about: the engine was asked
			// how it places its containers before it ran.
			if err := t.netVerify(ctx); err != nil {
				if serr := t.Stop(ctx); serr != nil {
					log.Warnf("stop the container started unfiltered: %s", serr)
				}
				return logError(err)
			}
		}
		if t.Detach {
			// rollback needed only for detached containers, not for init containers that exit after start.
			actionrollback.Register(ctx, func(ctx context.Context) error {
				return t.Stop(ctx)
			})
		}
		return nil
	}

	inspect, err := t.executer.Inspect(ctx)
	if err != nil {
		return t.logMainAction("start", fmt.Errorf("inspect: %s", err))
	} else if inspect == nil || !inspect.Defined() {
		return callAndRegisterRollbackOnSuccess(ctx, t.pullAndRun)
	} else if inspect.Running() {
		log.Infof("container start %s: already started", name)
		if filtered {
			// Started before it had rules, or by an engine placing it
			// in no unit: said, and left running.
			if err := t.netVerify(ctx); err != nil {
				log.Warnf("%s: the container runs unfiltered until it is restarted", err)
			}
		}
		return nil
	} else {
		// it is defined
		inspectStatus := inspect.Status()
		log.Tracef("container start %s: defined with inspectStatus %s", name, inspectStatus)
		if t.NeedPreStartRemove() {
			log.Infof("container start %s: remove leftover container", name)
			if err := t.executer.Remove(ctx); err != nil {
				return logError(err)
			}
			return callAndRegisterRollbackOnSuccess(ctx, t.pullAndRun)
		} else if !t.mountsStaged(inspect) {
			// A container an agent without staging mounts made mounts its
			// volume sources by their path in the volume, which the engine
			// would walk again, following the links planted there since.
			// Removing it loses what it wrote in its own filesystem, which
			// is the operator's to decide.
			return logError(fmt.Errorf("the kept container %s mounts its volume sources by their path in the volume, where a link planted in the volume leads the engine out of it: remove it with 'om %s instance unprovision --rid %s', which loses what it wrote outside its volumes, and start again", name, t.Path, t.RID()))
		} else if inspectStatus == "initialized" {
			log.Infof("container inspectStatus %s, try fix with stop first", inspectStatus)
			if err := t.executer.Stop(ctx); err != nil {
				return err
			}
			return callAndRegisterRollbackOnSuccess(ctx, t.findAndStart)
		} else {
			log.Infof("container inspectStatus %s", inspectStatus)
			return callAndRegisterRollbackOnSuccess(ctx, t.findAndStart)
		}
	}
}

func (t *BT) RemoveContainer(ctx context.Context) error {
	if t.executer == nil {
		return t.logMainAction("remove", errors.New("undefined executer"))
	}
	return t.executer.Remove(ctx)
}

func (t *BT) Stop(ctx context.Context) error {
	name := t.ContainerName()
	log := t.Log()

	if deadline, ok := ctx.Deadline(); ok {
		log.Debugf("Stop deadline in %s", deadline.Sub(time.Now()))
	}
	logError := func(err error) error {
		return t.logMainAction(fmt.Sprintf("container stop %s:", t.RID()), err)
	}

	if t.executer == nil {
		return t.logMainAction("stop", errors.New("undefined executer"))
	}

	inspect, err := t.executer.InspectRefresh(ctx)
	if err != nil {
		return t.logMainAction("stop", fmt.Errorf("can't refresh inspect: %s", err))
	}
	// The staging mounts go with the container. A container an agent
	// without staging mounts started has none, and is stopped all the same.
	defer t.unstageAfterStop(ctx)
	// The filter goes with the container too, and is kept while its slice
	// holds one, as a container that did not stop.
	defer t.netClear()
	if inspect == nil {
		log.Infof("already stopped")
		return nil
	}

	if inspect.Running() {
		defer func() {
			_, _ = t.executer.InspectRefresh(ctx)
		}()
		if err := t.executer.Stop(ctx); err != nil {
			t.Log().Errorf("stop: %s", err)
			return err
		}
		log.Tracef("container stopped")
	}

	if t.Remove {
		if hostConfig := inspect.HostConfig(); hostConfig != nil && !hostConfig.AutoRemove {
			t.Log().Tracef("remove container %s", name)
			if err := t.executer.Remove(ctx); err != nil {
				return logError(fmt.Errorf("can't remove container %s", name))
			}
		}
		t.Log().Tracef("wait removed condition")
		if err := t.executer.WaitRemoved(ctx); err != nil {
			t.Log().Warnf("wait removed: %s", err)
			return err
		} else {
			t.Log().Tracef("removed")
			return nil
		}
	} else {
		t.Log().Tracef("wait not running condition")
		if err := t.executer.WaitNotRunning(ctx); err != nil {
			t.Log().Warnf("wait not running: %s", err)
			return err
		}
		t.Log().Tracef("wait not running: done")
	}
	return nil
}

func (t *BT) StatusInfo(ctx context.Context) map[string]any {
	m := make(map[string]any)
	m["name"] = t.ContainerName()

	inspect, err := t.ContainerInspect(ctx)
	if err == nil && inspect != nil {
		m["id"] = inspect.ID()
		m["image_id"] = inspect.ImageID()
		m["pid"] = inspect.PID()
	}
	return m
}

func (t *BT) Status(ctx context.Context) status.T {
	s := t.status(ctx)
	if s == status.Down {
		t.netDownStatus()
	}
	return s
}

func (t *BT) status(ctx context.Context) status.T {
	if !t.Detach {
		t.Log().Tracef("status n/a on not detach")
		return status.NotApplicable
	}

	t.Log().Tracef("Status.enter")
	defer t.Log().Tracef("Status.return")
	if t.executer == nil {
		t.Log().Tracef("status n/a on undefined executer")
		return status.NotApplicable
	}
	inspect, err := t.executer.Inspect(ctx)
	if err != nil {
		t.Log().Tracef("status down on inspect: %s", err)
		return status.Down
	} else if inspect == nil {
		t.Log().Tracef("status down on inspect nil")
		t.warnPrefetchFailed(ctx)
		return status.Down
	}
	if inspectConfig := inspect.Config(); inspectConfig != nil {
		if t.Hostname != "" && inspectConfig.Hostname != t.Hostname {
			t.warnAttrDiff("hostname", inspectConfig.Hostname, t.Hostname)
		}
		if inspectConfig.OpenStdin != t.Interactive {
			t.warnAttrDiff("interactive", fmt.Sprint(inspectConfig.OpenStdin), fmt.Sprint(t.Interactive))
		}
		if len(t.Entrypoint) > 0 && !stringslice.Equal(inspectConfig.Entrypoint, t.Entrypoint) {
			t.warnAttrDiff("entrypoint", shellquote.Join(inspectConfig.Entrypoint...), shellquote.Join(t.Entrypoint...))
		}
		if inspectConfig.Tty != t.TTY {
			t.warnAttrDiff("tty", fmt.Sprint(inspectConfig.Tty), fmt.Sprint(t.TTY))
		}
	}
	if !t.mountsStaged(inspect) {
		t.warnMountsByPath(inspect)
	}
	if inspectHostConfig := inspect.HostConfig(); inspectHostConfig != nil {
		if inspectHostConfig.Privileged != t.Privileged {
			t.warnAttrDiff("privileged", fmt.Sprint(inspectHostConfig.Privileged), fmt.Sprint(t.Privileged))
		}
		// The engine reports no profile on a host without apparmor.
		if profile := inspect.AppArmorProfile(); t.AppArmorProfile != "" && profile != "" && profile != t.AppArmorProfile {
			t.warnAttrDiff("apparmor_profile", profile, t.AppArmorProfile)
		}
		if t.ReadOnly != "" && fmt.Sprint(inspectHostConfig.ReadonlyRootfs) != t.ReadOnly {
			t.warnAttrDiff("read_only", fmt.Sprint(inspectHostConfig.ReadonlyRootfs), t.ReadOnly)
		}
		t.statusInspectNS(ctx, "netns", inspectHostConfig.NetworkMode, t.NetNS)
		t.statusInspectNS(ctx, "pidns", inspectHostConfig.PidMode, t.PIDNS)
		t.statusInspectNS(ctx, "ipcns", inspectHostConfig.IpcMode, t.IPCNS)
		t.statusInspectNS(ctx, "utsns", inspectHostConfig.UTSMode, t.UTSNS)
	}

	if _, imageID, err := t.executer.HasImage(ctx); err == nil {
		containerImageID := inspect.ImageID()
		if containerImageID != imageID {
			t.warnAttrDiff("image "+t.Image, containerImageID, imageID)
		}
	}

	if !inspect.Running() {
		if t.NeedPreStartRemove() {
			// A start removes this leftover, then pulls as with no
			// container. A kept one is started from what the engine
			// holds, with no pull.
			t.warnPrefetchFailed(ctx)
		}
		return status.Down
	}
	t.netStatus()
	return status.Up
}

func (t *BT) Unprovision(_ context.Context) error {
	return nil
}

// UnprovisionStop implements resource.UnprovisionStoper: an unprovision
// stops the container, and removes it when it is kept after a stop.
//
// A container is made again by the next start, from the configuration, so a
// kept one holds nothing an unprovision has to keep but what the container
// wrote outside its volumes, which unprovisioning is the asking to lose. A
// resource whose unprovision is disabled keeps it.
func (t *BT) UnprovisionStop(ctx context.Context, _ bool) error {
	if err := t.Stop(ctx); err != nil {
		return err
	}
	if t.IsUnprovisionDisabled() || t.executer == nil {
		return nil
	}
	inspect, err := t.executer.InspectRefresh(ctx)
	if err != nil {
		return fmt.Errorf("inspect: %w", err)
	}
	if inspect == nil || !inspect.Defined() {
		return nil
	}
	t.Log().Infof("remove the kept container %s", t.ContainerName())
	if err := t.executer.Remove(ctx); err != nil {
		return err
	}
	return t.unstageVolumeMounts()
}

func (t *BT) WithExecuter(c Executer) *BT {
	t.executer = c
	return t
}

// Executer implements ExecuterGetter for external tests
func (t *BT) Executer() Executer {
	return t.executer
}

// LabeledContainerNames returns the names of the containers labeled as the
// ones of the resource, running or not: the containers of the runs of a task
// running several at once, each named after its run.
func (t *BT) LabeledContainerNames(ctx context.Context) ([]string, error) {
	l, ok := t.executer.(interface {
		NamesByLabel(context.Context, string) ([]string, error)
	})
	if !ok {
		return nil, fmt.Errorf("the executer lists no containers")
	}
	return l.NamesByLabel(ctx, "com.opensvc.id="+t.containerLabelID())
}

// RunningLabeledContainerNames returns the names of the containers labeled
// as the ones of the resource that are running.
func (t *BT) RunningLabeledContainerNames(ctx context.Context) ([]string, error) {
	l, ok := t.executer.(interface {
		RunningNamesByLabel(context.Context, string) ([]string, error)
	})
	if !ok {
		return nil, fmt.Errorf("the executer lists no containers")
	}
	return l.RunningNamesByLabel(ctx, "com.opensvc.id="+t.containerLabelID())
}

// ContainerNameOf returns name, or the name the container of the resource rid
// of the object at p has when name is empty.
func ContainerNameOf(name string, p naming.Path, rid string) string {
	return containerName(name, p, rid)
}

func (t *BT) containerLabelID() string {
	return fmt.Sprintf("%s.%s", t.ObjectID, t.ResourceID.String())
}

func (t *BT) findAndStart(ctx context.Context) error {
	var id string
	log := t.Log()
	name := t.ContainerName()
	if t.executer == nil {
		return fmt.Errorf("findAndStart: undefined executer")
	}
	if i, err := t.executer.Inspect(ctx); err != nil {
		id = ""
	} else {
		id = i.ID()
	}
	errs := make(chan error, 1)
	parent := ctx
	go func() {
		if t.StartTimeout != nil && *t.StartTimeout > 0 {
			log.Infof("container start %s (%s) with timeout %s", name, id, t.StartTimeout)
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, *t.StartTimeout)
			defer cancel()
			if deadline, ok := ctx.Deadline(); ok {
				log.Debugf("findAndStart deadline in %s", deadline.Sub(time.Now()))
			}
		} else {
			log.Infof("container start %s (%s) without timeout", name, id)
		}

		inspectRefresh := func() {
			_, err := t.executer.InspectRefresh(context.Background())
			if err != nil {
				log.Warnf("findAndStart InspectRefresh: %s", err)
			}
		}

		if err := t.executer.Start(ctx); err != nil {
			if timedOutOn(parent, err) && t.StartTimeout != nil && *t.StartTimeout > 0 {
				err = fmt.Errorf("the container did not start within start_timeout (%s): %w", *t.StartTimeout, err)
			}
			errs <- err
			defer inspectRefresh()
			return
		}
		log.Tracef("started")
		if t.Detach {
			// t.executer.Wait(ctx, WaitConditionRunning) return err not found
			// use check running instead
			log.Infof("check running")
			inspect, err := t.executer.InspectRefresh(context.Background())
			if err != nil {
				err = fmt.Errorf("check running: can't inspect: %s", err)
			} else if inspect == nil {
				err = fmt.Errorf("check running: inspect is nil")
			} else if inspect.Running() {
				log.Tracef("check running: ok")
			} else {
				err = fmt.Errorf("check running: false")
			}
			if err != nil {
				log.Warnf("%s", err)
			}
			errs <- err
			return
		}
		defer inspectRefresh()
		log.Infof("wait not running")
		if err := t.executer.WaitNotRunning(ctx); err != nil {
			log.Tracef("wait not running: %s", err)
			errs <- nil
			return
		} else {
			log.Tracef("wait not running: done")
			errs <- nil
			return
		}
	}()

	var timerC <-chan time.Time
	if t.StartTimeout != nil && *t.StartTimeout > 0 {
		timerC = time.After(*t.StartTimeout)
	} else {
		timerC = make(<-chan time.Time)
	}
	select {
	case err := <-errs:
		if err != nil {
			err = fmt.Errorf("container start %s (%s): %s", name, id, err)
			log.Errorf("%s", err)
			return err
		}
		return nil
	case <-timerC:
		err := fmt.Errorf("container start %s (%s): did not finish within start_timeout (%s)", name, id, *t.StartTimeout)
		log.Errorf("%s", err)
		return err
	}
}

// timedOutOn says whether an operation was ended by the deadline set on it
// here, rather than by one its caller set earlier.
//
// A deadline reads as "context deadline exceeded" wherever it surfaces, which
// names neither the keyword that set it nor what it was set to, and leaves
// the reader to guess: a container slow to start reads as an image slow to
// pull, and the wrong keyword gets raised. Naming the wrong one is the same
// mistake, so the deadline of the caller is compared: an action bounded by a
// timeout of its own ends the command too, and it is not this keyword that
// did it.
func timedOutOn(parent context.Context, err error) bool {
	if !errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	deadline, ok := parent.Deadline()
	if !ok {
		// Nothing the caller set can have ended it.
		return true
	}
	return deadline.After(time.Now())
}

func (t *BT) logMainAction(s string, err error) error {
	if err != nil {
		// The cause is kept: the run of a task tells a start that timed
		// out from one that failed by it, to stop the container.
		err = fmt.Errorf("%s: %w", s, err)
		t.Log().Errorf("%s", err)
		return err
	}
	return nil
}

func (t *BT) pull(ctx context.Context) error {
	if t.executer == nil {
		return fmt.Errorf("pull: undefined executer")
	}
	parent := ctx
	if t.PullTimeout != nil && *t.PullTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, *t.PullTimeout)
		defer cancel()
		if deadline, ok := ctx.Deadline(); ok {
			t.Log().Debugf("pull deadline in %s", deadline.Sub(time.Now()))
		}
	}
	if err := t.checkImageEndpoint(); err != nil {
		return fmt.Errorf("can't pull image %s: %w", t.Image, err)
	}
	auth, err := t.registryAuth()
	if err != nil {
		return fmt.Errorf("can't pull image %s: %w", t.Image, err)
	}
	if err := t.executer.Pull(ctx, auth); err != nil {
		if timedOutOn(parent, err) && t.PullTimeout != nil && *t.PullTimeout > 0 {
			return fmt.Errorf("image %s was not pulled within pull_timeout (%s): %w", t.Image, *t.PullTimeout, err)
		}
		return fmt.Errorf("can't pull image %s: %s", t.Image, err)
	}
	return t.recordImagePulled(ctx)
}

// recordImagePulled records the credentials of the resource as granted the
// image its pull brought: the registry accepted them.
//
// An image with no grant is every resource's: one pulled with the
// credentials of a resource, whose grant is not recorded, is removed, and
// the pull fails. One pulled with the credentials of the node is every
// resource's anyway, and a grant left to it is a warning: the resources of
// other credentials pull it again before they use it.
func (t *BT) recordImagePulled(ctx context.Context) error {
	if t.imageEngine == "" {
		return nil
	}
	key := t.pullKey()
	_, id, err := t.executer.HasImage(ctx)
	if err == nil && id == "" {
		err = fmt.Errorf("the store tells no id of the image")
	}
	if err == nil {
		err = resource.RecordImagePulled(key, id)
	}
	switch {
	case err == nil:
		return nil
	case key.Creds == "":
		t.Log().Warnf("image %s pulled with the credentials of the node, and a former grant of it not removed: %s", t.Image, err)
		return nil
	}
	if rmErr := t.executer.RemoveImage(ctx); rmErr != nil {
		return fmt.Errorf("image %s pulled, its grant to %s not recorded (%s), and its removal failed: %w", t.Image, key.Creds, err, rmErr)
	}
	return fmt.Errorf("image %s pulled, and removed: its grant to %s not recorded: %w", t.Image, key.Creds, err)
}

// imageAllowed says whether the resource may run the image the store holds,
// of the id given, as it is: the image is granted to no credentials in
// particular, or to the ones of the resource. Another resource pulls it with
// its own first, and the registry decides.
func (t *BT) imageAllowed(id string) bool {
	if t.imageEngine == "" {
		return true
	}
	return resource.ImageAllowed(t.pullKey(), id)
}

func (t *BT) pullAndRun(ctx context.Context) error {
	log := t.Log()
	if t.executer == nil {
		return fmt.Errorf("pullAndRun: undefined executer")
	}
	var pulled bool
	if t.IsAlwaysImagePullPolicy() {
		log.Tracef("container start: with image policy: always")
		if err := t.pull(ctx); err != nil {
			return err
		}
		pulled = true
	} else if hasImage, id, err := t.executer.HasImage(ctx); err != nil {
		return fmt.Errorf("unable to detect if image %s exists locally: %s", t.Image, err)
	} else if !hasImage || !t.imageAllowed(id) {
		if hasImage {
			log.Infof("image %s is granted to other credentials on this node: pull it with the ones of the resource", t.Image)
		}
		if err := t.pull(ctx); err != nil {
			return err
		}
		pulled = true
	}
	refreshCtx := ctx
	parent := ctx

	if t.StartTimeout != nil && *t.StartTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, *t.StartTimeout)
		if deadline, ok := ctx.Deadline(); ok {
			log.Debugf("executer.Run deadline in %s", deadline.Sub(time.Now()))
		}
		defer cancel()
	}

	defer func() {
		_, _ = t.executer.InspectRefresh(refreshCtx)
	}()

	err := t.executer.Run(ctx)
	if timedOutOn(parent, err) && t.StartTimeout != nil && *t.StartTimeout > 0 {
		// Saying where the pull stands is what stops a start that took too
		// long from being read as a pull that took too long. They are two
		// windows, and the pull has its own.
		if pulled {
			return fmt.Errorf("the container did not start within start_timeout (%s), which the pull of %s ran before, under pull_timeout: %w", *t.StartTimeout, t.Image, err)
		}
		return fmt.Errorf("the container did not start within start_timeout (%s), with %s already local, so nothing was pulled in that time: %w", *t.StartTimeout, t.Image, err)
	}
	return err
}

func (t *BT) statusInspectNS(ctx context.Context, attr, current, target string) {
	switch target {
	case "":
		return
	case "none", "host":
		if current != target {
			t.warnAttrDiff(attr, current, target)
		}
		return
	}
	rid, err := resourceid.Parse(target)
	if err != nil {
		t.StatusLog().Warn("%s: invalid value %s (must be none, host or container#<n>)", attr, target)
		return
	}

	if t.xContainer == nil {
		t.xContainer = make(map[string]containerNamer)
	}

	tgt, ok := t.xContainer[rid.String()]
	if !ok {
		if r := t.GetObjectDriver().ResourceByID(rid.String()); r == nil {
			t.StatusLog().Warn("%s: %s resource not found", attr, target)
			return
		} else if tgt, ok = r.(containerNamer); !ok {
			t.StatusLog().Warn("%s resource %s is not a container namer", attr, target)
			return
		} else {
			if r, ok := r.(containerInspectRefresher); ok {
				if _, err := r.ContainerInspectRefresh(ctx); err != nil {
					t.StatusLog().Warn("%s resource %s inspect error", attr, target)
				}
			}
			t.xContainer[rid.String()] = tgt
		}
	}

	var tgtName, tgtID string
	if tgt == nil {
		t.StatusLog().Warn("%s: %s resource not found", attr, target)
		return
	} else {
		tgtName = "container:" + tgt.ContainerName()
		if i, ok := tgt.(containerIDer); ok {
			tgtID = "container:" + i.ContainerID(ctx)
		}
	}

	switch {
	case tgtName == current:
		t.Log().Tracef("valid %s cross-resource reference to %s: %s", attr, tgtName, current)
	case tgtID == current:
		t.Log().Tracef("valid %s cross-resource reference to %s: %s", attr, tgtID, current)
	default:
		t.Log().Tracef("invalid %s cross-resource reference to %s: found %s instead of %s or %s",
			attr, target, current, tgtName, tgtID)
		t.warnAttrDiff(attr, current, tgtName)
	}
}

func (t *BT) warnAttrDiff(attr, current, target string) {
	t.StatusLog().Warn("%s is %s, should be %s", attr, current, target)
}

// mangleVolMountOptions mangles volume initialOptions to return options
// with "rw" or "ro" option.
//
//		  if volume access is read only or initial options contains "ro"
//	   then options will contain "ro"
//	   else options will contain "rw" if volume access is read only or initial options contains "ro":
func mangleVolMountOptions(initialOptions string, vol object.Vol) (string, error) {
	opts := strings.Split(initialOptions, ",")

	// wantsRo rule: opts contains "ro" or volume access is read only
	wantsRo := slices.Contains(opts, "ro")

	if !wantsRo && vol != nil {
		if volAccess, err := vol.Access(); err != nil {
			return "", err
		} else {
			wantsRo = volAccess.IsReadOnly()
		}
	}

	var newOpts []string
	if wantsRo {
		newOpts = append(newOpts, "ro")
	} else {
		newOpts = append(newOpts, "rw")
	}
	for _, o := range opts {
		switch o {
		case "ro", "rw":
		case "": // from strings.Split when initial opt is ""
		default:
			newOpts = append(newOpts, o)
		}
	}

	return strings.Join(newOpts, ","), nil
}

func (t *BT) EncapCmd(ctx context.Context, args []string, env []string, stdin io.Reader) (resource.Commander, error) {
	return t.executer.EncapCmd(ctx, args, env, stdin)
}

func (t *BT) EncapCp(ctx context.Context, src, dst string) error {
	return t.executer.EncapCp(ctx, src, dst)
}

// LogsSince calls onStdout and onStderr with the lines the container wrote
// on its stdout and on its stderr since since.
func (t *BT) LogsSince(ctx context.Context, since time.Time, onStdout, onStderr func(string)) error {
	i, ok := t.executer.(interface {
		LogsSince(context.Context, time.Time, func(string), func(string)) error
	})
	if !ok {
		return fmt.Errorf("the executer of %s reads no logs", t.RID())
	}
	return i.LogsSince(ctx, since, onStdout, onStderr)
}

func (t *BT) ContainerLogs(ctx context.Context, follow bool, lines int) (<-chan []byte, error) {
	if t.executer == nil {
		return nil, fmt.Errorf("container logs: undefined executer")
	}
	return t.executer.Logs(ctx, follow, lines)
}

func (t *BT) GetOsvcRootPath() string {
	if t.OsvcRootPath != "" {
		return filepath.Join(t.OsvcRootPath, "bin", "om")
	}
	return filepath.Join(rawconfig.Paths.Bin, "om")
}
