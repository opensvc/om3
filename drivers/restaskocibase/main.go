package restaskocibase

// TODO
// * snooze
// * status.json rewrite after lock acquire

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/drivers/rescontainerocibase"
	"github.com/opensvc/om3/v3/drivers/restask"
	"github.com/opensvc/om3/v3/drivers/shared/netwarden"
	"github.com/opensvc/om3/v3/util/pg"
	"github.com/opensvc/om3/v3/util/runfiles"
	"github.com/opensvc/om3/v3/util/signalrelay"
	"github.com/opensvc/om3/v3/util/ulimit"
	"github.com/opensvc/om3/v3/util/xsession"
)

type (
	// T is the driver structure.
	T struct {
		restask.BaseTask
		resource.SCSIPersistentReservation
		Detach          bool           `json:"detach"`
		PG              pg.Config      `json:"pg"`
		Path            naming.Path    `json:"path"`
		ObjectID        uuid.UUID      `json:"object_id"`
		SCSIReserv      bool           `json:"scsireserv"`
		PromoteRW       bool           `json:"promote_rw"`
		NoPreemptAbort  bool           `json:"no_preempt_abort"`
		OsvcRootPath    string         `json:"osvc_root_path"`
		GuestOS         string         `json:"guest_os"`
		Name            string         `json:"name"`
		Nodes           []string       `json:"nodes"`
		Hostname        string         `json:"hostname"`
		Image           string         `json:"image"`
		ImagePullPolicy string         `json:"image_pull_policy"`
		CWD             string         `json:"cwd"`
		User            string         `json:"user"`
		Command         []string       `json:"command"`
		DNS             []string       `json:"dns"`
		DNSExtra        []string       `json:"dns_extra"`
		DNSSearch       []string       `json:"dns_search"`
		RunArgs         []string       `json:"run_args"`
		Entrypoint      []string       `json:"entrypoint"`
		Remove          bool           `json:"remove"`
		Privileged      bool           `json:"privileged"`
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
		Sysctl          []string       `json:"sysctl"`
		Limit           ulimit.Config  `json:"limit"`
		CapAdd          []string       `json:"cap_add"`
		CapDrop         []string       `json:"cap_drop"`
		StopTimeout     *time.Duration `json:"stop_timeout"`
		RegistryCreds   string         `json:"registry_creds"`
		Registry        string         `json:"registry"`
		PullTimeout     *time.Duration `json:"pull_timeout"`
		Timeout         *time.Duration `json:"timeout"`

		// Net are the rules of net_rules filtering the network
		// of the container of a run.
		Net netwarden.T `json:"net"`

		containerDetachedGetter ContainerDetachedGetter

		// runName is the name of the container of the run in progress,
		// when it has one of its own, see RunContainerName.
		runName string
	}

	ContainerDetachedGetter interface {
		GetContainerDetached() ContainerTasker
	}

	pgApplier interface {
		ApplyPG(context.Context) error
	}

	ContainerTasker interface {
		Start(context.Context) error
		Stop(context.Context) error
		RemoveContainer(context.Context) error
		ContainerInspectRefresh(context.Context) (rescontainerocibase.Inspecter, error)
		Signal(context.Context, syscall.Signal) error
		LabeledContainerNames(context.Context) ([]string, error)
		RunningLabeledContainerNames(context.Context) ([]string, error)
	}
)

// RunContainerName returns the name of the task container: the name keyword,
// or the name of the resource container when empty. A task running several
// runs at once, max_parallel > 1, has a container per run, named after the
// exec id of the run: <name>.<exec id>.
func (t *T) RunContainerName() string {
	if t.runName != "" {
		return t.runName
	}
	return t.Name
}

// parallelRuns says the runs of the task have a container each.
func (t *T) parallelRuns() bool {
	return t.MaxParallel > 1
}

func (t *T) SetContainerGetter(c ContainerDetachedGetter) {
	t.containerDetachedGetter = c
}

// netDriver returns the container of a run as what takes the network rules
// of the task, nil when it takes none.
func (t *T) netDriver() netwarden.Driver {
	if t.containerDetachedGetter == nil {
		return nil
	}
	d, _ := t.containerDetachedGetter.GetContainerDetached().(netwarden.Driver)
	return d
}

// NetRules implements netwarden.Driver, for the container of a run in
// progress, which the slice of the task holds.
func (t *T) NetRules() (netwarden.T, netwarden.Target) {
	if d := t.netDriver(); d != nil {
		return d.NetRules()
	}
	return t.Net, netwarden.Target{Path: t.Path, PG: t.GetPG(), VarDir: t.VarDir, Log: t.Log()}
}

