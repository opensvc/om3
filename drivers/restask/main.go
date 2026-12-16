package restask

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/mattn/go-isatty"

	"github.com/opensvc/om3/v3/core/actioncontext"
	"github.com/opensvc/om3/v3/core/env"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/util/confirmation"
	"github.com/opensvc/om3/v3/util/proc"
	"github.com/opensvc/om3/v3/util/retcodes"
	"github.com/opensvc/om3/v3/util/runfiles"
	"github.com/opensvc/om3/v3/util/xsession"
)

const (
	lockName = "run.lock"
)

type (
	BaseTask struct {
		resource.T
		Check        string
		Confirmation bool
		Install      []string
		LogOutputs   bool
		MaxParallel  int
		On           []string
		Pace         string
		OnErrorCmd   string
		RetCodes     string
		RunTimeout   *time.Duration
		Schedule     string
		Snooze       *time.Duration
	}

	LastRun struct {
		At        time.Time `json:"at"`
		ExitCode  int       `json:"exitcode"`
		SessionID uuid.UUID `json:"session_id"`

		// ObjectID is the id of the object whose run this is: a run
		// ending after its object was deleted writes in the var dir of
		// the object recreated under the name, which this tells apart.
		ObjectID uuid.UUID `json:"object_id,omitempty"`
	}
)

// RunTimeLimit returns how long a run may last: run_timeout, which takes
// precedence, or the timeout of the driver, and zero for no limit.
func (t *BaseTask) RunTimeLimit(timeout *time.Duration) time.Duration {
	switch {
	case t.RunTimeout != nil:
		return *t.RunTimeout
	case timeout != nil:
		return *timeout
	default:
		return 0
	}
}

func (t *BaseTask) ScheduleOptions() resource.ScheduleOptions {
	return resource.ScheduleOptions{
		Action:              "run",
		MaxParallel:         t.MaxParallel,
		Option:              "schedule",
		Base:                "",
		Require:             t.RunRequires,
		RequireConfirmation: t.Confirmation,
		RequireProvisioned:  true,
		RequireCollector:    false,
		RunDir:              filepath.Join(t.VarDir(), "run"),
		On:                  t.On,
		Pace:                t.Pace,
		Log:                 t.LogOutputs,
	}
}

// notifyRunDone is a noop here as for now the daemon api has no support for
// POST /run_done, and may not need one.
func (t *BaseTask) notifyRunDone() error {
	return nil
}

func (t *BaseTask) handleConfirmation(ctx context.Context) error {
	if !t.Confirmation {
		return nil
	}
	if actioncontext.IsConfirm(ctx) {
		t.Log().Infof("run confirmed by --confirm command line option")
		return nil
	}
	if actioncontext.IsCron(ctx) {
		// as set by the daemon scheduler subsystem
		return fmt.Errorf("run aborted (--cron)")
	}
	if !isatty.IsTerminal(os.Stdin.Fd()) {
		return fmt.Errorf("run aborted (stdin is not a tty)")
	}
	description := fmt.Sprintf(`The resource %s requires a run confirmation.
Please make sure you fully understand its role and effects before confirming the run.
Enter "yes" if you really want to run.`, t.RID())
	s, err := confirmation.ReadLn(description, time.Second*30)
	if err != nil {
		return fmt.Errorf("read confirmation: %w", err)
	}
	if s == "yes" {
		t.Log().Infof("run confirmed interactively")
		return nil
	}
	return fmt.Errorf("run aborted")
}

func (t *BaseTask) lastRunFile() string {
	return filepath.Join(t.VarDir(), "last_run")
}

func (t *BaseTask) lastRunRetcodeFile() string {
	return filepath.Join(t.VarDir(), "last_run_retcode")
}

// Provisioned returns NotApplicable: a task has nothing to provision.
func (t *BaseTask) Provisioned(ctx context.Context) (provisioned.T, error) {
	return provisioned.NotApplicable, nil
}

func (t *BaseTask) StatusInfo(ctx context.Context) map[string]any {
	m := make(map[string]any)
	if lastRun := t.readLastRun(); lastRun != nil {
		m["last_run_exitcode"] = lastRun.ExitCode
		m["last_run_at"] = lastRun.At
		m["last_run_session_id"] = lastRun.SessionID
	}
	return m
}

func (t *BaseTask) statusLastRunWarn(ctx context.Context) status.T {
	if err := resource.StatusCheckRequires(ctx, actioncontext.Run.Name, t); err != nil {
		t.StatusLog().Info("requirements not met")
		return status.NotApplicable
	}
	if lastRun := t.readLastRun(); lastRun == nil {
		t.StatusLog().Info("never run")
		return status.NotApplicable
	} else {
		s, err := t.ExitCodeToStatus(lastRun.ExitCode)
		if err != nil {
			t.StatusLog().Info("%s", err)
		}
		if s != status.Up {
			t.StatusLog().Warn("last run failed (%d)", lastRun.ExitCode)
		}
		return status.NotApplicable
	}
}

