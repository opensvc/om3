package restaskhost

// TODO
// * snooze
// * status.json rewrite after lock acquire

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/drivers/resapp"
	"github.com/opensvc/om3/v3/drivers/restask"
	"github.com/opensvc/om3/v3/drivers/shared/netwarden"
	"github.com/opensvc/om3/v3/util/command"
	"github.com/opensvc/om3/v3/util/funcopt"
	"github.com/opensvc/om3/v3/util/pg"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/proc"
	"github.com/opensvc/om3/v3/util/sdunit"
	"github.com/opensvc/om3/v3/util/signalrelay"
	"github.com/opensvc/om3/v3/util/ulimit"
)

// T is the driver structure.
type T struct {
	restask.BaseTask

	// From resapp.BaseT
	RetCodes   string         `json:"retcodes"`
	SecretsEnv []string       `json:"secret_environment"`
	ConfigsEnv []string       `json:"configs_environment"`
	Env        []string       `json:"environment"`
	Timeout    *time.Duration `json:"timeout"`
	//StartTimeout *time.Duration `json:"start_timeout"`
	StopTimeout *time.Duration `json:"stop_timeout"`
	Umask       *os.FileMode   `json:"umask"`
	ObjectID    uuid.UUID      `json:"objectID"`

	NoNewPrivileges       string `json:"no_new_privileges"`
	CapabilityBoundingSet string `json:"capability_bounding_set"`
	SystemdProperties     string `json:"systemd_properties"`

	// Net are the rules of net_rules filtering the network of
	// the command, which runs in a unit for them too.
	Net netwarden.T `json:"net"`

	// From resapp.T
	Path    naming.Path   `json:"path"`
	Nodes   []string      `json:"nodes"`
	Cwd     string        `json:"cwd"`
	User    string        `json:"user"`
	Group   string        `json:"group"`
	PG      pg.Config     `json:"pg"`
	Limit   ulimit.Config `json:"limit"`
	StopCmd string

	RunCmd string

	// Container is the container resource the command runs in, by its
	// runtime, rather than on the node.
	Container string
}

func New() resource.Driver {
	return &T{}
}

func (t *T) App() *resapp.T {
	return &resapp.T{
		BaseT: resapp.BaseT{
			T:           t.BaseTask.T,
			RetCodes:    t.RetCodes,
			Path:        t.Path,
			Nodes:       t.Nodes,
			SecretsEnv:  t.SecretsEnv,
			ConfigsEnv:  t.ConfigsEnv,
			Env:         t.Env,
			Timeout:     t.Timeout,
			Umask:       t.Umask,
			ObjectID:    t.ObjectID,
			StopTimeout: t.StopTimeout,

			NoNewPrivileges:       t.NoNewPrivileges,
			CapabilityBoundingSet: t.CapabilityBoundingSet,
			SystemdProperties:     t.SystemdProperties,
			Net:                   t.Net,
		},
		Path:    t.Path,
		Nodes:   t.Nodes,
		Cwd:     t.Cwd,
		User:    t.User,
		Group:   t.Group,
		PG:      t.PG,
		Limit:   t.Limit,
		StopCmd: t.StopCmd,
	}
}

// NetRules implements netwarden.Driver, for the command of a run in
// progress, which the unit of the run holds.
func (t *T) NetRules() (netwarden.T, netwarden.Target) {
	return t.App().NetRules()
}

// NetLiveIssue implements netwarden.Driver. A command run in a container is
// filtered by the rules of that container, and takes none of its own.
func (t *T) NetLiveIssue(ctx context.Context) error {
	if t.Container != "" {
		return fmt.Errorf("%s filters a command run on the node: the network of a command run in %s is filtered by the %s of that container", netwarden.Option, t.Container, netwarden.Option)
	}
	return t.App().NetLiveIssue(ctx)
}

func (t *T) Run(ctx context.Context) error {
	return t.RunIf(ctx, t.lockedRun)
}