// NetLiveIssue implements netwarden.Driver, as the container of a run
// answers it.
func (t *T) NetLiveIssue(ctx context.Context) error {
	if d := t.netDriver(); d != nil {
		return d.NetLiveIssue(ctx)
	}
	return fmt.Errorf("the task has no container to filter")
}

func (t *T) Run(ctx context.Context) error {
	return t.RunIfCounting(ctx, t.leftRunContainersCleaning, t.lockedRun)
}

// Status says the run containers the ended runs left running, which count
// as runs of the task, beside the status of the base task.
func (t *T) Status(ctx context.Context) status.T {
	left, err := t.leftRunContainers(ctx)
	if err != nil {
		t.StatusLog().Info("list the run containers: %s", err)
	} else if len(left) > 0 {
		t.StatusLog().Warn("%d run containers left running by ended runs, stop the task to stop them: %s", len(left), strings.Join(left, ", "))
	}
	return t.BaseTask.StatusCounting(ctx, len(left))
}

// runContainersDir is where each run of a task running several at once
// says the container it has, in a run file: the name of the container, kept
// from before the container starts until the run removed it or returned.
func (t *T) runContainersDir() runfiles.Dir {
	return runfiles.Dir{
		Path: filepath.Join(t.VarDir(), "run_containers"),
		Log:  t.Log(),
	}
}

// leftRunContainersCleaning is leftRunContainers for the run, which holds
// the lock of the task: it drops the run files of the dead runs first.
func (t *T) leftRunContainersCleaning(ctx context.Context) ([]string, error) {
	if !t.parallelRuns() {
		return nil, nil
	}
	if _, err := t.runContainersDir().CountAndClean(); err != nil {
		return nil, err
	}
	return t.leftRunContainers(ctx)
}

// leftRunContainers returns the names of the run containers that run and
// that no run in progress has: those of a run that timed out and could not
// stop its container, or of a run that was killed. The max_parallel of the
// task counts them, as no run file does. A task running one run at a time
// has none: its container has a fixed name, which the run looks at.
//
// A run says its container before it starts it, and until it removed it, so
// a container running is either said or left. One seen running then not
// said may be one its run removed in between: the containers are listed
// again, and the ones left are those still running.
func (t *T) leftRunContainers(ctx context.Context) ([]string, error) {
	if !t.parallelRuns() || t.containerDetachedGetter == nil {
		return nil, nil
	}
	base := t.containerDetachedGetter.GetContainerDetached()
	if base == nil {
		return nil, nil
	}
	names, err := base.RunningLabeledContainerNames(ctx)
	if err != nil || len(names) == 0 {
		return nil, err
	}
	runs, err := t.runContainersDir().List()
	if err != nil {
		return nil, err
	}
	said := make(map[string]bool)
	for _, run := range runs {
		said[string(run.Content)] = true
	}
	notSaid := make(map[string]bool)
	for _, name := range names {
		if !said[name] {
			notSaid[name] = true
		}
	}
	if len(notSaid) == 0 {
		return nil, nil
	}
	names, err = base.RunningLabeledContainerNames(ctx)
	if err != nil {
		return nil, err
	}
	var left []string
	for _, name := range names {
		if notSaid[name] {
			left = append(left, name)
		}
	}
	return left, nil
}

// Stop stops the containers of the runs, then forgets the last run, as
// the base task does.
func (t *T) Stop(ctx context.Context) error {
	if err := t.stopContainers(ctx); err != nil {
		return err
	}
	return t.BaseTask.Stop(ctx)
}

// UnprovisionStop stops the runs of the task, given stop_timeout to end,
// each stopping its container, then the containers left, then forgets the
// last run.
func (t *T) UnprovisionStop(ctx context.Context, leader bool) error {
	if err := t.StopRuns(ctx, t.StopTimeout); err != nil {
		return err
	}
	return t.Stop(ctx)
}

func (t *T) stopContainers(ctx context.Context) error {
	if t.parallelRuns() {
		return t.stopRuns(ctx)
	}
	container := t.containerDetachedGetter.GetContainerDetached()

	if container == nil {
		t.Log().Tracef("stop container skipped: container is absent")
		return nil
	}

	if err := container.Stop(ctx); err != nil {
		t.Log().Errorf("stop: %s", err)
		return err
	}

	return nil
}

// stopRuns stops the containers of the runs of a task running several at
// once, found by the label of the resource.
func (t *T) stopRuns(ctx context.Context) error {
	base := t.containerDetachedGetter.GetContainerDetached()
	if base == nil {
		return nil
	}
	names, err := base.LabeledContainerNames(ctx)
	if err != nil {
		return fmt.Errorf("list the run containers: %w", err)
	}
	var errs error
	for _, name := range names {
		t.runName = name
		if c := t.containerDetachedGetter.GetContainerDetached(); c != nil {
			if err := c.Stop(ctx); err != nil {
				errs = errors.Join(errs, fmt.Errorf("stop %s: %w", name, err))
			}
		}
	}
	t.runName = ""
	return errs
}

