package resappsimple

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/rs/zerolog"
	"golang.org/x/sys/unix"

	"github.com/opensvc/om3/v3/core/actioncontext"
	"github.com/opensvc/om3/v3/core/actionrollback"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/drivers/resapp"
	"github.com/opensvc/om3/v3/util/bootid"
	"github.com/opensvc/om3/v3/util/capexec"
	"github.com/opensvc/om3/v3/util/command"
	"github.com/opensvc/om3/v3/util/converters"
	"github.com/opensvc/om3/v3/util/funcopt"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/proc"
	"github.com/opensvc/om3/v3/util/sdunit"
)

// T is the driver structure.
type T struct {
	resapp.T
	Kill string `json:"kill"`
}

const (
	// killParent makes the process the start command launched the one the
	// stop terminates and the status looks for. The processes it starts
	// carrying the resource identity are left running.
	killParent = "parent"

	// killTree makes every process carrying the resource identity in its
	// environment the ones the stop terminates and the status looks for.
	killTree = "tree"
)

func New() resource.Driver {
	return &T{}
}

func (t *T) loggerWithCmd(cmd *command.T) *plog.Logger {
	return t.Log().Attr("cmd", cmd.String())
}

func (t *T) loggerWithProc(p proc.T) *plog.Logger {
	return t.Log().Attr("cmd", p.CommandLine()).Attr("cmd_pid", p.PID())
}

var _ resource.ProvisionStarter = (*T)(nil)

// ProvisionStart starts the app at the end of its provision on the placement
// leader only: see resapp.ProvisionStarts.
func (t *T) ProvisionStart(ctx context.Context) error {
	if !resapp.ProvisionStarts(ctx, t.IsStandby()) {
		t.Log().Tracef("skip the start of the provision off the placement leader")
		return nil
	}
	return t.Start(ctx)
}

// Start the Resource
func (t *T) Start(ctx context.Context) (err error) {
	var opts []funcopt.O
	if opts, err = t.GetFuncOpts(ctx, t.StartCmd, "start"); err != nil {
		return err
	}
	if len(opts) == 0 {
		return nil
	}
	appStatus := t.Status(ctx)
	if appStatus == status.Up {
		t.Log().Infof("already up")
		return nil
	}
	if t.UnitMode() {
		return t.startUnit(ctx)
	}
	// om exec closes the write end of the pipe when the command takes
	// over, or writes why it could not run it: the start waits for it
	// rather than for a delay.
	readyR, readyW, err := os.Pipe()
	if err != nil {
		return err
	}
	defer func() { _ = readyR.Close() }()
	opts = append(opts,
		command.WithLogger(t.Log()),
		command.WithErrorExitCodeLogLevel(zerolog.WarnLevel),
		// ExtraFiles[0] is the descriptor 3 of the child.
		command.WithEnv([]string{capexec.ReadyFDEnv + "=3"}),
	)
	cmd := command.New(opts...)

	cmd.Cmd().SysProcAttr = &syscall.SysProcAttr{
		Setsid: true, // Create a new session to avoid kill on exit
	}
	cmd.Cmd().ExtraFiles = []*os.File{readyW}

	t.loggerWithCmd(cmd).Infof("run: %s", cmd)
	err = cmd.Start()
	_ = readyW.Close()
	if err != nil {
		return err
	}
	if err := t.recordStarted(cmd.Cmd().Process.Pid); err != nil {
		t.Log().Warnf("record the started process: %s", err)
	}
	done := make(chan error, 1)
	go func() {
		done <- cmd.Cmd().Wait()
	}()
	if err := t.waitReady(readyR); err != nil {
		return err
	}
	select {
	case <-time.After(20 * time.Millisecond):
		// the process is still running
	case err := <-done:
		if exitError, ok := err.(*exec.ExitError); ok {
			return fmt.Errorf("the command exited immediately: %s", exitError.ProcessState)
		} else if err != nil {
			return err
		}
	}
	actionrollback.Register(ctx, func(ctx context.Context) error {
		return t.Stop(ctx)
	})
	return nil
}