func (t *T) loggerWithProc(p proc.T) *plog.Logger {
	return t.Log().Attr("cmd", p.CommandLine()).Attr("cmd_pid", p.PID())
}

func (t *T) loggerWithCmd(cmd *command.T) *plog.Logger {
	return t.Log().Attr("cmd", cmd.String())
}

func (t *T) lockedRun(ctx context.Context) (err error) {
	if len(t.Install) > 0 {
		if err := t.RunInstall(ctx); err != nil {
			if err := t.onError(ctx); err != nil {
				t.Log().Warnf("on error: %s", err)
			}
			return err
		}
		if t.RunCmd == "" {
			return t.WriteLastRun(0)
		}
	}
	if t.Container != "" {
		if t.Net.Enabled() {
			// The command runs in the cgroup of the container, which
			// its own filter restricts, and no other.
			return fmt.Errorf("%s filters a command run on the node: the network of a command run in %s is filtered by the %s of that container", netwarden.Option, t.Container, netwarden.Option)
		}
		return t.lockedRunInContainer(ctx)
	}
	if t.App().UnitMode() {
		return t.lockedRunInUnit(ctx)
	}
	var opts []funcopt.O
	app := t.App()
	if opts, err = app.GetFuncOpts(ctx, t.RunCmd, "run"); err != nil {
		return err
	}
	if len(opts) == 0 {
		return nil
	}
	if t.LogOutputs {
		opts = append(opts,
			command.WithLogger(t.Log()),
			command.WithStdoutLogLevel(zerolog.InfoLevel),
			command.WithStderrLogLevel(zerolog.WarnLevel),
		)
	}
	opts = append(opts,
		command.WithTimeout(t.RunTimeLimit(t.Timeout)),
		command.WithIgnoredExitCodes(),
		// A signal the run receives is passed on to the command.
		command.WithSignalRelay(ctx),
		// The command runs in a process group of its own, ended as a
		// whole when the run times out, SIGTERM then SIGKILL: the
		// processes a script started do not run on, untracked, after a
		// run reported as failed.
		command.WithProcessGroup(),
	)
	cmd := command.New(opts...)
	t.loggerWithCmd(cmd).Infof("run %s", cmd)
	err = cmd.Run()
	// A command ended by a signal, as the one the run passes on, exits
	// with 128 + the signal, as the shell reports it, not -1.
	exitCode := cmd.NormalizedExitCode()
	timedOut := errors.Is(err, context.DeadlineExceeded)
	if timedOut {
		// The run ended killed, as the one of a container task that
		// timed out, whatever the command exited with on the SIGTERM of
		// the timeout: one that handles it and exits 0 did not end its
		// work.
		exitCode = 128 + int(syscall.SIGKILL)
	}
	if err := t.WriteLastRun(exitCode); err != nil {
		return err
	}
	if err != nil {
		// The error of the command, as its timeout: the last run is
		// written already.
		t.Log().Errorf("run: %s", err)
		if err := t.onError(ctx); err != nil {
			t.Log().Warnf("on error: %s", err)
		}
	}
	if timedOut {
		// A run that timed out failed, whatever retcodes says of its
		// exit code.
		return fmt.Errorf("the command was ended on timeout: %w", err)
	}
	if s, err := t.BaseTask.ExitCodeToStatus(exitCode); err != nil {
		return err
	} else if s != status.Up {
		return fmt.Errorf("command exited with code %d", exitCode)
	}
	return nil
}

