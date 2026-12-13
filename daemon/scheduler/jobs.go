package scheduler

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/opensvc/om3/v3/daemon/proc"
	"github.com/rs/zerolog"

	"github.com/opensvc/om3/v3/core/env"
	"github.com/opensvc/om3/v3/core/schedule"
	"github.com/opensvc/om3/v3/core/xerrors"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/command"
	"github.com/opensvc/om3/v3/util/compliance"
	"github.com/opensvc/om3/v3/util/pubsub"
	"github.com/opensvc/om3/v3/util/xsession"
)

// NodeActions and ObjectActions list the schedule entry actions CmdArgs knows
// how to run, split by the scope of the om command each one runs.
var (
	NodeActions = []string{
		"checks",
		"compliance_auto",
		"pusharray",
		"pushasset",
		"pushdisks",
		"pushpkg",
		"pushstats",
		"pushswitch",
		"sysreport",
	}

	// PlaceholderActions are the actions a schedule entry can carry that no om
	// command implements yet.
	//
	// The node configuration schedules one per backup section, as it does per
	// array and per switch section, and nothing pushes it yet. Naming it here
	// says the entry is known and unimplemented, rather than letting it fall
	// through as an action nobody has heard of, and wiring it later is a case
	// in CmdArgs and a move to NodeActions.
	//
	// It has no default schedule, so an entry only exists where a
	// configuration wrote one.
	PlaceholderActions = []string{
		"pushbackup",
	}
	ObjectActions = []string{
		"compliance_auto",
		"info",
		"pusharray",
		"pushswitch",
		"resource_monitor",
		"run",
		"status",
		"update",
	}
)

// CmdArgsFor returns the om argv the scheduler runs for the entry, its
// resources rids rather than its own when given: the update jobs of an
// object due at once run in one exec.
func CmdArgsFor(e schedule.Entry, rids []string) ([]string, error) {
	argv, err := CmdArgs(e)
	if err != nil || len(rids) == 0 {
		return argv, err
	}
	for i := 0; i < len(argv)-1; i++ {
		if argv[i] == "--rid" {
			argv[i+1] = strings.Join(rids, ",")
			return argv, nil
		}
	}
	return nil, fmt.Errorf("scheduler action %s selects no resource to run %s for", e.Action, strings.Join(rids, ","))
}

// CmdArgs returns the om argv the scheduler runs for the entry.
//
// These words are a contract with the om command tree, and nothing but that
// tree enforces it: an argv naming no command has om print a help text and
// exit 0, which the scheduler reports as a successful run. core/om's
// TestSchedulerCmdArgsResolve keeps this function and the tree in sync.
func CmdArgs(e schedule.Entry) ([]string, error) {
	var head, tail []string

	if slices.Contains(PlaceholderActions, e.Action) {
		return nil, fmt.Errorf("scheduler action %s has no om command yet", e.Action)
	}

	// An action of both scopes, as compliance_auto, is the one of the
	// object its entry was read from, the node's when none.
	if slices.Contains(NodeActions, e.Action) && (e.Path.IsZero() || !slices.Contains(ObjectActions, e.Action)) {
		head = []string{"node"}
	} else {
		head = []string{e.Path.String()}
	}

	switch e.Action {
	case "status":
		tail = []string{"instance", "status", "-r"}
	case "resource_monitor":
		tail = []string{"instance", "status", "-m"}
	case "info":
		tail = []string{"instance", "info", "--refresh"}
	case "run":
		tail = []string{"instance", "run", "--rid", e.RID()}
	case "update":
		tail = []string{"instance", "update", "--rid", e.RID()}
	case "pushasset":
		tail = []string{"push", "asset"}
	case "pusharray":
		if e.Path.IsZero() {
			// The array is the section the schedule was read from, which
			// om array selects by its name, as an array object.
			head = []string{"array"}
			tail = []string{"-s", strings.TrimPrefix(e.RID(), "array#"), "push"}
		} else {
			// The array object the schedule was read from.
			tail = []string{"push"}
		}
	case "pushswitch":
		if e.Path.IsZero() {
			// The switch is the section the schedule was read from,
			// which om switch selects by its name, as a switch object.
			head = []string{"switch"}
			tail = []string{"-s", strings.TrimPrefix(e.RID(), "switch#"), "push"}
		} else {
			// The switch object the schedule was read from.
			tail = []string{"push"}
		}
	case "pushdisks":
		tail = []string{"push", "disk"}
	case "pushpkg":
		tail = []string{"push", "pkg"}
	case "pushstats":
		tail = []string{"push", "stats"}
	case "checks":
		tail = []string{"checks"}
	case "compliance_auto":
		tail = []string{"compliance", "auto"}
	case "sysreport":
		tail = []string{"sysreport"}
	default:
		return nil, fmt.Errorf("unknown scheduler action: %s", e.Action)
	}

	return append(head, tail...), nil
}

