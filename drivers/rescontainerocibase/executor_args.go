package rescontainerocibase

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/opensvc/om3/v3/drivers/rescontainer"
	"github.com/opensvc/om3/v3/util/args"
	"github.com/opensvc/om3/v3/util/file"
	"github.com/opensvc/om3/v3/util/plog"
)

type (
	// ExecutorArg implements ExecutorArgser
	ExecutorArg struct {
		BT *BT

		// RunArgsCGroupParentDisable disable the "--cgroup-parent" RunArgs setting
		RunArgsCGroupParentDisable bool

		// WriteResolvConf, when set, writes the resolver of the container
		// and returns the path of the file, in place of writing it in the var
		// dir of the resource. An engine run as a user mounts the file as
		// that user, and the var dir is one only root can enter.
		WriteResolvConf func(rescontainer.ResolvConf) (string, error)

		// runArgsEnvM is the environment variables of the container whose
		// values are secrets: they are given to the engine in an env file
		// of the run alone, by Executor.Run, never in the environment of
		// the engine command, whose names would be the engine's to read.
		// It is returned by ExecutorArg.RunCmdEnv() calls.
		// Its value is computed during ExecutorArg.RunArgs() from the BT.GenEnv()
		// results.
		runArgsEnvM map[string]string
	}
)

func (ea *ExecutorArg) CpCmdArgs(src, dst string) []string {
	return []string{"cp", "-q", src, ea.BT.ContainerName() + ":" + dst}
}

func (ea *ExecutorArg) ExecCmdArgs(args []string, env []string, interactive bool) []string {
	l := []string{"exec"}
	for _, e := range env {
		l = append(l, "--env", e)
	}
	if interactive {
		l = append(l, "-i")
	}
	l = append(l, ea.BT.ContainerName())
	return append(l, args...)
}

// EnterCmdArgs returns the exec running shell in the container, with a
// terminal when tty, its session marked by marker, a NAME=VALUE environment
// variable the shell and what it starts inherit: the engine runs the shell
// with the capabilities, the profiles and in the cgroup of the container, and
// the marker finds what is left of it when the client of the exec ends.
func (ea *ExecutorArg) EnterCmdArgs(shell, marker string, tty bool) []string {
	l := []string{"exec", "-i"}
	if tty {
		l = append(l, "-t")
	}
	return append(l, "--env", marker, ea.BT.ContainerName(), shell)
}

func (ea *ExecutorArg) HasImageArgs() *args.T {
	return args.New(imageInspectArgs(ea.BT.Image)...)
}

func (ea *ExecutorArg) InspectArgs() *args.T {
	return args.New("container", "inspect", "--format", "{{json .}}", ea.BT.ContainerName())
}

func (ea *ExecutorArg) InspectParser(b []byte) (Inspecter, error) {
	data := &InspectData{}
	if err := json.Unmarshal(b, data); err != nil {
		return nil, err
	} else {
		return data, nil
	}
}

func (ea *ExecutorArg) Log() *plog.Logger {
	return ea.BT.Log()
}

func (ea *ExecutorArg) RemoveImageArgs() *args.T {
	return args.New(imageRemoveArgs(ea.BT.Image)...)
}

func (ea *ExecutorArg) PullArgs() *args.T {
	return args.New("image", "pull", pullReference(ea.BT.Image))
}

// pullReference is the image reference a pull asks the engine: the image
// as written, its tag left out when it names a digest too. The digest says
// the image alone, which docker pulls ignoring the tag, and podman before
// 4 refuses a reference with both ("Docker references with both a tag and
// digest are currently not supported"), the start of a pinned image
// failing on RHEL 7. The engine verifies the digest of what it pulls, and
// the store finds the image by the reference as written after.
func pullReference(image string) string {
	i := strings.IndexByte(image, '@')
	if i < 0 {
		return image
	}
	name := image[:i]
	if j := strings.LastIndexByte(name, ':'); j > strings.LastIndexByte(name, '/') {
		name = name[:j]
	}
	return name + image[i:]
}

// RemoveArgs removes the container with its anonymous volumes, those the
// engine makes for the VOLUME of an image no mount covers: nothing names them
// once the container is gone, so every run of a task left one in the store of
// the engine. The named volumes and the binds are not anonymous, and are kept.
func (ea *ExecutorArg) RemoveArgs() *args.T {
	return args.New("container", "rm", "-v", ea.BT.ContainerName())
}