func (t *T) lockedRun(ctx context.Context) (err error) {
	if t.parallelRuns() {
		// Each run has a container of its own: kept, they would pile
		// up, one per run.
		if !t.Remove {
			return fmt.Errorf("max_parallel %d needs rm = true: each run has a container of its own, which a run would leave behind", t.MaxParallel)
		}
		base := rescontainerocibase.ContainerNameOf(t.Name, t.Path, t.ResourceID.String())
		t.runName = base + "." + xsession.ExecID().String()
		defer func() { t.runName = "" }()
	}
	if err := t.RunInstall(ctx); err != nil {
		return err
	}
	container := t.containerDetachedGetter.GetContainerDetached()

	if container == nil {
		return fmt.Errorf("unable to get task container")
	}

	// A container running is another run's, or one a run left behind:
	// starting it would start nothing, and counting it a run, its exit
	// code read while it runs, would count a run that did nothing.
	if inspect, err := container.ContainerInspectRefresh(ctx); err == nil && inspect != nil && inspect.Running() {
		return fmt.Errorf("the task is already running, in container %s", rescontainerocibase.ContainerNameOf(t.RunContainerName(), t.Path, t.ResourceID.String()))
	}
	if t.parallelRuns() {
		// The run says its container, so the next runs do not count it
		// as one left running, until its removal below was tried: a
		// container it could not remove, as one still running, is one
		// the run leaves, counted from then on.
		runContainers := t.runContainersDir()
		if err := runContainers.Create([]byte(t.runName)); err != nil {
			return fmt.Errorf("say the run container %s: %w", t.runName, err)
		}
		defer func() {
			if err := runContainers.Remove(); err != nil {
				t.Log().Warnf("forget the run container %s: %s", t.runName, err)
			}
		}()
		// The container of the run goes with it, whatever its end.
		defer func() {
			if err := container.RemoveContainer(ctx); err != nil {
				t.Log().Warnf("remove the run container %s: %s", t.RunContainerName(), err)
			}
		}()
	}

	// A run is not a start, so the action applies no group before it, and
	// the engine placed the container in a group made for it, uncapped: the
	// pg keywords of a task capped nothing. The driver applies them, and
	// through the driver rather than this base, which a podman task
	// overrides to place a rootless container's groups where podman puts
	// it.
	if i, ok := t.containerDetachedGetter.(pgApplier); ok {
		if err := i.ApplyPG(ctx); err != nil {
			return fmt.Errorf("apply pg: %w", err)
		}
	}

	// A signal the run receives, as the kill of its exec by the daemon
	// sends, stops the container as a stop does: the signal of the stop,
	// then a kill once its timeout expired, as a container whose first
	// process ignores the signal would run on. The run then ends as the
	// container did.
	if c, unsubscribe := signalrelay.Subscribe(ctx); c != nil {
		done := make(chan struct{})
		defer close(done)
		defer unsubscribe()
		go func() {
			select {
			case sig := <-c:
				t.Log().Infof("stop the container on signal %s", sig)
				if err := container.Stop(ctx); err != nil {
					t.Log().Warnf("stop the container on signal %s: %s", sig, err)
				}
			case <-done:
			}
		}()
	}

	startedAt := time.Now()
	startErr := container.Start(ctx)

	// TODO: handle detach = true ?

	if startErr != nil && signalrelay.Received(ctx) == nil && (errors.Is(startErr, context.DeadlineExceeded) || ctx.Err() != nil) {
		// The run timed out, or its action ended: the engine client
		// was killed, and the container runs on. It is stopped, as on
		// a signal, and the run ends killed, as the one of a host task
		// that timed out does.
		if wasRunning, stopErr := t.stopTimedOutRun(ctx, container); wasRunning {
			if err := t.WriteLastRun(128 + int(syscall.SIGKILL)); err != nil {
				t.Log().Errorf("write last run: %s", err)
			}
			if stopErr != nil {
				// The run timed out, and failed, its container left
				// running: the next run is refused as long as it is.
				name := rescontainerocibase.ContainerNameOf(t.RunContainerName(), t.Path, t.ResourceID.String())
				return fmt.Errorf("the container %s still runs, its stop on timeout failed: %w: %w", name, stopErr, startErr)
			}
			return fmt.Errorf("the container was stopped on timeout: %w", startErr)
		}
	}

	inspect, err := container.ContainerInspectRefresh(ctx)
	if err != nil {
		if startErr != nil {
			return fmt.Errorf("inspect error: %w after a start error: %w", err, startErr)
		}
		return err
	}

	if inspect == nil {
		if sig, ok := signalrelay.Received(ctx).(syscall.Signal); ok {
			// The stop on the signal removed the container: the
			// run ended as the signal made it, 128 + the signal, as a
			// host task ended by it reports.
			if err := t.WriteLastRun(128 + int(sig)); err != nil {
				t.Log().Errorf("write last run: %s", err)
			}
			return fmt.Errorf("the container was stopped on signal %s", sig)
		}
		err := fmt.Errorf("unable to inspect task container to retrieve its exit code")
		if startErr != nil {
			return fmt.Errorf("inspect error: %w after a start error: %w", err, startErr)
		}
		return err
	}
	if startErr != nil && inspect.Running() {
		// The engine client ended and the container did not: it has
		// no exit code yet, and the 0 the engine reports of a running
		// container is not the one of the run.
		return fmt.Errorf("the container still runs after a start error: %w", startErr)
	}
	exitCode := inspect.ExitCode()
	if t.LogOutputs {
		t.logRunOutput(ctx, container, startedAt)
	}
	if err := t.WriteLastRun(exitCode); err != nil {
		t.Log().Errorf("write last run: %s", err)
		return err
	}
	if s, err := t.BaseTask.ExitCodeToStatus(exitCode); err != nil {
		return err
	} else if s != status.Up {
		return fmt.Errorf("command exited with code %d", exitCode)
	}
	if t.Remove && !t.parallelRuns() {
		if err := container.RemoveContainer(ctx); err != nil {
			return fmt.Errorf("remove container: %w", err)
		}
	}
	return nil
}