// startUnit runs the start command in the transient service unit of the
// resource, of type notify: om exec tells the unit it started last before
// the command takes over, so systemd-run returns once it did, or with the
// failure om exec logged in the unit. The process the unit runs is recorded
// as the one the start command launched. With kill=parent, the processes
// the command starts are left running when it ends, as without a unit.
func (t *T) startUnit(ctx context.Context) error {
	r := sdunit.Run{
		Type:          "notify",
		OwnProperties: []sdunit.Property{t.UnitStartTimeout()},
	}
	if t.Kill == killParent {
		r.OwnProperties = append(r.OwnProperties, sdunit.Property{Key: "KillMode", Value: "process"})
	}
	opts, cleanup, err := t.UnitRun(ctx, t.StartCmd, "start", r)
	defer cleanup()
	if err != nil || len(opts) == 0 {
		return err
	}
	opts = append(opts,
		command.WithLogger(t.Log()),
		command.WithErrorExitCodeLogLevel(zerolog.WarnLevel),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithStderrLogLevel(zerolog.WarnLevel),
	)
	cmd := command.New(opts...)
	t.loggerWithCmd(cmd).Infof("run: %s", cmd)
	if err := cmd.Run(); err != nil {
		return t.UnitFailure(ctx, err)
	}
	actionrollback.Register(ctx, func(ctx context.Context) error {
		return t.Stop(ctx)
	})
	// The command may fail right after it took over, as one exiting
	// immediately.
	time.Sleep(20 * time.Millisecond)
	st, err := sdunit.GetState(ctx, t.UnitName())
	if err != nil {
		return err
	}
	if !st.IsActive() {
		return t.UnitFailure(ctx, fmt.Errorf("the command exited immediately: %s", st.Result))
	}
	if st.MainPID > 0 {
		if err := t.recordStarted(st.MainPID); err != nil {
			t.Log().Warnf("record the started process: %s", err)
		}
	}
	return nil
}

// waitReady waits for om exec to hand over to the command, bounded by the
// start timeout, a minute when none is set: the pipe closes when the command
// takes over, its cgroup joined, its limits and identity set, and om exec
// writes there why it could not run it. A wait expired is warned, the status
// telling whether the command runs.
func (t *T) waitReady(r *os.File) error {
	timeout := t.GetTimeout("start")
	if timeout <= 0 {
		timeout = time.Minute
	}
	type result struct {
		b   []byte
		err error
	}
	c := make(chan result, 1)
	go func() {
		b, err := io.ReadAll(r)
		c <- result{b, err}
	}()
	select {
	case res := <-c:
		if len(res.b) > 0 {
			return fmt.Errorf("the command did not start: %s", res.b)
		}
		return nil
	case <-time.After(timeout):
		t.Log().Warnf("the command did not take over after %s", timeout)
		_ = r.Close()
		return nil
	}
}

// Stop runs the stop command, if any, then terminates the processes the
// start command left running, as v2 did: a stop command telling the
// application to stop, or cleaning after it, does not always end the
// processes it was started as, and the resource would stay up. A stop
// command set to false does nothing.
func (t *T) Stop(ctx context.Context) error {
	// Read before the stop ends what the unit runs.
	inUnit := t.UnitHolds(ctx)
	var err error
	switch {
	case t.StopCmd == "":
		err = t.stop(ctx, false)
	case isFalse(t.StopCmd):
		return nil
	default:
		err = errors.Join(t.CommonStop(ctx, t), t.stop(ctx, true))
	}
	if inUnit && t.Kill != killParent {
		// The processes the stop left in the unit, as the ones that
		// cleared the resource identity from their environment.
		err = errors.Join(err, t.UnitTerminate(ctx))
	}
	if inUnit {
		// Kept while the unit holds processes, as the ones kill=parent
		// leaves running.
		t.NetClear()
	}
	if err != nil {
		if !actioncontext.HasResourceSelector(ctx) {
			// compat b2.1: ignore app resource stop error
			t.Log().Warnf("ignored stop failure: %s", err)
			return nil
		} else {
			return err
		}
	}
	return nil
}

// isFalse says a command keyword is set to false, which means no command.
func isFalse(s string) bool {
	v, err := converters.Bool.Convert(s)
	return err == nil && !v.(bool)
}