func (ea *ExecutorArg) RunArgsBase(ctx context.Context) (*args.T, error) {
	bt := ea.BT
	runArgs := args.New(bt.RunArgs...)

	ea.runArgsEnvM = make(map[string]string)

	runArgs.DropOptionAndAnyValue("--name")
	runArgs.DropOptionAndAnyValue("-n")
	a := args.New("container", "run", "--name", bt.ContainerName())

	if bt.Hostname != "" {
		runArgs.DropOptionAndAnyValue("-h")
		runArgs.DropOptionAndAnyValue("--hostname")
		a.Append("--hostname", bt.Hostname)
		// TODO: confirm ignore b2.1: if bt.NetNS != "host" && !strings.HasPrefix(bt.NetNS, "container#")
	}

	if bt.TTY {
		runArgs.DropOption("--tty")
		runArgs.DropOption("--t")
		a.Append("--tty")
	}

	if bt.Detach {
		runArgs.DropOption("--detach")
		runArgs.DropOption("-d")
		a.Append("--detach")
	}

	if bt.Privileged {
		runArgs.DropOption("--privileged")
		a.Append("--privileged")
	}

	if bt.AppArmorProfile != "" {
		// The --security-opt of run_args setting another profile is
		// dropped, in either form, the others kept: the engines apply
		// the last profile given.
		runArgs.DropOptionAndMatchingValue("--security-opt", "^apparmor[=:]")
		runArgs.Set(slices.DeleteFunc(runArgs.Get(), isAppArmorSecurityOpt))
		a.Append("--security-opt", "apparmor="+bt.AppArmorProfile)
	}

	if bt.ReadOnly != "" {
		runArgs.DropOption("--read-only")
		if bt.ReadOnly == "true" {
			a.Append("--read-only")
		}
	}

	if len(bt.User) > 0 {
		runArgs.DropOptionAndAnyValue("--user")
		runArgs.DropOptionAndAnyValue("-u")
		a.Append("--user", bt.User)
	}

	if bt.Interactive {
		runArgs.DropOption("--interactive")
		runArgs.DropOption("-i")
		a.Append("--interactive")
	}

	if len(bt.Entrypoint) > 0 {
		runArgs.DropOptionAndAnyValue("--entrypoint")
		a.Append("--entrypoint", bt.Entrypoint[0])
	}

	for _, ns := range []struct {
		optionName  string
		kwName      string
		kwValue     string
		dropOptions []string
	}{
		{optionName: "--net", kwName: "netns", kwValue: bt.NetNS, dropOptions: []string{"--net", "--network"}},
		{optionName: "--pid", kwName: "pidns", kwValue: bt.PIDNS, dropOptions: []string{"--pid"}},
		{optionName: "--ipc", kwName: "ipcns", kwValue: bt.IPCNS, dropOptions: []string{"--ipc"}},
		{optionName: "--uts", kwName: "utsns", kwValue: bt.UTSNS, dropOptions: []string{"--uts"}},
	} {
		if s, err := ea.BT.FormatNS(ns.kwValue); err != nil {
			return nil, fmt.Errorf("unable to prepare option '%s' from kw setting '%s=%s': %s", ns.optionName, ns.kwName, ns.kwValue, err)
		} else if s != "" {
			for _, dropOption := range ns.dropOptions {
				runArgs.DropOptionAndAnyValue(dropOption)
			}
			a.Append(ns.optionName, s)
		}
	}

	// om writes the resolver of the container rather than asking the engine
	// to. The engine refuses the dns options in the network modes an object
	// sharing a namespace uses, and writes no resolv.conf of its own for
	// them, so a container of the pause model was left with no resolver at
	// all. Writing the file works in every network mode, and is the only way
	// to reach a container that has no engine-managed network.
	//
	// The options are therefore never passed, and one set in run_args is
	// dropped: it would be a second resolver configuration, in a place that
	// no longer decides anything.
	for _, option := range []string{"--dns", "--dns-opt", "--dns-option", "--dns-search"} {
		runArgs.DropOptionAndAnyValue(option)
	}
	if mount, err := ea.resolvConfMount(); err != nil {
		return nil, err
	} else if mount != "" {
		runArgs.DropOptionAndExactValue("-v", mount)
		runArgs.DropOptionAndExactValue("--volume", mount)
		a.Append("-v", mount)
	}
	a.Append(ea.runArgsCGroupParent()...)
	a.Append(ea.runArgsSysctl()...)
	a.Append(ea.runArgsUlimit(runArgs)...)
	if caps, err := ea.runArgsCapabilities(runArgs); err != nil {
		return nil, err
	} else {
		a.Append(caps...)
	}

	for _, v := range bt.Devices {
		runArgs.DropOptionAndExactValue("--device", v)
		a.Append("--device", v)
	}

	if mounts, err := ea.runArgsMounts(ctx); err != nil {
		return a, err
	} else {
		for _, v := range mounts {
			runArgs.DropOptionAndExactValue("-v", v)
			runArgs.DropOptionAndExactValue("--volume", v)
			a.Append("--volume", v)
		}
	}
	for _, s := range bt.VolumeMounts {
		if !isTmpfsMount(s) {
			continue
		}
		v, err := tmpfsMountArg(s)
		if err != nil {
			return a, err
		}
		runArgs.DropOptionAndExactValue("--tmpfs", v)
		a.Append("--tmpfs", v)
	}
	if mounts, err := ea.runArgsEnv(ctx); err != nil {
		return a, err
	} else {
		for _, v := range mounts {
			runArgs.DropOptionAndExactValue("-e", v)
			if _, ok := ea.runArgsEnvM[v]; ok {
				// A secret: given in the env file of the run.
				continue
			}
			a.Append("-e", v)
		}
	}

	a.Append(ea.runArgsLabels()...)

	a.Append(runArgs.Get()...)

	return a, nil
}

