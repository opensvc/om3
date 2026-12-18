//go:build !windows

package resapp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog"

	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/core/statusbus"
	"github.com/opensvc/om3/v3/core/vpath"
	"github.com/opensvc/om3/v3/util/capexec"
	"github.com/opensvc/om3/v3/util/command"
	"github.com/opensvc/om3/v3/util/converters"
	"github.com/opensvc/om3/v3/util/executable"
	"github.com/opensvc/om3/v3/util/funcopt"
	"github.com/opensvc/om3/v3/util/pg"
	"github.com/opensvc/om3/v3/util/retcodes"
	"github.com/opensvc/om3/v3/util/ulimit"
	"github.com/opensvc/om3/v3/util/usergroup"
)

type (
	// T is the driver structure for app unix & linux.
	T struct {
		BaseT
		Path         naming.Path    `json:"path"`
		Nodes        []string       `json:"nodes"`
		ScriptPath   string         `json:"script"`
		StartCmd     string         `json:"start"`
		StopCmd      string         `json:"stop"`
		CheckCmd     string         `json:"check"`
		InfoCmd      string         `json:"info"`
		QuiesceCmd   string         `json:"quiesce"`
		ResumeCmd    string         `json:"resume"`
		StatusLogKw  bool           `json:"status_log"`
		CheckTimeout *time.Duration `json:"check_timeout"`
		InfoTimeout  *time.Duration `json:"info_timeout"`
		Cwd          string         `json:"cwd"`
		User         string         `json:"user"`
		Group        string         `json:"group"`
		PG           pg.Config      `json:"pg"`
		Limit        ulimit.Config  `json:"limit"`
		NetNS        string         `json:"netns"`
		Desc         string         `json:"desc"`
	}

	statuser interface {
		Status(context.Context) status.T
	}
)

func (t *T) SortKey() string {
	if len(t.StartCmd) > 1 && isSequenceNumber(t.StartCmd) {
		return t.StartCmd + " " + t.RID()
	} else {
		return t.RID() + " " + t.RID()
	}
}

// CommonStop stops the Resource
func (t *T) CommonStop(ctx context.Context, r statuser) (err error) {

	var opts []funcopt.O
	var errAccess vpath.ErrAccess
	opts, err = t.GetFuncOpts(ctx, t.StopCmd, "stop")
	if errors.As(err, &errAccess) {
		t.Log().Infof("skip 'stop' command (%s is %s)", errAccess.Path, errAccess.Avail)
	} else if err != nil {
		t.Log().Errorf("prepare 'stop' command: %s", err)
		return err
	}
	if len(opts) == 0 {
		return nil
	}

	o, ok := t.GetObject().(object.Actor)
	if ok {
		coResource, err := o.ResourceHandlingFile(ctx, t.StopCmd)
		if err != nil {
			return err
		}
		if coResource != nil {
			coResourceRID := coResource.RID()
			coResourceStatus := statusbus.FromContext(ctx).Get(coResourceRID)
			if coResourceStatus != status.Up {
				t.Log().Infof("skip 'stop' command (%s is %s)", coResourceRID, coResourceStatus)
				return nil
			}
		}
	}

	opts = append(opts,
		command.WithLogger(t.Log()),
		command.WithErrorExitCodeLogLevel(zerolog.WarnLevel),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithStderrLogLevel(zerolog.WarnLevel),
		command.WithTimeout(t.GetTimeout("stop")),
		// The command ends with the action, killed with the processes it
		// started: the stop of an action that timed out does not run on,
		// untracked, and the action does not fail on its end once the
		// command ended well after it.
		command.WithContext(ctx),
		command.WithProcessGroup(),
	)
	cmd := command.New(opts...)

	appStatus := r.Status(ctx)
	if appStatus == status.Down {
		t.Log().Infof("already down")
		return nil
	}

	t.Log().Infof("run: %s", cmd)
	return cmd.Run()
}

// Quiesce implements resource.Quiescer: it runs the quiesce command, which
// suspends the writes of the app, and returns how to run the resume command.
// An app with no quiesce command quiesces nothing.
func (t *T) Quiesce(ctx context.Context) (func(context.Context) error, error) {
	if t.QuiesceCmd == "" {
		return nil, nil
	}
	if err := t.runAction(ctx, t.QuiesceCmd, "quiesce"); err != nil {
		return nil, err
	}
	return func(ctx context.Context) error {
		if t.ResumeCmd == "" {
			return nil
		}
		return t.runAction(ctx, t.ResumeCmd, "resume")
	}, nil
}

