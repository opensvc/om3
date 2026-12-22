package nmon

import (
	"fmt"
	"os"
	"time"

	"github.com/rs/zerolog"

	"github.com/opensvc/om3/v3/core/env"
	"github.com/opensvc/om3/v3/core/freeze"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/daemon/proc"
	"github.com/opensvc/om3/v3/util/command"
	"github.com/opensvc/om3/v3/util/funcopt"
	"github.com/opensvc/om3/v3/util/pubsub"
	"github.com/opensvc/om3/v3/util/xsession"
)

var (
	cmdPath string
)

func init() {
	var err error
	cmdPath, err = os.Executable()
	if err != nil {
		cmdPath = "/bin/false"
	}
}

// SetCmdPathForTest set the opensvc command path for tests
func SetCmdPathForTest(s string) {
	// TODO use another method to create dedicated side effects for tests
	cmdPath = s
}

func (t *Manager) crmDrain() error {
	// The instance monitors run none of these shutdowns: the command
	// announces them, or an instance stays expected started, down, and
	// has its resources restarted alone once the node is thawed.
	return t.crmActionWithEnv("drain", []string{env.AnnounceProgressVar + "=1"}, "*/svc/*", "instance", "shutdown")
}

func (t *Manager) crmFreeze() error {
	return t.crmAction("freeze", "node", "freeze")
}

// crmFreezeCluster freezes the node as a step of a freeze of the cluster,
// which the frozen flag records, so the nodes that miss the freeze adopt it
// when they come back.
func (t *Manager) crmFreezeCluster() error {
	return t.crmActionWithEnv("freeze", []string{env.FreezeScopeVar + "=" + string(freeze.ScopeCluster)}, "node", "freeze")
}

func (t *Manager) crmUnfreeze() error {
	return t.crmAction("unfreeze", "node", "unfreeze")
}

// crmUpdatePkg upgrades the opensvc packages of the node, which restarts the
// daemon when opensvc-server is among them. What the package manager says is
// logged: it is what is left to read when the upgrade fails.
func (t *Manager) crmUpdatePkg() error {
	opts := []funcopt.O{
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithStderrLogLevel(zerolog.WarnLevel),
	}
	return t.crmActionWithOpts("update pkg", nil, opts, "node", "update", "pkg")
}

func (t *Manager) crmAction(title string, cmdArgs ...string) error {
	return t.crmActionWithEnv(title, nil, cmdArgs...)
}

func (t *Manager) crmActionWithEnv(title string, extraEnv []string, cmdArgs ...string) error {
	return t.crmActionWithOpts(title, extraEnv, nil, cmdArgs...)
}

func (t *Manager) crmActionWithOpts(title string, extraEnv []string, extraOpts []funcopt.O, cmdArgs ...string) error {
	cmdEnv := append([]string{}, extraEnv...)

	sessionID := xsession.NewSessionID()
	execID := xsession.NewExecID()
	orchestrationID := xsession.NewOrchestrationID(t.state.OrchestrationID)

	cmdEnv = append(
		cmdEnv,
		env.ActionOriginDaemonMonitor.Var(),
		execID.Var(),
		sessionID.Var(),
	)
	if v := orchestrationID.Var(); v != "" {
		// Only when this exec is a step of an orchestration. Naming one it is
		// not a step of would put an id in its logs that matches nothing.
		cmdEnv = append(cmdEnv, v)
	}

	// for tests
	if os.Getenv("OSVC_ROOT_PATH") != "" {
		cmdEnv = append(
			cmdEnv,
			"OSVC_ROOT_PATH="+os.Getenv("OSVC_ROOT_PATH"),
		)
	}

	// The lines of the exec carry its exec and session ids, not the ones
	// of the daemon: they are the ones "om daemon exec logs" shows of it.
	log := t.log.Attr("session_id", sessionID.String()).Attr("exec_id", execID.String())

	// A failed om says why on its stderr, which no terminal shows here: it
	// is logged with the failure, and said by the end of the exec.
	opts := []funcopt.O{
		command.WithName(cmdPath),
		command.WithArgs(cmdArgs),
		command.WithEnv(cmdEnv),
		command.WithLogger(log),
		command.WithErrorReason(),
	}
	cmd := command.New(append(opts, extraOpts...)...)
	if title != "" {
		log.Infof("-> exec %s", cmd)
	} else {
		log.Tracef("-> exec %s", cmd)
	}
	labels := []pubsub.Label{t.labelLocalhost, {"origin", "nmon"}}
	startTime := time.Now()
	t.publisher.Pub(&msgbus.Exec{
		Command:         cmd.String(),
		Node:            t.localhost,
		Origin:          "nmon",
		ExecID:          execID,
		SessionID:       sessionID,
		OrchestrationID: orchestrationID,
		StartedAt:       startTime,
		Title:           title,
	}, labels...)
	if err := cmd.Start(); err != nil {
		// The start of this exec was announced, so its end has to be too, or
		// it stays running in the exec store for as long as the store keeps
		// it. There is no exit status to report: it never ran.
		t.publisher.Pub(&msgbus.ExecFailed{
			Command:         cmd.String(),
			Duration:        time.Now().Sub(startTime),
			ErrS:            err.Error(),
			ExitCode:        -1,
			Node:            t.localhost,
			Origin:          "nmon",
			ExecID:          execID,
			SessionID:       sessionID,
			OrchestrationID: orchestrationID,
			Title:           title,
		}, labels...)
		log.Errorf("exec StartProcess: %s", err)
		return err
	}
	pid := cmd.Cmd().Process.Pid
	proc.Register(proc.T{Pid: pid, ExecID: execID.String()})
	err := cmd.Wait()
	proc.Unregister(pid)
	if err != nil {
		if reason := cmd.ErrorReason(); reason != "" {
			err = fmt.Errorf("%w: %s", err, reason)
		}
		duration := time.Now().Sub(startTime)
		t.publisher.Pub(&msgbus.ExecFailed{
			Command:         cmd.String(),
			Duration:        duration,
			ErrS:            err.Error(),
			ExitCode:        cmd.NormalizedExitCode(),
			Node:            t.localhost,
			Origin:          "nmon",
			ExecID:          execID,
			SessionID:       sessionID,
			OrchestrationID: orchestrationID,
			Title:           title,
		}, labels...)
		log.Errorf("failed %s: %s", cmd, err)
		return err
	}
	duration := time.Now().Sub(startTime)
	t.publisher.Pub(&msgbus.ExecSuccess{
		Command:         cmd.String(),
		Duration:        duration,
		ExitCode:        cmd.NormalizedExitCode(),
		Node:            t.localhost,
		Origin:          "nmon",
		ExecID:          execID,
		SessionID:       sessionID,
		OrchestrationID: orchestrationID,
		Title:           title,
	}, labels...)
	if title != "" {
		log.Infof("<- exec %s", cmd)
	} else {
		log.Tracef("<- exec %s", cmd)
	}
	return nil
}