func (ea *ExecutorArg) RunArgsCommand() (*args.T, error) {
	return args.New(ea.BT.Command...), nil
}

func (ea *ExecutorArg) RunArgsImage() (*args.T, error) {
	return args.New(ea.BT.Image), nil
}

func (ea *ExecutorArg) RunCmdEnv() (map[string]string, error) {
	return ea.runArgsEnvM, nil
}

func (ea *ExecutorArg) StartArgs(ctx context.Context) (*args.T, error) {
	var id string
	if ea.BT == nil {
		return nil, fmt.Errorf("can't get start args from nil base container")
	} else if inspect, err := ea.BT.executer.Inspect(ctx); err != nil {
		return nil, fmt.Errorf("can't get start args: inspect: %w", err)
	} else if inspect == nil {
		return nil, fmt.Errorf("can't get start args from nil base container")
	} else if id = inspect.ID(); len(id) == 0 {
		return nil, fmt.Errorf("can't get start args from nil base container")
	}

	return args.New("container", "start", id), nil
}

// PauseArgs are the args freezing the processes of the container.
func (ea *ExecutorArg) PauseArgs() *args.T {
	return args.New("container", "pause", ea.BT.ContainerName())
}

// UnpauseArgs are the args thawing the processes of the container.
func (ea *ExecutorArg) UnpauseArgs() *args.T {
	return args.New("container", "unpause", ea.BT.ContainerName())
}

func (ea *ExecutorArg) StopArgs() *args.T {
	a := args.New("container", "stop", ea.BT.ContainerName())
	if ea.BT.StopTimeout != nil && *ea.BT.StopTimeout > 0 {
		a.Append("-t", fmt.Sprintf("%.0f", ea.BT.StopTimeout.Seconds()))
	}
	return a
}

func (ea *ExecutorArg) WaitNotRunning(ctx context.Context) error {
	//TODO implement me
	panic("implement me")
}

func (ea *ExecutorArg) WaitRemoved(ctx context.Context) error {
	//TODO implement me
	panic("implement me")
}

func (ea *ExecutorArg) runArgsCGroupParent() []string {
	if ea.RunArgsCGroupParentDisable {
		return nil
	}
	pgID := ea.BT.GetPGID()
	if pgID == "" {
		return nil
	}
	// format the cgroup as systemd expects
	l := strings.Split(pgID, "/")
	return []string{"--cgroup-parent", l[len(l)-1]}
}

func (ea *ExecutorArg) runArgsSysctl() []string {
	a := make([]string, 0, 2*len(ea.BT.Sysctl))
	for _, s := range ea.BT.Sysctl {
		a = append(a, "--sysctl", s)
	}
	return a
}

func (ea *ExecutorArg) runArgsEnv(ctx context.Context) ([]string, error) {
	if l, m, err := ea.BT.GenEnv(ctx); err != nil {
		return nil, err
	} else {
		ea.runArgsEnvM = m
		return l, err
	}
}