func (t *BaseTask) statusLastRun(ctx context.Context) status.T {
	if err := resource.StatusCheckRequires(ctx, actioncontext.Run.Name, t); err != nil {
		t.StatusLog().Info("requirements not met")
		return status.NotApplicable
	}
	if lastRun := t.readLastRun(); lastRun == nil {
		t.StatusLog().Info("never run")
		return status.NotApplicable
	} else {
		s, err := t.ExitCodeToStatus(lastRun.ExitCode)
		if err != nil {
			t.StatusLog().Info("%s", err)
		}
		if s != status.Up {
			t.StatusLog().Info("last run failed (%d)", lastRun.ExitCode)
		}
		return s
	}
}

func (t *BaseTask) readLastRunAt() (time.Time, error) {
	p := t.lastRunRetcodeFile()
	if stat, err := os.Stat(p); err != nil {
		return time.Time{}, err
	} else {
		return stat.ModTime(), nil
	}
}

func (t *BaseTask) readLastRunRetcode() (int, error) {
	p := t.lastRunRetcodeFile()
	if b, err := os.ReadFile(p); err != nil {
		return 0, err
	} else {
		return strconv.Atoi(strings.TrimSpace(string(b)))
	}
}

func (t *BaseTask) readLastRun() *LastRun {
	if lastRun, err := t.readLastRunV2(); err == nil {
		if id := t.objectID(); lastRun.ObjectID != uuid.Nil && id != uuid.Nil && lastRun.ObjectID != id {
			// The run of another object of the name, deleted.
			return nil
		}
		return lastRun
	}
	if lastRun, err := t.readLastRunV1(); err == nil {
		return lastRun
	}
	return nil
}

func (t *BaseTask) readLastRunV1() (*LastRun, error) {
	var lastRun LastRun
	ret, err := t.readLastRunRetcode()
	if err != nil {
		return nil, err
	}
	lastRun.ExitCode = ret

	at, err := t.readLastRunAt()
	if err != nil {
		return nil, err
	}
	lastRun.At = at

	return &lastRun, nil
}

func (t *BaseTask) readLastRunV2() (*LastRun, error) {
	var lastRun LastRun
	b, err := os.ReadFile(t.lastRunFile())
	if err != nil {
		return nil, err
	}
	err = json.Unmarshal(b, &lastRun)
	if err != nil {
		return nil, err
	}
	return &lastRun, nil
}

// Stop forgets the last run, as v2 did: the check=last_run status of a
// task stopped with its instance would keep the outcome of a run, up, while
// the instance is down. A stop of the task alone, by --rid, forgets it too:
// it is the stop of the resource.
func (t *BaseTask) Stop(ctx context.Context) error {
	return t.removeLastRun()
}

// Boot forgets the last run, as the stop does: the node booted, the
// instance is not started.
func (t *BaseTask) Boot(ctx context.Context) error {
	return t.removeLastRun()
}

// UnprovisionStop stops the runs of the task, then forgets the last run: an
// unprovision, as the one of a purge, leaves no run behind, whose end would
// write its result in a var dir deleted, or in the one of an object
// recreated under the name. A stop leaves the runs alone, as in v2.
func (t *BaseTask) UnprovisionStop(ctx context.Context, leader bool) error {
	if err := t.StopRuns(ctx, nil); err != nil {
		return err
	}
	return t.Stop(ctx)
}

// defaultRunsStopTimeout is the time the runs of a task are given to end
// once signaled, when the task sets no stop_timeout.
const defaultRunsStopTimeout = 10 * time.Second