// lockedRunInUnit runs the command in the transient service unit of the
// resource, systemd-run waiting for it to end, its outputs connected to the
// ones of systemd-run, and exiting with its exit code.
//
// A signal the run receives is sent to the processes of the unit, which is
// no stop job, and a run it reached ended as the signal made it, 128 + the
// signal, as the shell reports it: systemd takes a command ended by a
// SIGTERM for one that succeeded. The processes the run leaves in the unit,
// as the ones of a run that outlasted its timeout, are ended.
func (t *T) lockedRunInUnit(ctx context.Context) error {
	app := t.App()
	opts, cleanup, err := app.UnitRun(ctx, t.RunCmd, "run", sdunit.Run{
		Type: "simple",
		Wait: true,
	})
	defer cleanup()
	if err != nil {
		return err
	}
	if len(opts) == 0 {
		return nil
	}
	// The errors of systemd-run, as a property systemd does not know,
	// come on its standard error, with the ones of the command: they are
	// logged whatever log_outputs says.
	opts = append(opts,
		command.WithLogger(t.Log()),
		command.WithStderrLogLevel(zerolog.WarnLevel),
	)
	if t.LogOutputs {
		opts = append(opts, command.WithStdoutLogLevel(zerolog.InfoLevel))
	}
	opts = append(opts,
		command.WithTimeout(t.RunTimeLimit(t.Timeout)),
		command.WithIgnoredExitCodes(),
	)
	unit := app.UnitName()
	var (
		mu       sync.Mutex
		signaled syscall.Signal
	)
	if sigC, unsubscribe := signalrelay.Subscribe(ctx); sigC != nil {
		defer unsubscribe()
		done := make(chan struct{})
		defer close(done)
		go func() {
			select {
			case sig := <-sigC:
				s, ok := sig.(syscall.Signal)
				if !ok {
					return
				}
				t.Log().Infof("pass the signal %s on to the unit %s", sig, unit)
				if err := sdunit.Kill(ctx, unit, s); err != nil {
					t.Log().Warnf("%s", err)
					return
				}
				mu.Lock()
				signaled = s
				mu.Unlock()
			case <-done:
			}
		}()
	}
	cmd := command.New(opts...)
	t.loggerWithCmd(cmd).Infof("run %s", cmd)
	err = cmd.Run()
	exitCode := cmd.NormalizedExitCode()
	mu.Lock()
	if signaled != 0 {
		exitCode = 128 + int(signaled)
	}
	mu.Unlock()
	if terr := app.UnitTerminate(ctx); terr != nil {
		t.Log().Warnf("%s", terr)
	}
	app.NetClear()
	if err := t.WriteLastRun(exitCode); err != nil {
		return err
	}
	if err != nil {
		t.Log().Errorf("run: %s", err)
		if err := t.onError(ctx); err != nil {
			t.Log().Warnf("on error: %s", err)
		}
	}
	if s, err := t.BaseTask.ExitCodeToStatus(exitCode); err != nil {
		return err
	} else if s != status.Up {
		return fmt.Errorf("command exited with code %d", exitCode)
	}
	return nil
}

// lockedRunInContainer runs the command in the container resource the
// container keyword names, by the runtime of the container, which the
// configuration never names. A container not up is not run in: what the
// command acts on runs in it, and does what the command would have it do
// when it starts.
func (t *T) lockedRunInContainer(ctx context.Context) error {
	r := t.GetObjectDriver().ResourceByID(t.Container)
	if r == nil {
		return fmt.Errorf("container %s not found", t.Container)
	}
	encaper, ok := r.(resource.Encaper)
	if !ok {
		return fmt.Errorf("resource %s runs no command", t.Container)
	}
	if st := r.Status(ctx); st != status.Up {
		t.Log().Infof("skip run: %s is %s", t.Container, st)
		return nil
	}
	args, err := command.CmdArgsFromString(t.RunCmd)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return nil
	}
	app := t.App()
	env, err := app.EncapEnv(ctx)
	if err != nil {
		return err
	}
	// The run has its own context, bound by its timeout: the on_error
	// command of a run that timed out runs under the one of the task.
	runCtx := ctx
	if timeout := t.RunTimeLimit(t.Timeout); timeout > 0 {
		var cancel context.CancelFunc
		runCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	// A commander other than a process, as the one of a kvm guest agent,
	// stops when its context is cancelled, which a signal the run
	// receives does.
	cmdCtx, cancelCmd := context.WithCancel(runCtx)
	defer cancelCmd()
	cmd, err := encaper.EncapCmd(cmdCtx, args, env, strings.NewReader(""))
	if err != nil {
		return err
	}
	t.Log().Attr("cmd", t.RunCmd).Infof("run %s in %s", t.RunCmd, t.Container)
	out, signaled, err := t.runEncapCmd(runCtx, cmd, cancelCmd)
	if t.LogOutputs {
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if line != "" {
				t.Log().Infof("%s", line)
			}
		}
	}
	exitCode, err := runExitCode(runCtx, signaled, err)
	if err != nil {
		return fmt.Errorf("run in %s: %w", t.Container, err)
	}
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) && signaled == nil {
		t.Log().Errorf("run in %s: timed out", t.Container)
	}
	if err := t.WriteLastRun(exitCode); err != nil {
		return err
	}
	if s, err := t.BaseTask.ExitCodeToStatus(exitCode); err != nil {
		return err
	} else if s != status.Up {
		if err := t.onError(ctx); err != nil {
			t.Log().Warnf("on error: %s", err)
		}
		return fmt.Errorf("command exited with code %d", exitCode)
	}
	return nil
}