// runAction runs the command s of the action, logged as the stop command is.
func (t *T) runAction(ctx context.Context, s, action string) error {
	opts, err := t.GetFuncOpts(ctx, s, action)
	if err != nil {
		return fmt.Errorf("prepare '%s' command: %w", action, err)
	}
	if len(opts) == 0 {
		return nil
	}
	opts = append(opts,
		command.WithLogger(t.Log()),
		command.WithErrorExitCodeLogLevel(zerolog.WarnLevel),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithStderrLogLevel(zerolog.WarnLevel),
		command.WithTimeout(t.GetTimeout(action)),
		// The command ends with the action, as the stop one does.
		command.WithContext(ctx),
		command.WithProcessGroup(),
	)
	cmd := command.New(opts...)
	t.Log().Infof("%s: run: %s", action, cmd)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", action, err)
	}
	return nil
}

func (t *T) isInstanceSufficientlyStarted(ctx context.Context) bool {
	sb := statusbus.FromContext(ctx)
	o := t.GetObjectDriver()
	l := o.ResourcesByDrivergroups([]driver.Group{
		driver.GroupIP,
		driver.GroupFS,
		driver.GroupShare,
		driver.GroupDisk,
	})
	aggStatus := status.Undef
	aggCount := 0
	for _, r := range l {
		switch r.ID().DriverGroup() {
		case driver.GroupIP:
		case driver.GroupFS:
		case driver.GroupShare:
		case driver.GroupDisk:
			switch r.DriverID().Name {
			case "drbd":
				continue
			case "scsireserv":
				continue
			}
		default:
			continue
		}
		st := sb.Get(r.RID())
		switch st {
		case status.Up:
		case status.StandbyUp:
		case status.NotApplicable:
		default:
			// required resource is not up
			t.StatusLog().Info("not evaluated (%s is %s)", r.RID(), st)
			return false
		}
		aggStatus.Add(st)
		aggCount += 1
	}
	if aggCount == 0 {
		return true
	}
	switch aggStatus {
	case status.Up:
	case status.StandbyUpWithUp:
	case status.NotApplicable:
	default:
		// required resource is not up
		t.StatusLog().Info("not evaluated (instance not up)")
		return false
	}
	return true
}

// CommonStatus evaluates and display the Resource status and logs
func (t *T) CommonStatus(ctx context.Context) status.T {
	var opts []funcopt.O
	var err error
	var cannotExec bool
	if t.User != "" {
		_, err := usergroup.UIDFromString(t.User)
		if err != nil {
			t.StatusLog().Error("%s", err)
			cannotExec = true
		}
	}
	if t.Group != "" {
		_, err := usergroup.GIDFromString(t.Group)
		if err != nil {
			t.StatusLog().Error("%s", err)
			cannotExec = true
		}
	}

	opts, err = t.GetFuncOpts(ctx, t.CheckCmd, "status")
	var errAccess vpath.ErrAccess
	if errors.As(err, &errAccess) {
		t.StatusLog().Info("not evaluated (%s is %s)", errAccess.Path, errAccess.Avail)
		// Other issues still can return Undef.
		// If no other issues, N/A will be returned as opts is nil.
	} else if err != nil {
		t.StatusLog().Error("prepare cmd %s", err)
		cannotExec = true
	}
	if cannotExec {
		return status.Undef
	}
	if len(opts) == 0 {
		return status.NotApplicable
	}
	if !t.isInstanceSufficientlyStarted(ctx) {
		return status.NotApplicable
	}
	opts = append(opts,
		command.WithLogger(t.Log()),
		command.WithCommandLogLevel(zerolog.DebugLevel),
		command.WithStdoutLogLevel(zerolog.Disabled),
		command.WithStderrLogLevel(zerolog.Disabled),
		command.WithTimeout(t.GetTimeout("check")),
		command.WithIgnoredExitCodes(),
	)
	if t.StatusLogKw {
		opts = append(opts, command.WithOnStdoutLine(func(s string) { t.StatusLog().Info("%s", s) }))
		opts = append(opts, command.WithOnStderrLine(func(s string) { t.StatusLog().Warn("%s", s) }))
	}
	cmd := command.New(opts...)

	if err = cmd.Start(); err != nil {
		return status.Undef
	}
	if err = cmd.Wait(); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			t.StatusLog().Warn("%s", err)
		}
		if errors.Is(err, os.ErrNotExist) {
			t.StatusLog().Info("not evaluated (executable not found)")
			return status.Undef
		}
		t.Log().Tracef("status is down")
		return status.Down
	}
	resultStatus, err := t.ExitCodeToStatus(cmd.ExitCode())
	if err != nil {
		t.StatusLog().Warn("%s", err)
	}
	t.Log().Tracef("status result: %v", resultStatus)
	return resultStatus
}

func (t *T) Provision(ctx context.Context) error {
	return nil
}

