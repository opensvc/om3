package imon

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/opensvc/om3/v3/daemon/proc"

	"github.com/opensvc/om3/v3/core/env"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/priority"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/core/xerrors"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/daemon/runner"
	"github.com/opensvc/om3/v3/util/command"
	"github.com/opensvc/om3/v3/util/file"
	"github.com/opensvc/om3/v3/util/funcopt"
	"github.com/opensvc/om3/v3/util/pubsub"
	"github.com/opensvc/om3/v3/util/xsession"
)

var (
	cmdPath string

	// testCRMAction can be used to define alternate testCRMAction for tests
	testCRMAction func(title string, cmdArgs ...string) error

	// testQueueAction, set by a test, is told the state of the action the
	// monitor queues, instead of the action being run.
	testQueueAction func(newState, successState, errorState instance.MonitorState)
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

func (t *Manager) orchestrateAfterAction(state, newState instance.MonitorState) {
	select {
	case <-t.ctx.Done():
		return
	default:
	}
	t.cmdC <- cmdOrchestrate{state: state, newState: newState}
}

// runnerLabel names an action of the instance in the logs of the runner, as
// "svc1: start".
func (t *Manager) runnerLabel(what string) string {
	return t.path.String() + ": " + what
}

func (t *Manager) queueBoot() error {
	return runner.Run(t.instConfig.Priority, t.runnerLabel("boot"), func() error {
		return t.crmBoot()
	})
}

func (t *Manager) queueFreeze() error {
	return runner.Run(t.instConfig.Priority, t.runnerLabel("freeze"), func() error {
		return t.crmFreeze()
	})
}

// runStatus updates the CRM status for the manager based on the provided priority.
// If the manager is stateless, it publishes the instance status directly.
// Otherwise, it executes the status update through a priority-specific runner.
//
// An instance deleted has no status to evaluate: a refresh queued before the
// delete, run after it, would only find the object gone.
func (t *Manager) runStatus(prio priority.T) error {
	if t.instConfig.ActorConfig == nil {
		t.pubStatelessInstanceStatus()
		return nil
	}
	if !file.Exists(t.path.ConfigFile()) {
		t.log.Tracef("skip the status evaluation: the configuration file is deleted")
		return nil
	}
	return runner.Run(prio, t.runnerLabel("status"), func() error {
		return t.crmStatus()
	})

}

func (t *Manager) pubStatelessInstanceStatus() {
	instStatus := instance.Status{
		Avail:       status.NotApplicable,
		Optional:    status.NotApplicable,
		Overall:     status.NotApplicable,
		Provisioned: provisioned.NotApplicable,
		UpdatedAt:   time.Now(),
	}
	t.publisher.Pub(&msgbus.InstanceStatusPost{Path: t.path, Node: t.localhost, Value: instStatus}, t.pubLabels...)
}

// requestStatusRefresh requests the current status for a specific priority queue in a thread-safe manner.
// If the manager is stateless, it publishes the instance status directly.
// An instance being deleted, or deleted, is not refreshed: its configuration
// is going, and the status command would find no object.
func (t *Manager) requestStatusRefresh(prio priority.T) {
	if t.instConfig.ActorConfig == nil {
		t.pubStatelessInstanceStatus()
		return
	}
	if t.state.State.IsOneOf(instance.MonitorStateDeleteProgress, instance.MonitorStateDeleteSuccess) {
		t.log.Tracef("skip the status refresh: the instance is %s", t.state.State)
		return
	}

	select {
	case <-t.ctx.Done():
	case t.needStatusQ <- prio:
		t.statusQueued.Store(true)
	default:
		// skipped, there is already a pending request
	}
	return
}

func (t *Manager) queueResourceStartStandby(rids []string) error {
	return runner.Run(t.instConfig.Priority, t.runnerLabel("startstandby "+strings.Join(rids, ",")), func() error {
		return t.crmResourceStartStandby(rids)
	})
}

func (t *Manager) queueResourceStart(rids []string) error {
	return runner.Run(t.instConfig.Priority, t.runnerLabel("start "+strings.Join(rids, ",")), func() error {
		return t.crmResourceStart(rids)
	})
}

func (t *Manager) queueUnfreeze() error {
	return runner.Run(t.instConfig.Priority, t.runnerLabel("unfreeze"), func() error {
		return t.crmUnfreeze()
	})
}

// crmPGUpdate applies the process group caps of the configuration to the
// local instance.
func (t *Manager) crmPGUpdate() error {
	return t.crmAction("pg update", t.path.String(), "instance", "pg", "update")
}

func (t *Manager) crmBoot() error {
	return t.crmAction("boot", t.path.String(), "instance", "boot")
}

func (t *Manager) crmDelete() error {
	// The point of no return: the tombstone of the nodes not seen
	// running the orchestration is saved first, or nothing is deleted.
	if err := t.recordTombstone(); err != nil {
		t.log.Errorf("record the tombstone: %s", err)
		return err
	}
	t.publisher.Pub(&msgbus.InstanceConfigDeleting{
		Path: t.path,
		Node: t.localhost,
	}, t.pubLabels...)
	return t.crmAction("delete", t.path.String(), "instance", "delete")
}

func (t *Manager) crmFreeze() error {
	return t.crmAction("freeze", t.path.String(), "instance", "freeze")
}

func (t *Manager) crmProvisionNonLeader() error {
	args := []string{t.path.String(), "instance", "provision"}
	if t.provisionedOptions().Adopt {
		args = append(args, "--adopt")
	}
	return t.crmAction("provision non leader", args...)
}

func (t *Manager) crmProvisionLeader() error {
	args := []string{t.path.String(), "instance", "provision", "--leader"}
	if t.provisionedOptions().Adopt {
		args = append(args, "--adopt")
	}
	return t.crmAction("provision leader", args...)
}

func (t *Manager) crmProvisionPreflight() error {
	return t.crmAction("provision preflight", t.path.String(), "instance", "provision", "--preflight")
}

func (t *Manager) crmStartStandby() error {
	return t.crmAction("start", t.path.String(), "instance", "startstandby")
}

// crmResourceIngest ingests the resource files fetched from a peer: a step the
// monitor decided on by itself, of no orchestration, as the fetch it follows.
func (t *Manager) crmResourceIngest(rids []string) error {
	s := strings.Join(rids, ",")
	return t.crmMaintenanceAction("ingest", t.path.String(), "instance", "ingest", "--rid", s)
}

func (t *Manager) crmResourceStartStandby(rids []string) error {
	s := strings.Join(rids, ",")
	return t.crmRestartAction("start", t.path.String(), "instance", "startstandby", "--rid", s)
}

func (t *Manager) crmResourceStart(rids []string) error {
	s := strings.Join(rids, ",")
	return t.crmRestartAction("start", t.path.String(), "instance", "start", "--rid", s)
}

// crmRestartAction runs a restart of resources, a maintenance action marked
// as a restart: the start of a resource reserving its devices does not
// preempt a reservation another node holds then, as the start of a takeover
// does.
func (t *Manager) crmRestartAction(title string, cmdArgs ...string) error {
	if testCRMAction != nil {
		return testCRMAction(title, cmdArgs...)
	}
	_, err := t.crmActionWithEnv(uuid.Nil, title, nil, []string{env.ResourceRestartVar + "=true"}, cmdArgs...)
	return err
}

// crmResizeStage grows one stage of the chain, and answers the exit code it
// grew it with.
//
// A node that does not hold the object up asks for the stages below the one
// holding the head, and is told there is no stage of that number to run here
// when it reaches it. That is how it learns it is done, the number of stages
// being read from the chain and known only to the node walking it.
//
// That answer is asked for, so it is not a failure: the exec is not reported
// failed, and the exit code is not logged as an error. It comes back as the
// exit code instead, which is what tells it from a stage that grew.
func (t *Manager) crmResizeStage(stage int) (int, error) {
	title := fmt.Sprintf("resize stage %d", stage)
	args := []string{t.path.String(), "instance", "resize", "--stage", strconv.Itoa(stage)}
	if !t.isResizeLeader() {
		args = append(args, "--skip-head-stage")
	}
	if testCRMAction != nil {
		return 0, testCRMAction(title, args...)
	}
	return t.crmDefaultAction(t.state.OrchestrationID, title, []int{xerrors.ExitCodeResizeNoSuchStage}, args...)
}

func (t *Manager) crmShutdown() error {
	return t.crmAction("shutdown", t.path.String(), "instance", "shutdown")
}

func (t *Manager) crmStart() error {
	return t.crmAction("start", t.path.String(), "instance", "start")
}

// crmStatus evaluates the status of the local instance. The object found
// deleted, its configuration removed while the command ran, is an answer: no
// status to post, and no failure.
func (t *Manager) crmStatus() error {
	args := []string{t.path.String(), "instance", "status", "-r"}
	if testCRMAction != nil {
		return testCRMAction("status", args...)
	}
	_, err := t.crmDefaultAction(t.state.OrchestrationID, "status", []int{xerrors.ExitCodeObjectNotFound}, args...)
	return err
}

func (t *Manager) crmStonith(nodename string) error {
	return t.crmAction("stonith", "node", "stonith", "--node", nodename)
}

func (t *Manager) crmStopMoveToFunc(dst string) func() error {
	return func() error {
		return t.crmStopMoveTo(dst)
	}
}

func (t *Manager) crmStopMoveTo(dst string) error {
	return t.crmAction("stop", t.stopArgs("--move-to", dst)...)
}

func (t *Manager) crmStop() error {
	return t.crmActionDisabledOk("stop", t.stopArgs()...)
}

// crmStopSyncToFunc stops the instance of a switch source, its sync
// resources sent to the destination once it is stopped, before the
// destination starts on its copy of the data.
func (t *Manager) crmStopSyncToFunc(dst []string) func() error {
	return func() error {
		return t.crmAction("stop", t.stopArgs("--sync-to", strings.Join(dst, ","))...)
	}
}

// stopArgs is the arguments of the instance stop command, the syncs running
// interrupted when the orchestration asks it.
func (t *Manager) stopArgs(extra ...string) []string {
	args := append([]string{t.path.String(), "instance", "stop"}, extra...)
	if t.interruptSyncsAsked() {
		args = append(args, "--interrupt-syncs")
	}
	return args
}

func (t *Manager) crmUnfreeze() error {
	return t.crmAction("unfreeze", t.path.String(), "instance", "unfreeze")
}

func (t *Manager) crmUnprovisionNonLeader() error {
	return t.crmActionDisabledOk("unprovision non leader", t.path.String(), "instance", "unprovision")
}

func (t *Manager) crmUnprovisionLeader() error {
	return t.crmActionDisabledOk("unprovision leader", t.path.String(), "instance", "unprovision", "--leader")
}

// crmActionDisabledOk is crmAction for an action a disabled instance has
// nothing to do for, as a stop or an unprovision: its exit code saying so is
// the end of the action, as a purge of the disabled object goes on to its
// delete. The unprovision of a disabled instance with resources provisioned
// fails, with another code.
func (t *Manager) crmActionDisabledOk(title string, cmdArgs ...string) error {
	if testCRMAction != nil {
		return testCRMAction(title, cmdArgs...)
	}
	_, err := t.crmDefaultAction(t.state.OrchestrationID, title, []int{xerrors.ExitCodeInstanceDisabled}, cmdArgs...)
	return err
}

// crmAction forks a crm command as a step of the orchestration the monitor is
// running, when it is running one.
func (t *Manager) crmAction(title string, cmdArgs ...string) error {
	if testCRMAction != nil {
		return testCRMAction(title, cmdArgs...)
	}
	_, err := t.crmDefaultAction(t.state.OrchestrationID, title, nil, cmdArgs...)
	return err
}

// crmMaintenanceAction forks a crm command the monitor decided on by itself,
// which is a step of no orchestration even while one is running.
//
// Restarting a resource is the monitor holding the local expect it was already
// given, not a target state anyone asked for: there is no requester, no id
// handed out and no end to converge on. The monitor can only restart while the
// instance is idle or has failed to start or stop, and an orchestration is in
// flight on every node of the object throughout - including the nodes it asks
// nothing of - so reading the id off the state would tag a restart with an
// orchestration it had no part in.
func (t *Manager) crmMaintenanceAction(title string, cmdArgs ...string) error {
	if testCRMAction != nil {
		return testCRMAction(title, cmdArgs...)
	}
	_, err := t.crmDefaultAction(uuid.Nil, title, nil, cmdArgs...)
	return err
}

// crmDefaultAction forks a crm command and answers the exit code it ended on.
//
// expectExitCodes are the non-zero exit codes the caller asked the command a
// question it answers with. They end the exec the way a zero does: reported
// succeeded, logged as an ordinary end, and answered as the code they are.
func (t *Manager) crmDefaultAction(orchestration uuid.UUID, title string, expectExitCodes []int, cmdArgs ...string) (int, error) {
	return t.crmActionWithEnv(orchestration, title, expectExitCodes, nil, cmdArgs...)
}

// crmActionWithEnv is crmDefaultAction with the variables of extraEnv set in
// the environment of the command.
func (t *Manager) crmActionWithEnv(orchestration uuid.UUID, title string, expectExitCodes []int, extraEnv []string, cmdArgs ...string) (int, error) {
	sessionID := xsession.NewSessionID()
	execID := xsession.NewExecID()
	orchestrationID := xsession.NewOrchestrationID(orchestration)

	cmdEnv := []string{
		env.ActionOriginDaemonMonitor.Var(),
		execID.Var(),
		sessionID.Var(),
	}
	cmdEnv = append(cmdEnv, extraEnv...)
	if v := orchestrationID.Var(); v != "" {
		// Only when this exec is a step of an orchestration. Naming one it is
		// not a step of would put an id in its logs that matches nothing.
		cmdEnv = append(cmdEnv, v)
	}

	// The lines of the exec carry its exec and session ids, not the ones
	// of the daemon: they are the ones "om daemon exec logs" shows of it.
	execLog := t.log.Attr("session_id", sessionID.String()).Attr("exec_id", execID.String())
	stateLog := t.loggerWithState().Attr("session_id", sessionID.String()).Attr("exec_id", execID.String())

	// The error the command ends on is the last line it writes as one: an
	// exit code alone says it failed, not why, which an orchestration
	// failing on every node has to say where it is followed.
	cmdOptions := []funcopt.O{
		command.WithName(cmdPath),
		command.WithArgs(cmdArgs),
		command.WithLogger(execLog),
		command.WithVarEnv(cmdEnv...),
		command.WithErrorReason(),
	}
	if len(expectExitCodes) > 0 {
		cmdOptions = append(cmdOptions, command.WithIgnoredExitCodes(append([]int{0}, expectExitCodes...)...))
	}
	cmd := command.New(cmdOptions...)
	labels := append(t.pubLabels, pubsub.Label{"origin", "imon"})
	if title != "" {
		stateLog.Infof("-> exec %s", append([]string{cmdPath}, cmdArgs...))
	} else {
		stateLog.Tracef("-> exec %s", append([]string{cmdPath}, cmdArgs...))
	}
	startTime := time.Now()
	t.publisher.Pub(&msgbus.Exec{
		Command:         cmd.String(),
		Node:            t.localhost,
		Origin:          "imon",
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
			Origin:          "imon",
			ExecID:          execID,
			SessionID:       sessionID,
			OrchestrationID: orchestrationID,
			Title:           title,
		}, labels...)
		stateLog.Errorf("exec StartProcess: %s", err)
		return -1, err
	}
	pid := cmd.Cmd().Process.Pid
	proc.Register(proc.T{Pid: pid, ExecID: execID.String()})
	err := cmd.Wait()
	proc.Unregister(pid)
	if reason := cmd.ErrorReason(); err != nil && reason != "" {
		err = fmt.Errorf("%w: %s", err, reason)
	}
	if err != nil {
		duration := time.Now().Sub(startTime)
		t.publisher.Pub(&msgbus.ExecFailed{
			Command:         cmd.String(),
			Duration:        duration,
			ErrS:            err.Error(),
			ExitCode:        cmd.NormalizedExitCode(),
			Node:            t.localhost,
			Origin:          "imon",
			ExecID:          execID,
			SessionID:       sessionID,
			OrchestrationID: orchestrationID,
			Title:           title,
		}, labels...)
		stateLog.Errorf("<- exec %s: %s", append([]string{cmdPath}, cmdArgs...), err)
		return cmd.NormalizedExitCode(), err
	}
	duration := time.Now().Sub(startTime)
	t.publisher.Pub(&msgbus.ExecSuccess{
		Command:         cmd.String(),
		Duration:        duration,
		ExitCode:        cmd.NormalizedExitCode(),
		Node:            t.localhost,
		Origin:          "imon",
		ExecID:          execID,
		SessionID:       sessionID,
		OrchestrationID: orchestrationID,
		Title:           title,
	}, labels...)
	if title != "" {
		stateLog.Infof("<- exec %s", append([]string{cmdPath}, cmdArgs...))
	} else {
		stateLog.Tracef("<- exec %s", append([]string{cmdPath}, cmdArgs...))
	}
	return cmd.NormalizedExitCode(), nil
}