// runExitCode returns the exit code a run in a container ended with, from
// the signal that reached its command, the error the command returned, and
// the context of the run, and the error of a run that ended with none.
//
// A signal that reached the command while it ran is the end of the run, as
// it is of a host task, whatever the process entering the container exited
// with, docker exec exiting 0 on it. A command that exited says its code.
// A run that outlasted its timeout, its commander other than a process, as
// the one of a kvm guest agent, ending with the error of its context and no
// exit code, ended killed, as the command of a host task on the node does.
func runExitCode(runCtx context.Context, signaled os.Signal, err error) (int, error) {
	if sig, ok := signaled.(syscall.Signal); ok {
		return 128 + int(sig), nil
	}
	var exitErr interface{ ExitCode() int }
	switch {
	case errors.As(err, &exitErr):
		if code := exitErr.ExitCode(); code >= 0 {
			return code, nil
		}
		// A process ended by a signal has no exit code, -1: it ended as
		// the signal made it, 128 + the signal, as the shell reports it
		// and the command of a host task on the node does, the kill of a
		// timeout among them.
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
				return 128 + int(ws.Signal()), nil
			}
		}
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return 128 + int(syscall.SIGKILL), nil
		}
		return exitErr.ExitCode(), nil
	case err != nil && errors.Is(runCtx.Err(), context.DeadlineExceeded):
		return 128 + int(syscall.SIGKILL), nil
	case err != nil:
		return 0, err
	default:
		return 0, nil
	}
}