func (t *T) Unprovision(ctx context.Context) error {
	return nil
}

func (t *T) Provisioned(ctx context.Context) (provisioned.T, error) {
	return provisioned.NotApplicable, nil
}

func (t *T) BaseCmdArgs(ctx context.Context, s string, action string) ([]string, error) {
	var err error
	var baseCommand string
	if baseCommand, err = t.getCmdStringFromBoolRule(s, action); err != nil {
		return nil, err
	}
	if len(baseCommand) == 0 {
		t.Log().Tracef("no base command for action '%v'", action)
		return nil, nil
	}
	baseCommand, err = t.replaceVolumeHead(ctx, baseCommand)
	if err != nil {
		return nil, err
	}
	return command.CmdArgsFromString(baseCommand)
}

func (t *T) replaceVolumeHead(ctx context.Context, s string) (string, error) {
	words := strings.Fields(s)
	if !strings.HasPrefix(words[0], "/") && strings.Contains(words[0], "/") {
		return vpath.ResolveHostPath(ctx, s, t.Path.Namespace, vpath.ResolverOf(t.GetObject()))
	}
	return s, nil
}

// CmdArgs returns the command argv of an action, and the identity it is
// to run as. The execOpts set the om exec options the action needs beside
// the ones of the resource.
func (t *T) CmdArgs(ctx context.Context, s string, action string, execOpts ...func(*capexec.T)) ([]string, execCredential, error) {
	var cred execCredential
	if len(s) == 0 {
		t.Log().Tracef("nothing to do for action '%v'", action)
		return nil, cred, nil
	}
	baseCommandSlice, err := t.BaseCmdArgs(ctx, s, action)
	if err != nil || baseCommandSlice == nil {
		return nil, cred, err
	}
	prog := ""
	if prog, err = executable.Path(); err != nil {
		return nil, cred, fmt.Errorf("lookup prog: %w", err)
	}
	cred = t.credential(baseCommandSlice)
	var args []string
	// A command of a resource whose start command runs in a unit runs
	// in the namespaces of the unit, while it runs.
	args = append(args, t.unitNsenter(ctx, action)...)
	args = append(args, prog, "exec")
	caps, err := t.toCaps(cred)
	if err != nil {
		return nil, cred, err
	}
	if t.UnitMode() {
		// The unit is placed in the process group: om exec moving the
		// command out of the cgroup of the unit would lose it. The
		// other commands, in the namespaces of the unit, may not
		// write the cgroups.
		caps.PGID = nil
	}
	for _, o := range execOpts {
		o(&caps)
	}
	args = append(args, caps.Argv()...)
	args = append(args, "--")
	if t.NetNS != "" {
		netNS, err := t.NetNSPath(ctx)
		if err != nil {
			return args, cred, err
		}
		args = append(args, "ip", "netns", "exec", filepath.Base(netNS))
	}
	args = append(args, baseCommandSlice...)
	return args, cred, nil
}

// EncapEnv returns the environment of a command run in a container: the one
// of a command run on the node, but its PATH, which is the container's.
func (t *T) EncapEnv(ctx context.Context) ([]string, error) {
	env, err := t.getEnv(ctx, func(err error) {
		t.Log().Infof("prepare the environment: %s", err)
	})
	if err != nil {
		return nil, err
	}
	l := make([]string, 0, len(env))
	for _, s := range env {
		if !strings.HasPrefix(s, "PATH=") {
			l = append(l, s)
		}
	}
	return l, nil
}

// GetFuncOpts returns a list of functional options to use with command.New()
func (t *T) GetFuncOpts(ctx context.Context, s string, action string, execOpts ...func(*capexec.T)) ([]funcopt.O, error) {
	cmdArgs, cred, err := t.CmdArgs(ctx, s, action, execOpts...)
	if err != nil || cmdArgs == nil {
		return nil, err
	}
	var onIgnoreCallback func(err error)
	if action != "status" {
		onIgnoreCallback = func(err error) {
			t.Log().Infof("prepare '%s' command: %s", action, err)
		}
	}

	env, err := t.getEnv(ctx, onIgnoreCallback)
	if err != nil {
		return nil, err
	}
	// The identity variables come after getEnv, so that an env keyword
	// naming one of them still wins.
	env = append(cred.env(), env...)
	if len(cmdArgs) == 0 {
		return nil, fmt.Errorf("no command for action %s", action)
	}
	options := []funcopt.O{
		command.WithName(cmdArgs[0]),
		command.WithArgs(cmdArgs[1:]),
		command.WithCWD(t.Cwd),
		command.WithEnv(env),
	}
	return options, nil
}