func (ea *ExecutorArg) runArgsLabels() []string {
	m := ea.BT.Labels()
	a := make([]string, 0, 2*len(m))
	for k, v := range m {
		a = append(a, "--label", fmt.Sprintf("%s=%s", k, v))
	}
	return a
}

func (ea *ExecutorArg) runArgsMounts(ctx context.Context) ([]string, error) {
	mounts, err := ea.BT.Mounts(ctx)
	if err != nil {
		return nil, err
	}
	TargetToSource := make(map[string]string)
	a := make([]string, 0, len(mounts))
	for _, m := range mounts {
		if source, ok := TargetToSource[m.Target]; ok {
			return nil, fmt.Errorf("found at least two different volume mounts sources %s and %s that use the same destination %s",
				source, m.Source, m.Target)
		}
		TargetToSource[m.Target] = m.Source
		if !file.Exists(m.Source) {
			ea.Log().Infof("create missing mount source %s", m.Source)
			if err := os.MkdirAll(m.Source, os.ModePerm); err != nil {
				return nil, err
			}
		}
		// TODO: add b2.1 rule option: ro or rw
		a = append(a, fmt.Sprintf("%s:%s:%s", m.Source, m.Target, m.Option))
	}
	return a, nil
}

// LogsSinceArgs returns the arguments of the engine command printing what
// the container wrote since a time, on stdout and on stderr as it did.
func (ea *ExecutorArg) LogsSinceArgs(since time.Time) *args.T {
	return args.New("container", "logs", "--since", since.UTC().Format(time.RFC3339Nano), ea.BT.ContainerName())
}

// QuietRunOutput tells whether the output of the commands running the
// container is read elsewhere than as it comes, as the one of a task
// container is, from its logs after the run.
func (ea *ExecutorArg) QuietRunOutput() bool {
	return ea.BT.QuietRunOutput
}

// LogsArgs returns the arguments of the engine command printing the logs of
// the container.
//
// The options come before the name: podman stops reading options at the
// first argument, and reads the ones after it as more container names.
func (ea *ExecutorArg) LogsArgs(follow bool, lines int) *args.T {
	a := args.New()
	a.Append("container", "logs")

	// Add follow flag if requested
	if follow {
		a.Append("--follow")
	}

	// Add tail option if lines > 0
	if lines > 0 {
		a.Append("--tail", fmt.Sprintf("%d", lines))
	}

	a.Append(ea.BT.ContainerName())
	return a
}

// resolvConfMount writes the resolver of the container and returns the option
// mounting it, or an empty string when no nameserver is named: the container
// then keeps the resolver its engine gives it, the host's on the host network.
//
// The file is written on every start, and a container reads it for as long as
// it runs: a container adapts to a cluster layout change by being restarted.
func (ea *ExecutorArg) resolvConfMount() (string, error) {
	resolvConf := ea.BT.resolvConf()
	if resolvConf.IsZero() {
		return "", nil
	}
	if n := len(resolvConf.Nameservers); n > rescontainer.MaxNameservers {
		ea.BT.Log().Warnf("%d nameservers are named, by the network or cluster.dns and by the dns keyword, and a resolver reads the first %d: %s is not written to the container resolv.conf",
			n, rescontainer.MaxNameservers, strings.Join(resolvConf.Nameservers[rescontainer.MaxNameservers:], ", "))
	}
	var (
		path string
		err  error
	)
	if ea.WriteResolvConf != nil {
		path, err = ea.WriteResolvConf(resolvConf)
	} else {
		path, err = rescontainer.WriteResolvConf(filepath.Join(ea.BT.VarDir(), "resolv.conf"), resolvConf)
	}
	if err != nil {
		return "", err
	}
	return path + ":/etc/resolv.conf:ro", nil
}

// HasNetworkOption says the run args name the network of the container, as
// "--net x", "--network x", "--net=x" or "--network=x": the engines take
// both names of the option.
func HasNetworkOption(l []string) bool {
	for i, s := range l {
		switch {
		case s == "--net" || s == "--network":
			if i+1 < len(l) {
				return true
			}
		case strings.HasPrefix(s, "--net=") || strings.HasPrefix(s, "--network="):
			return true
		}
	}
	return false
}

// isAppArmorSecurityOpt says whether arg sets an apparmor profile in the
// --security-opt=<value> form.
func isAppArmorSecurityOpt(arg string) bool {
	v, ok := strings.CutPrefix(arg, "--security-opt=")
	return ok && (strings.HasPrefix(v, "apparmor=") || strings.HasPrefix(v, "apparmor:"))
}