// runEncapCmd runs the command entering the container, and returns its
// combined output, and the signal the run received that reached the command
// while it ran, if any.
//
// A signal the run receives is passed on to the process entering the
// container, which ends the run as the signal did before the run relayed it:
// an engine passing it on to the command it runs in the container stops that
// command too, and one that does not, as docker exec, leaves it running, as
// it did. A commander other than a process, as the one of a kvm guest agent,
// is stopped by cancel, which cancels its context. A signal received after the
// command ended reached nothing, and is not the end of the run.
func (t *T) runEncapCmd(ctx context.Context, cmd resource.Commander, cancel context.CancelFunc) ([]byte, os.Signal, error) {
	var (
		mu       sync.Mutex
		signaled os.Signal
		done     = make(chan struct{})
		waited   = make(chan struct{})
	)
	c, isProcess := cmd.(*exec.Cmd)
	var b bytes.Buffer
	if isProcess {
		c.Stdout = &b
		c.Stderr = &b
		if err := c.Start(); err != nil {
			return nil, nil, err
		}
	}
	if sigC, unsubscribe := signalrelay.Subscribe(ctx); sigC != nil {
		defer unsubscribe()
		go func() {
			defer close(waited)
			select {
			case sig := <-sigC:
				t.Log().Infof("pass the signal %s on to the command run in %s", sig, t.Container)
				mu.Lock()
				defer mu.Unlock()
				if isProcess {
					// A process already waited is gone: the signal
					// reached nothing.
					if err := c.Process.Signal(sig); err == nil {
						signaled = sig
					}
				} else if s, ok := cmd.(interface{ Signal(os.Signal) error }); ok {
					// A commander signaling its command, as the one
					// of a kvm guest agent runs a kill in the guest:
					// the command ends as the signal makes it, and
					// is waited on. One ended reached nothing.
					select {
					case <-done:
						return
					default:
					}
					switch err := s.Signal(sig); {
					case err == nil:
						signaled = sig
					case errors.Is(err, os.ErrProcessDone):
					default:
						t.Log().Warnf("%s: stop waiting for it", err)
						signaled = sig
						cancel()
					}
				} else {
					select {
					case <-done:
					default:
						signaled = sig
						cancel()
					}
				}
			case <-done:
			}
		}()
	} else {
		close(waited)
	}
	var (
		out []byte
		err error
	)
	if isProcess {
		err = c.Wait()
		out = b.Bytes()
	} else {
		out, err = cmd.CombinedOutput()
	}
	mu.Lock()
	close(done)
	mu.Unlock()
	<-waited
	mu.Lock()
	defer mu.Unlock()
	if !isProcess && err == nil {
		// The guest command ended on its own before the cancel reached
		// it.
		signaled = nil
	}
	return out, signaled, err
}

func (t *T) onError(ctx context.Context) error {
	app := t.App()
	opts, err := app.GetFuncOpts(ctx, t.OnErrorCmd, "on_error")
	if err != nil {
		return err
	}
	if len(opts) == 0 {
		return nil
	}
	cmd := command.New(opts...)
	t.loggerWithCmd(cmd).Infof("on error run")
	return cmd.Run()
}

// UnprovisionStop stops the runs of the task, given stop_timeout to end,
// then forgets the last run.
func (t *T) UnprovisionStop(ctx context.Context, leader bool) error {
	if err := t.StopRuns(ctx, t.StopTimeout); err != nil {
		return err
	}
	return t.BaseTask.Stop(ctx)
}

func (t *T) Kill(ctx context.Context) error {
	app := t.App()
	if app.StopCmd != "" {
		return app.CommonStop(ctx, t)
	}
	return t.stop(ctx)
}

func (t *T) stop(ctx context.Context) error {
	app := t.App()
	cmdArgs, err := app.BaseCmdArgs(ctx, app.StartCmd, "stop")
	if err != nil {
		return err
	}
	procs, err := t.getRunning(cmdArgs)
	if err != nil {
		return err
	}
	if procs.Len() == 0 {
		t.Log().Infof("already stopped")
		return nil
	}
	for _, p := range procs.Procs() {
		t.loggerWithProc(p).Infof("send termination signal to process %d", p.PID())
		p.Signal(syscall.SIGTERM)
	}
	prev := procs
	for i := 0; i < 5; i++ {
		procs, err := t.getRunning(cmdArgs)
		if err != nil {
			return err
		}
		for _, p := range prev.Procs() {
			if !procs.HasPID(p.PID()) {
				t.loggerWithProc(p).Infof("process %d is now terminated", p.PID())
			}
		}
		if procs.Len() == 0 {
			return nil
		}
		prev = procs
		time.Sleep(1 * time.Second)
	}
	return fmt.Errorf("waited too long for process %s to disappear", procs)
}

// Label implements Label from resource.Driver interface,
// it returns a formatted short description of the Resource
func (t *T) Label(_ context.Context) string {
	return ""
}

func (t *T) getRunning(cmdArgs []string) (proc.L, error) {
	procs, err := proc.All()
	if err != nil {
		return procs, err
	}
	procs = procs.FilterByEnv("OPENSVC_ID", t.ObjectID.String())
	procs = procs.FilterByEnv("OPENSVC_RID", t.RID())
	return procs, nil
}