func (t *T) Info(ctx context.Context) (resource.InfoKeys, error) {
	durationToString := func(duration *time.Duration) string {
		if duration == nil {
			return ""
		}
		return duration.String()
	}
	result := append(
		resource.InfoKeys{},
		resource.InfoKey{Key: "script", Value: t.ScriptPath},
		resource.InfoKey{Key: "start", Value: t.StartCmd},
		resource.InfoKey{Key: "stop", Value: t.StopCmd},
		resource.InfoKey{Key: "check", Value: t.CheckCmd},
		resource.InfoKey{Key: "info", Value: t.InfoCmd},
		resource.InfoKey{Key: "timeout", Value: durationToString(t.Timeout)},
		resource.InfoKey{Key: "start_timeout", Value: durationToString(t.StartTimeout)},
		resource.InfoKey{Key: "stop_timeout", Value: durationToString(t.StopTimeout)},
		resource.InfoKey{Key: "check_timeout", Value: durationToString(t.CheckTimeout)},
		resource.InfoKey{Key: "info_timeout", Value: durationToString(t.InfoTimeout)},
	)
	var opts []funcopt.O
	var err error
	opts, err = t.GetFuncOpts(ctx, t.InfoCmd, "info")
	var errAccess vpath.ErrAccess
	if errors.As(err, &errAccess) {
		t.Log().Tracef("skip 'info' command (%s is %s)", errAccess.Path, errAccess.Avail)
		return result, nil
	} else if err != nil {
		return result, err
	}
	if len(opts) == 0 {
		return result, nil
	}

	opts = append(opts,
		command.WithLogger(t.Log()),
		command.WithCommandLogLevel(zerolog.DebugLevel),
		command.WithTimeout(t.GetTimeout("info")),
		command.WithBufferedStdout(),
	)
	cmd := command.New(opts...)
	if err := cmd.Run(); err != nil {
		return nil, err
	}

	lines := strings.Split(string(cmd.Stdout()), "\n")
	for _, line := range lines {
		lineSplit := strings.Split(line, ":")
		if len(lineSplit) != 2 {
			continue
		}
		key := strings.Trim(lineSplit[0], "\n ")
		value := strings.Trim(lineSplit[1], "\n ")
		result = append(result, resource.InfoKey{Key: key, Value: value})
	}
	return result, nil
}

// getCmdStringFromBoolRule get command string for 'action' using bool rule on 's'
// if 's' is a
//
//	true like => getScript() + " " + action
//	false like => ""
//	other => original value
func (t *T) getCmdStringFromBoolRule(s string, action string) (string, error) {
	if scriptCommandBool, ok := boolRule(s); ok {
		switch scriptCommandBool {
		case true:
			scriptValue := t.ScriptPath
			if scriptValue == "" {
				t.Log().Warnf("action '%v' as true value but 'script' keyword is empty", action)
				return "", fmt.Errorf("unable to get script value")
			}
			return scriptValue + " " + action, nil
		case false:
			return "", nil
		}
	}
	return s, nil
}

// boolRule return bool, ok
// detect if s is a bool like, or sequence number
func boolRule(s string) (bool, bool) {
	if v, err := converters.Bool.Convert(s); err == nil {
		return v.(bool), true
	}
	if isSequenceNumber(s) {
		return true, true
	}
	return false, false
}

func isSequenceNumber(s string) bool {
	if len(s) < 2 {
		return false
	}
	if _, err := strconv.ParseInt(s, 10, 16); err == nil {
		return true
	}
	return false
}

func (t *T) GetTimeout(action string) time.Duration {
	var timeout *time.Duration
	switch action {
	case "start":
		timeout = t.StartTimeout
	case "stop":
		timeout = t.StopTimeout
	case "check":
		timeout = t.CheckTimeout
	case "info":
		timeout = t.InfoTimeout
	case "quiesce", "resume":
		timeout = t.StopTimeout
	}
	if timeout == nil {
		timeout = t.Timeout
	}
	if timeout == nil {
		return 0
	}
	return *timeout
}

func (t *T) ExitCodeToStatus(exitCode int) (status.T, error) {
	m, err := retcodes.Parse(t.RetCodes)
	if err != nil {
		t.Log().Warnf("retcode parsing: %s", err)
	}
	return m.Status(exitCode), nil
}

func (t *T) NetNSPath(ctx context.Context) (string, error) {
	if r := t.GetObjectDriver().ResourceByID(t.NetNS); r == nil {
		return "", fmt.Errorf("resource %s pointed by the netns keyword not found", t.NetNS)
	} else if o, ok := r.(resource.NetNSPather); ok {
		return o.NetNSPath(ctx)
	} else {
		return "", fmt.Errorf("resource %s pointed by the netns keyword does not expose a netns path", t.NetNS)
	}
}