// stop terminates the processes of the start command. After a stop command,
// those found are the ones it left running.
func (t *T) stop(ctx context.Context, afterStopCmd bool) error {
	cmdArgs, err := t.BaseCmdArgs(ctx, t.StartCmd, "stop")
	if err != nil {
		return err
	}
	procs, err := t.getTargets(cmdArgs)
	if err != nil {
		return err
	}
	if procs.Len() == 0 {
		if !afterStopCmd {
			t.Log().Infof("already stopped")
		}
		return nil
	}
	if afterStopCmd {
		t.Log().Infof("the stop command left %d processes running", procs.Len())
	}
	same := sameStartAs(procs)
	for _, p := range procs.Procs() {
		t.loggerWithProc(p).Infof("send termination signal to process %d", p.PID())
		if sent, err := p.SignalIf(syscall.SIGTERM, same); err != nil {
			t.loggerWithProc(p).Warnf("send termination signal to process %d: %s", p.PID(), err)
		} else if !sent {
			t.loggerWithProc(p).Infof("process %d is gone since it was found, or another process took its pid: not signaled", p.PID())
		}
	}
	prev := procs
	for i := 0; i < 5; i++ {
		procs, err := t.getTargets(cmdArgs)
		if err != nil {
			return err
		}
		for _, p := range prev.Procs() {
			if !procs.HasPID(p.PID()) {
				t.loggerWithProc(p).Infof("process %d is now terminated", p.PID())
			}
		}
		if procs.Len() == 0 {
			t.logLeftRunning(cmdArgs)
			return nil
		}
		prev = procs
		time.Sleep(1 * time.Second)
	}
	return fmt.Errorf("waited too long for process %s to disappear", procs)
}

// Signal implements the signal action, as the signal of an install line
// asks a reload of the application whose configuration file changed. It
// sends sig to the processes the stop terminates, as the kill keyword says:
// every process of the resource by default, which reaches the application
// under the shell running its start command, and the process the start
// command launched with kill = parent, for a server passing a signal on to
// its workers as it chooses.
func (t *T) Signal(ctx context.Context, sig syscall.Signal) error {
	targets, err := t.getTargets(nil)
	if err != nil {
		return err
	}
	if targets.Len() == 0 {
		t.Log().Infof("skip signal %s: not running", unix.SignalName(sig))
		return nil
	}
	var errs error
	same := sameStartAs(targets)
	for _, p := range targets.Procs() {
		if sent, err := p.SignalIf(sig, same); err != nil {
			errs = errors.Join(errs, fmt.Errorf("signal %s to process %d: %w", unix.SignalName(sig), p.PID(), err))
		} else if sent {
			t.loggerWithProc(p).Infof("sent signal %s to process %d", unix.SignalName(sig), p.PID())
		} else {
			t.loggerWithProc(p).Infof("process %d is gone since it was found, or another process took its pid: not sent signal %s", p.PID(), unix.SignalName(sig))
		}
	}
	return errs
}

// sameStartAs returns the check a process of l is still the one found when
// it is held, just before a signal: it started when it did then. A start time
// does not change, whatever the process does of its environment, and a pid
// another process took since started later. A process whose start time can
// not be read right after it was found is gone, and is not signaled: the stat
// file a start time is read from stays readable through an execve, unlike the
// environ file the scan retries on.
func sameStartAs(l proc.L) func(proc.T) bool {
	started := make(map[int]uint64, l.Len())
	for _, p := range l.Procs() {
		if st, err := p.StartTime(); err == nil {
			started[p.PID()] = st
		}
	}
	return func(p proc.T) bool {
		want, ok := started[p.PID()]
		if !ok {
			return false
		}
		st, err := p.StartTime()
		return err == nil && st == want
	}
}

func (t *T) Status(ctx context.Context) status.T {
	var s status.T
	if t.CheckCmd != "" {
		s = t.CommonStatus(ctx)
	} else {
		s = t.status(ctx)
	}
	switch s {
	case status.Up:
		t.NetStatus()
	case status.Down:
		t.NetDownStatus()
	}
	return s
}

// Label implements Label from resource.Driver interface,
// it returns a formatted short description of the Resource
func (t *T) Label(_ context.Context) string {
	return t.Desc
}

func (t *T) status(ctx context.Context) status.T {
	cmdArgs, err := t.BaseCmdArgs(ctx, t.StartCmd, "start")
	if err != nil {
		t.StatusLog().Error("%s", err)
		return status.Undef
	}
	procs, err := t.getTargets(cmdArgs)
	if err != nil {
		t.StatusLog().Error("%s", err)
		return status.Undef
	}
	if procs.Len() == 0 {
		return status.Down
	}
	return status.Up
}

func (t *T) getRunning(cmdArgs []string) (proc.L, error) {
	procs, err := proc.All()
	if err != nil {
		return procs, err
	}
	ids := []string{
		"OPENSVC_ID",
		"OPENSVC_SVC_ID", // compat
	}
	procs = procs.FilterByEnvList(ids, t.ObjectID.String())
	procs = procs.FilterByEnv("OPENSVC_RID", t.RID())
	return procs, nil
}