// expectedExitCodes returns the non-zero exit codes a job of the action is
// run accepting: answers of the command, not failures, as a push with nothing
// to collect on the node, or a compliance run whose modules are all not
// applicable to the node. A run not compliant exits 1, as a run that failed
// does, and stays a failure of the job.
func expectedExitCodes(action string) []int {
	switch action {
	case "pushstats":
		return []int{xerrors.ExitCodeNothingToCollect}
	case "compliance_auto":
		return []int{compliance.ExitCodeNA}
	}
	return nil
}

func (o *T) action(e schedule.Entry, rids []string) error {
	execID := xsession.NewExecID()
	sessionID := xsession.NewSessionID()
	// The lines of the exec carry its exec and session ids, not the ones of
	// the daemon: they are the ones "om daemon exec logs" shows of it, as
	// why a job failed when its run was not logged.
	logger := o.jobLogger(e).Attr("session_id", sessionID.String()).Attr("exec_id", execID.String())
	labels := []pubsub.Label{{"node", o.localhost}, {"origin", "scheduler"}}
	if !e.Path.IsZero() {
		labels = append(labels, pubsub.Label{"namespace", e.Path.Namespace}, pubsub.Label{"path", e.Path.String()})
	}
	cmdArgs, err := CmdArgsFor(e, rids)
	if err != nil {
		logger.Errorf("%s", err)
		return err
	}
	rid := e.RID()
	if len(rids) > 0 {
		rid = strings.Join(rids, ",")
	}
	var cmdEnv []string
	cmdEnv = append(
		cmdEnv,
		env.ActionOriginDaemonScheduler.Var(),
		xsession.SessionID().ParentVar(),
		execID.Var(),
		sessionID.Var(),
	)

	// Unless the daemon runs with --debug or --trace, we don't want to
	// log the execution in journald nor syslogd to avoid uncontrolled
	// growth or rotation of the logging backend files. A job asking its
	// runs logged, as a task run or a compliance run, is logged: its
	// output is what its user reads.
	if lvl := zerolog.GlobalLevel(); lvl > zerolog.DebugLevel && !e.Log {
		// OSVC_NO_LOG_FILE=1
		cmdEnv = append(cmdEnv, env.NoLogFileSetenvArg())
	}

	// A failed om says why on the last "Error: " line of its stderr, which
	// no terminal shows here: it is logged with the failure, as its
	// reason, an early failure, as a compliance run with no collector,
	// logging nothing else.
	cmd := command.New(
		command.WithName(os.Args[0]),
		command.WithArgs(cmdArgs),
		command.WithLogger(logger),
		command.WithEnv(cmdEnv),
		command.WithErrorReason(),
		command.WithIgnoredExitCodes(append([]int{0}, expectedExitCodes(e.Action)...)...),
	)
	logger.Debugf("-> exec %s", cmd)
	startTime := time.Now()
	o.publisher.Pub(&msgbus.Exec{
		Command:   cmd.String(),
		Node:      o.localhost,
		Origin:    "scheduler",
		RID:       rid,
		ExecID:    execID,
		SessionID: sessionID,
		StartedAt: startTime,
	}, labels...)
	if err := cmd.Start(); err != nil {
		// The start of this exec was announced, so its end has to be too, or
		// it stays running in the exec store for as long as the store keeps
		// it. There is no exit status to report: it never ran.
		o.publisher.Pub(&msgbus.ExecFailed{
			Command:   cmd.String(),
			Duration:  time.Now().Sub(startTime),
			ErrS:      err.Error(),
			ExitCode:  -1,
			Node:      o.localhost,
			Origin:    "scheduler",
			ExecID:    execID,
			SessionID: sessionID,
		}, labels...)
		o.log.Errorf("exec StartProcess: %s", err)
		return err
	}
	pid := cmd.Cmd().Process.Pid
	proc.Register(proc.T{Pid: pid, ExecID: execID.String()})
	err = cmd.Wait()
	reason := cmd.ErrorReason()
	proc.Unregister(pid)
	if err != nil {
		duration := time.Now().Sub(startTime)
		o.publisher.Pub(&msgbus.ExecFailed{
			Command:   cmd.String(),
			Duration:  duration,
			ErrS:      err.Error(),
			ExitCode:  cmd.NormalizedExitCode(),
			Node:      o.localhost,
			Origin:    "scheduler",
			ExecID:    execID,
			SessionID: sessionID,
		}, labels...)
		if reason != "" {
			logger.Errorf("%s: %s: %s", cmd, err, reason)
		} else {
			logger.Errorf("%s: %s", cmd, err)
		}
		return err
	}
	duration := time.Now().Sub(startTime)
	if exitCode := cmd.NormalizedExitCode(); exitCode != 0 {
		// An exit code the job is run accepting: the command answered
		// rather than failed, as a push with nothing to collect.
		logger.Infof("%s: exit code %d: %s", cmd, exitCode, reason)
	}
	o.publisher.Pub(&msgbus.ExecSuccess{
		Command:   cmd.String(),
		Duration:  duration,
		ExitCode:  cmd.NormalizedExitCode(),
		Node:      o.localhost,
		Origin:    "scheduler",
		ExecID:    execID,
		SessionID: sessionID,
	}, labels...)
	logger.Debugf("<- exec %s", cmd)
	return nil
}