// defaultTimedOutStopTimeout is the time the engine gives a container to
// stop when the task sets no stop_timeout, and timedOutStopGrace the time
// the stop is given beyond it, to kill and remove the container.
const (
	defaultTimedOutStopTimeout = 10 * time.Second
	timedOutStopGrace          = 30 * time.Second
)

// stopTimedOutRun stops the container of a run that timed out, if it runs,
// and says if it did, and the error of a stop that left it running. The
// context of the run is done or about to be: the stop has its own, bound
// by the stop_timeout of the task and a grace period, as the rollback of a
// start that timed out has.
//
// A stop that failed is one that left the container running when the
// engine says so, or says nothing: a stop failing once the container is
// stopped, as on its removal, stopped the run.
func (t *T) stopTimedOutRun(ctx context.Context, container ContainerTasker) (bool, error) {
	d := defaultTimedOutStopTimeout
	if t.StopTimeout != nil && *t.StopTimeout > 0 {
		d = *t.StopTimeout
	}
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), d+timedOutStopGrace)
	defer cancel()
	inspect, err := container.ContainerInspectRefresh(stopCtx)
	if err != nil || inspect == nil || !inspect.Running() {
		return false, nil
	}
	t.Log().Infof("stop the container of the run that timed out")
	stopErr := container.Stop(stopCtx)
	if stopErr == nil {
		return true, nil
	}
	t.Log().Errorf("stop the container of the run that timed out: %s", stopErr)
	// The stop may have used its context up: the container is looked
	// at with one of its own.
	inspectCtx, cancelInspect := context.WithTimeout(context.WithoutCancel(ctx), timedOutStopGrace)
	defer cancelInspect()
	if inspect, err := container.ContainerInspectRefresh(inspectCtx); err == nil && (inspect == nil || !inspect.Running()) {
		return true, nil
	}
	return true, stopErr
}

// logRunOutput logs what the container wrote during the run started at
// startedAt, read from its logs, as a host task logs its command output: the
// stdout lines at info level, the stderr ones at warn level. The run output
// is read from the logs rather than as it comes, so a run of a kept
// container, started rather than run, is logged as the run creating it is.
func (t *T) logRunOutput(ctx context.Context, container ContainerTasker, startedAt time.Time) {
	i, ok := container.(interface {
		LogsSince(context.Context, time.Time, func(string), func(string)) error
	})
	if !ok {
		return
	}
	err := i.LogsSince(ctx, startedAt,
		func(s string) {
			t.Log().Attr("out", s).Infof("stdout: %s", s)
		},
		func(s string) {
			t.Log().Attr("err", s).Warnf("stderr: %s", s)
		},
	)
	if err != nil {
		t.Log().Warnf("read the run output from the container logs: %s", err)
	}
}

func (t *T) Kill(ctx context.Context) error {
	container := t.containerDetachedGetter.GetContainerDetached()
	return container.Signal(ctx, syscall.SIGKILL)
}

func (t *T) running(ctx context.Context) bool {
	c := t.containerDetachedGetter.GetContainerDetached()
	inspect, err := c.ContainerInspectRefresh(ctx)
	if err != nil || inspect == nil {
		return false
	}
	return inspect.Running()
}

// Label returns a formatted short description of the Resource
func (t *T) Label(_ context.Context) string {
	return ""
}