// getTargets returns the processes the stop terminates and the status looks
// for, as the kill keyword says: the processes carrying the resource
// identity, and the process the start command launched, as the start
// recorded it, with kill = tree; that process alone with kill = parent.
//
// The recorded process counts whatever its environment says: while it
// execve's, as om exec does into the command right after the start, its
// environ can not be read, for longer than a scan waits on a loaded node,
// and a launcher may clear its environment before it exec's.
func (t *T) getTargets(cmdArgs []string) (proc.L, error) {
	procs, err := t.getRunning(cmdArgs)
	if err != nil {
		return procs, err
	}
	if t.Kill == killParent {
		return t.parentOf(procs), nil
	}
	if p, ok := t.recorded(); ok && !procs.HasPID(p.PID()) {
		procs.Add(p)
	}
	return procs, nil
}

// recorded returns the process the start command launched, as the start
// recorded it, if it still runs: the same pid, start time and boot.
func (t *T) recorded() (proc.T, bool) {
	pid, startTime, bootID, err := t.readStarted()
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			t.Log().Debugf("read the started process: %s", err)
		}
		return proc.T{}, false
	}
	if bootID != bootid.Get() {
		// the start times of the processes of another boot are no
		// telling them apart from those of this one.
		return proc.T{}, false
	}
	p := proc.New(pid)
	if !p.RunsSince(startTime) {
		// gone, or the pid reused.
		return proc.T{}, false
	}
	return p, true
}

// parentOf returns the process the start command launched, if it still
// runs. It may no longer carry the resource identity, as a launcher clearing
// its environment before it exec's: the record names it all the same.
//
// Without a record of it, as for a process an older agent started, they are
// the topmost processes carrying the resource identity: those whose parent
// does not carry it. A process the application detached from its parent
// then counts as one, but a status saying down while the application runs
// would start it again.
func (t *T) parentOf(procs proc.L) proc.L {
	l := proc.NewList()
	if _, err := os.Stat(t.startedFile()); errors.Is(err, os.ErrNotExist) {
		for _, p := range procs.Procs() {
			if ppid, err := p.PPID(); err == nil && procs.HasPID(ppid) {
				continue
			}
			l.Add(p)
		}
		return l
	}
	if p, ok := t.recorded(); ok {
		l.Add(p)
	}
	return l
}

// logLeftRunning says how many processes carrying the resource identity the
// stop left running, as kill=parent asks.
func (t *T) logLeftRunning(cmdArgs []string) {
	if t.Kill != killParent {
		return
	}
	procs, err := t.getRunning(cmdArgs)
	if err != nil || procs.Len() == 0 {
		return
	}
	t.Log().Infof("leave %d processes the application started running, as kill=parent asks: %s", procs.Len(), procs)
}

// startedFile is where the start records the process its command launched,
// as "<pid> <start time> <boot id>", the start time and the boot id telling
// a reused pid apart.
//
// The record outlives the process: without it, the processes the
// application detached from a stopped parent would be taken for it.
func (t *T) startedFile() string {
	return filepath.Join(t.VarDir(), "started")
}

func (t *T) recordStarted(pid int) error {
	startTime, err := proc.New(pid).StartTime()
	if err != nil {
		return err
	}
	bootID := bootid.Get()
	if bootID == "" {
		return fmt.Errorf("no boot id")
	}
	p := t.startedFile()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(fmt.Sprintf("%d %d %s\n", pid, startTime, bootID)), 0o644)
}

func (t *T) readStarted() (int, uint64, string, error) {
	b, err := os.ReadFile(t.startedFile())
	if err != nil {
		return 0, 0, "", err
	}
	words := strings.Fields(string(b))
	if len(words) != 3 {
		return 0, 0, "", fmt.Errorf("%s: want \"<pid> <start time> <boot id>\", got %q", t.startedFile(), b)
	}
	pid, err := strconv.Atoi(words[0])
	if err != nil {
		return 0, 0, "", fmt.Errorf("%s: %w", t.startedFile(), err)
	}
	startTime, err := strconv.ParseUint(words[1], 10, 64)
	if err != nil {
		return 0, 0, "", fmt.Errorf("%s: %w", t.startedFile(), err)
	}
	return pid, startTime, words[2], nil
}