// StopRuns stops the runs of the task: each "om instance run" process is
// sent SIGTERM, which it relays to the command it runs, or to the container
// of the run, and those still running after timeout are killed, with the
// processes they started.
func (t *BaseTask) StopRuns(ctx context.Context, timeout *time.Duration) error {
	runDir := t.RunDir()
	l, err := runDir.List()
	if err != nil {
		return err
	}
	pids := make([]int, 0, len(l))
	for _, r := range l {
		if r.PID == os.Getpid() {
			continue
		}
		pids = append(pids, r.PID)
	}
	if len(pids) == 0 {
		return nil
	}
	// isRun says pid is still the process of its run, checked right before
	// each signal: the run may have ended and its pid been given to another
	// process since the listing.
	isRun := func(pid int) bool {
		v, _ := runfiles.IsValid(filepath.Join(runDir.Path, strconv.Itoa(pid)))
		return v
	}
	for _, pid := range pids {
		if !isRun(pid) {
			continue
		}
		t.Log().Infof("stop the run of pid %d", pid)
		if err := signalRun(pid, syscall.SIGTERM, isRun); err != nil {
			return fmt.Errorf("signal the run of pid %d: %w", pid, err)
		}
	}
	d := defaultRunsStopTimeout
	if timeout != nil && *timeout > 0 {
		d = *timeout
	}
	deadline := time.Now().Add(d)
	alive := func() []int {
		var left []int
		for _, pid := range pids {
			if isRun(pid) {
				left = append(left, pid)
			}
		}
		return left
	}
	for {
		left := alive()
		if len(left) == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			for _, pid := range left {
				if !isRun(pid) {
					continue
				}
				t.Log().Warnf("the run of pid %d still runs after %s: kill it", pid, d)
				// The command of the run first, then the run: killed, the
				// run relays nothing anymore. The commands are the children
				// of the run checked a moment ago, and the run is killed
				// through signalRun, its identity checked again.
				tree := proc.Tree(pid)
				for i := len(tree) - 1; i >= 1; i-- {
					_ = syscall.Kill(tree[i], syscall.SIGKILL)
				}
				_ = signalRun(pid, syscall.SIGKILL, isRun)
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// removeLastRun removes the last run files, the one of v1 too.
func (t *BaseTask) removeLastRun() error {
	var errs error
	for _, p := range []string{t.lastRunFile(), t.lastRunRetcodeFile()} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = errors.Join(errs, err)
		}
	}
	return errs
}

// objectID returns the id of the object of the task, uuid.Nil when unknown.
func (t *BaseTask) objectID() uuid.UUID {
	if o, ok := t.GetObject().(interface{ ID() uuid.UUID }); ok {
		return o.ID()
	}
	return uuid.Nil
}

func (t *BaseTask) WriteLastRun(retcode int) error {
	lastRun := LastRun{
		ExitCode:  retcode,
		At:        time.Now(),
		SessionID: xsession.SessionID().UUID(),
		ObjectID:  t.objectID(),
	}
	b, err := json.Marshal(lastRun)
	if err != nil {
		return err
	}
	return os.WriteFile(t.lastRunFile(), b, os.FileMode(0644))
}

func (t *BaseTask) Running() (resource.RunningInfoList, error) {
	var l resource.RunningInfoList
	runDir := t.RunDir()
	rid := t.RID()
	err := l.LoadRunDir(rid, runDir)
	if err != nil {
		return l, fmt.Errorf("rundir %s info load reported errors: %w", runDir.Path, err)
	}
	return l, nil
}

func (t *BaseTask) RunDir() runfiles.Dir {
	return runfiles.Dir{
		Path: filepath.Join(t.VarDir(), "run"),
		Log:  t.Log(),
	}
}

func (t *BaseTask) RunIf(ctx context.Context, fn func(context.Context) error) error {
	return t.RunIfCounting(ctx, nil, fn)
}

// RunIfCounting is RunIf for a driver whose runs may leave what they ran
// running: left names it, and each counts as a run of the task. It is
// called with the lock of the task held, once the run files say the task
// may run, and an error of it refuses the run.
func (t *BaseTask) RunIfCounting(ctx context.Context, left func(context.Context) ([]string, error), fn func(context.Context) error) error {
	runDir := t.RunDir()
	canRun := func() error {
		disable := actioncontext.IsLockDisabled(ctx)
		timeout := actioncontext.LockTimeout(ctx)
		unlock, err := t.Lock(disable, timeout, lockName)
		if err != nil {
			return err
		}
		n, err := runDir.CountAndClean()
		if err != nil {
			return err
		}
		defer unlock()
		if n >= t.MaxParallel {
			return fmt.Errorf("task is already running %d times", n)
		}
		if left != nil {
			l, err := left(ctx)
			if err != nil {
				return fmt.Errorf("count what the ended runs left running: %w", err)
			}
			if len(l) > 0 && n+len(l) >= t.MaxParallel {
				return fmt.Errorf("task is already running %d times, %d of them left running by ended runs: %s", n+len(l), len(l), strings.Join(l, ", "))
			}
			if len(l) > 0 {
				t.Log().Warnf("%d left running by ended runs count as runs of the task: %s", len(l), strings.Join(l, ", "))
			}
		}
		if err := runDir.Create([]byte(xsession.SessionID().String())); err != nil {
			return err
		}
		return nil
	}
	if err := canRun(); err != nil {
		return err
	}
	defer runDir.Remove()

	if !env.HasDaemonOrigin() {
		defer t.notifyRunDone()
	}
	if err := t.handleConfirmation(ctx); err != nil {
		return err
	}

	return fn(ctx)
}

func (t *BaseTask) ExitCodeToStatus(exitCode int) (status.T, error) {
	m, err := retcodes.Parse(t.RetCodes)
	if err != nil {
		return status.Warn, err
	}
	return m.Status(exitCode), nil
}

func (t *BaseTask) Status(ctx context.Context) status.T {
	return t.StatusCounting(ctx, 0)
}

// StatusCounting is Status for a driver whose runs may leave what they ran
// running: left is how many did, counted as runs of the task.
func (t *BaseTask) StatusCounting(ctx context.Context, left int) status.T {
	n, err := t.RunDir().Count()
	n += left
	if err != nil {
		t.StatusLog().Error("%s", err)
	} else if n >= t.MaxParallel {
		t.StatusLog().Info("%d/%d max parallel runs reached", n, t.MaxParallel)
	}
	switch t.Check {
	case "last_run":
		return t.statusLastRun(ctx)
	case "last_run_warn":
		return t.statusLastRunWarn(ctx)
	default:
		return status.NotApplicable
	}
}
