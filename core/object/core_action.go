package object

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/rs/zerolog"

	"github.com/opensvc/om3/v3/core/actioncontext"
	"github.com/opensvc/om3/v3/core/actionrollback"
	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/encapapi"
	"github.com/opensvc/om3/v3/core/env"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/resourceselector"
	"github.com/opensvc/om3/v3/core/resourceset"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/core/statusbus"
	"github.com/opensvc/om3/v3/core/trigger"
	"github.com/opensvc/om3/v3/core/xerrors"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/args"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/key"
	"github.com/opensvc/om3/v3/util/pg"
	"github.com/opensvc/om3/v3/util/xsession"
)

// Resources implementing setters
type (
	confirmer interface {
		SetConfirm(v bool)
	}
	forcer interface {
		SetForce(v bool)
	}
)

var (
	ErrInvalidNode = errors.New("invalid node")
	// ErrDisabled is the action of a disabled instance, which does
	// nothing: the command exits xerrors.ExitCodeInstanceDisabled.
	ErrDisabled               = xerrors.InstanceDisabled
	ErrEncapAgentNotInstalled = errors.New("opensvc is not installed in the container")
)

func (t *actor) validateAction() error {
	node, err := t.Node()
	if err != nil {
		return err
	}
	if thisEnv := t.Env(); !node.AllowsEnv(thisEnv) {
		if allowEnvs := node.AllowEnvs(); len(allowEnvs) > 0 {
			return fmt.Errorf("%w: not allowed to run on this node (svc env=%s node allow_envs=%s)", ErrInvalidNode, thisEnv, strings.Join(allowEnvs, " "))
		}
		return fmt.Errorf("%w: not allowed to run on this node (svc env=%s node env=%s)", ErrInvalidNode, thisEnv, node.Env())
	}
	if v, err := t.config.IsInNodes(hostname.Hostname()); err != nil {
		return err
	} else if v {
		return nil
	}
	if v, err := t.config.IsInDRPNodes(hostname.Hostname()); err != nil {
		return err
	} else if v {
		return nil
	}
	return fmt.Errorf("%w: the hostname '%s' is not a member of DEFAULT.nodes, DEFAULT.drpnode nor DEFAULT.drpnodes", ErrInvalidNode, hostname.Hostname())
}

func (t *actor) setenv(action string, leader bool) {
	os.Setenv("OPENSVC_SVCPATH", t.path.String())
	os.Setenv("OPENSVC_SVCNAME", t.path.Name)
	os.Setenv("OPENSVC_NAMESPACE", t.path.Namespace)
	os.Setenv("OPENSVC_ACTION", action)
	os.Setenv("OPENSVC_SESSION_ID", xsession.SessionID().String())
	if leader {
		os.Setenv("OPENSVC_LEADER", "1")
	} else {
		os.Setenv("OPENSVC_LEADER", "0")
	}
	// each Setenv resource Driver will load its own env vars when actioned
}

func (t *actor) needRollback(ctx context.Context) bool {
	if actionrollback.Len(ctx) == 0 {
		t.Log().Tracef("skip rollback: empty stack")
		return false
	}
	action := actioncontext.Props(ctx)
	if !action.Rollback {
		t.Log().Tracef("skip rollback: not demanded by the %s action", action.Name)
		return false
	}
	if actioncontext.IsRollbackDisabled(ctx) || actioncontext.IsLeader(ctx) {
		t.Log().Tracef("skip rollback: disabled via the command flag")
		return false
	}
	k := key.Parse("rollback")
	if !t.Config().GetBool(k) {
		t.Log().Tracef("skip rollback: disabled via configuration keyword")
		return false
	}
	return true
}

// keywordTimeoutError is the cause of the end of a context at a deadline
// that a timeout keyword sets. It names the keyword and its value, so that
// context.Cause(ctx) says which deadline ended the work: status_timeout,
// post_action_status_timeout or an action timeout as start_timeout. It
// unwraps to context.DeadlineExceeded.
type keywordTimeoutError struct {
	keyword string
	timeout time.Duration
}

func (e keywordTimeoutError) Error() string {
	return fmt.Sprintf("%s (%s %s)", context.DeadlineExceeded, e.keyword, e.timeout)
}

func (e keywordTimeoutError) Unwrap() error {
	return context.DeadlineExceeded
}

// withTimeoutFromKeywords limits ctx to the value of the first keyword of
// kwNames that has a value, its default value included. A value of 0 sets
// no limit. At the deadline, context.Cause(ctx) is a keywordTimeoutError
// that names the keyword.
func (t *actor) withTimeoutFromKeywords(ctx context.Context, kwNames []string) (context.Context, func()) {
	timeout, source := t.actionTimeout(kwNames)
	t.log.Tracef("timeout set to %s from keyword %s", timeout, source)
	if timeout == 0 {
		return ctx, func() {}
	}
	return context.WithTimeoutCause(ctx, timeout, keywordTimeoutError{keyword: source, timeout: timeout})
}

func (t *actor) actionTimeout(kwNames []string) (time.Duration, string) {
	for _, kwName := range kwNames {
		k := key.Parse(kwName)
		timeout := t.Config().GetDuration(k)
		if timeout != nil {
			return *timeout, kwName
		}
	}
	return 0, ""
}

func (t *actor) withRollbackTimeout(ctx context.Context) (context.Context, func()) {
	props := actioncontext.Props(ctx)
	switch props.Name {
	case "provision":
		return t.withTimeoutFromKeywords(ctx, []string{"unprovision_timeout", "timeout"})
	case "start":
		return t.withTimeoutFromKeywords(ctx, []string{"stop_timeout", "timeout"})
	default:
		return ctx, func() {}
	}
}

// withPostActionStatusTimeout limits ctx to post_action_status_timeout,
// for the status evaluation that closes an action. The keyword has a
// default value, 1m, so it has no fallback to timeout.
func (t *actor) withPostActionStatusTimeout(ctx context.Context) (context.Context, func()) {
	return t.withTimeoutFromKeywords(ctx, []string{"post_action_status_timeout"})
}

// withStatusTimeout limits ctx to status_timeout, for every instance
// status evaluation. It has no fallback to timeout: an action timeout is
// the limit of an action, not of a status evaluation. A value of 0 sets no
// limit. At the deadline, context.Cause(ctx) is a keywordTimeoutError that
// names status_timeout.
func (t *actor) withStatusTimeout(ctx context.Context) (context.Context, func()) {
	return t.withTimeoutFromKeywords(ctx, []string{"status_timeout"})
}

func (t *actor) withActionTimeout(ctx context.Context) (context.Context, func()) {
	props := actioncontext.Props(ctx)
	return t.withTimeoutFromKeywords(ctx, props.TimeoutKeywords)
}

func (t *actor) abortWorker(ctx context.Context, r resource.Driver, q chan bool) {
	a, ok := r.(resource.Aborter)
	if !ok {
		q <- false
		return
	}
	if a.Abort(ctx) {
		t.log.Attr("rid", r.RID()).Errorf("resource %s denied start", r.RID())
		q <- true
		return
	}
	q <- false
}

func (t *actor) announceIdle(ctx context.Context) error {
	s := actioncontext.Props(ctx).Progress
	if s == "" {
		// we did not announce at the beginning of the action
		return nil
	}
	return t.announceProgress(ctx, "idle")
}

func (t *actor) announceFailure(ctx context.Context) error {
	s := actioncontext.Props(ctx).Failure
	return t.announceProgress(ctx, s)
}

func (t *actor) announceProgressing(ctx context.Context) error {
	s := actioncontext.Props(ctx).Progress
	return t.announceProgress(ctx, s)
}

// announceProgress signals the daemon that an action is in progress, using the
// POST /object/progress. This handler manages local expect:
// * set to "started" via InstanceMonitorUpdated event handler
// * set to "" if progress is idle
func (t *actor) announceProgress(ctx context.Context, progress string) error {
	if !env.AnnouncesProgress() {
		// no need to announce if the instance monitor started this action
		return nil
	}
	if progress == "" {
		return nil
	}
	c, err := client.New()
	if err != nil {
		return err
	}
	isPartial := actioncontext.HasResourceSelector(ctx)
	p := t.Path()
	resp, err := c.PostInstanceProgressWithResponse(ctx, p.Namespace, p.Kind, p.Name, api.PostInstanceProgress{
		State:     progress,
		SessionID: xsession.SessionID().UUID(),
		IsPartial: &isPartial,
	})
	switch {
	case errors.Is(err, os.ErrNotExist):
		t.log.Tracef("skip announce progress: the daemon is not running")
		return nil
	case err != nil:
		var opErr *net.OpError
		if errors.As(err, &opErr) {
			if sysErr, ok := opErr.Err.(*os.SyscallError); ok {
				if sysErr.Err == syscall.ECONNREFUSED {
					t.log.Tracef("skip announce progress: the daemon connection is refused")
					return nil
				}
			}
		}
		t.log.Errorf("announcing %s state: %s", progress, err)
		return err
	case resp.StatusCode() == http.StatusBadRequest:
		err := fmt.Errorf("announcing state %s: post instance progress request status: %s: %s", progress, resp.JSON400.Title, resp.JSON400.Detail)
		t.log.Errorf("%s", err)
		return err
	case resp.StatusCode() == http.StatusInternalServerError:
		err := fmt.Errorf("announcing state %s: post instance progress request status: %s: %s", progress, resp.JSON500.Title, resp.JSON500.Detail)
		t.log.Errorf("%s", err)
		return err
	case resp.StatusCode() != http.StatusOK:
		err := fmt.Errorf("announcing state %s: unexpected post instance progress request status: %s", progress, resp.Status())
		t.log.Errorf("%s", err)
		return err
	}
	return nil
}

func (t *actor) abortStart(ctx context.Context, resources resource.Drivers) (err error) {
	if actioncontext.Props(ctx).Name != "start" {
		return nil
	}
	// The status pass before the start can reach the deadline of the
	// action. The checks below then cannot read a status: Status, with an
	// ended context, returns the last status written of the affinity
	// objects, which can be outdated. So the start stops here.
	if ctx.Err() != nil {
		return fmt.Errorf("the start is aborted before its checks: %w", context.Cause(ctx))
	}
	if err := t.abortStartAffinity(ctx); err != nil {
		return err
	}
	return t.abortStartDrivers(ctx, resources)
}

func (t *actor) abortStartAffinity(ctx context.Context) (err error) {
	if env.HasDaemonMonitorOrigin() {
		return nil
	}
	if actioncontext.IsForceAffinity(ctx) {
		return nil
	}
	for _, pStr := range t.HardAffinity() {
		p, err := naming.ParsePathOf(pStr, t.path.Namespace)
		if err != nil {
			return fmt.Errorf("hard affinity object %s parse path: %w", p, err)
		}
		obj, err := NewCore(p, WithVolatile(true))
		if err != nil {
			return fmt.Errorf("hard affinity object %s init: %w", p, err)
		}
		instanceStatus, err := obj.Status(ctx)
		if err != nil {
			return fmt.Errorf("hard affinity object %s status: %w", p, err)
		}
		if ctx.Err() != nil {
			// The deadline came during the read: the status
			// returned can be the last one written, outdated.
			return fmt.Errorf("hard affinity object %s status not read before the deadline: %w", p, context.Cause(ctx))
		}
		switch instanceStatus.Avail {
		case status.Up, status.StandbyUpWithUp:
		case status.NotApplicable:
		default:
			return fmt.Errorf("hard affinity with %s is not satisfied (currently %s). use --force-affinity to start anyway", p, instanceStatus.Avail)
		}
	}
	for _, pStr := range t.HardAntiAffinity() {
		p, err := naming.ParsePathOf(pStr, t.path.Namespace)
		if err != nil {
			return fmt.Errorf("hard anti affinity object %s parse path: %w", p, err)
		}
		obj, err := NewCore(p, WithVolatile(true))
		if err != nil {
			return fmt.Errorf("hard anti affinity object %s init: %w", p, err)
		}
		instanceStatus, err := obj.Status(ctx)
		if err != nil {
			return fmt.Errorf("hard anti affinity object %s status: %w", p, err)
		}
		if ctx.Err() != nil {
			// The deadline came during the read: the status
			// returned can be the last one written, outdated.
			return fmt.Errorf("hard anti affinity object %s status not read before the deadline: %w", p, context.Cause(ctx))
		}
		switch instanceStatus.Avail {
		case status.Down:
		case status.StandbyUp:
		case status.StandbyDown:
		case status.NotApplicable:
		default:
			return fmt.Errorf("hard anti affinity with %s is not satisfied (currently %s). use --force-affinity to start anyway", p, instanceStatus.Avail)
		}
	}
	return nil
}

func (t *actor) abortStartDrivers(ctx context.Context, resources resource.Drivers) (err error) {
	sb := statusbus.FromContext(ctx)
	added := 0
	q := make(chan bool, len(resources))
	var wg sync.WaitGroup
	var resourcesToDo resource.Drivers
	for _, r := range resources {
		if err := r.GetConfigurationError(); err != nil {
			return fmt.Errorf("%s: configuration error prevents abort test: %s", r.RID(), err)
		}
		if r.IsDisabled() {
			continue
		}
		var v bool
		v, err = t.isEncapNodeMatchingResource(r)
		if err != nil {
			return fmt.Errorf("%s: error prevents abort test: %s", r.RID(), err)
		} else if !v {
			continue
		}

		currentState := sb.Get(r.RID())
		if currentState.Is(status.Up, status.StandbyUp) {
			continue
		}
		resourcesToDo = append(resourcesToDo, r)
	}
	for _, r := range resourcesToDo {
		wg.Add(1)
		added++
		go func() {
			t.abortWorker(ctx, r, q)
			wg.Done()
		}()
	}
	wg.Wait()
	var ret bool
	for i := 0; i < added; i = i + 1 {
		ret = ret || <-q
	}
	if ret {
		return fmt.Errorf("abort start")
	}
	return nil
}

func instanceStatusIcon(avail, overall status.T) string {
	var a, b string
	switch avail {
	case status.Undef:
		a = "?"
	case status.NotApplicable:
		a = "/"
	case status.Up:
		a = "O"
	case status.StandbyUp:
		a = "o"
	case status.Down:
		a = "X"
	case status.StandbyDown:
		a = "x"
	case status.Warn:
		a = "!"
	}
	switch overall {
	case status.Warn:
		b = "!"
	}
	return fmt.Sprintf("%s%s", a, b)
}

// actionSelectedRIDs returns the rids of the resources an action with a
// resource selection depends on: the selected resources, and the resources
// they require for this action via their <action>_requires keyword. The
// state of the latter gates the action, so it must be as fresh as the state
// of the resources the action works on.
func actionSelectedRIDs(resources resource.Drivers, action string) []string {
	rids := make([]string, 0, len(resources))
	for _, r := range resources {
		rids = append(rids, r.RID())
		for rid := range r.Requires(action).Requirements() {
			rids = append(rids, rid)
		}
	}
	return rids
}

// action runs fn on the resources of the action of ctx, and reports the
// action to the collector unless ctx already carries a report.
func (t *actor) action(ctx context.Context, fn resourceset.DoFunc) (err error) {
	if t.IsDisabled() {
		return t.disabledActionError(ctx)
	}
	ctx, done := t.beginCollectorAction(ctx, actioncontext.Props(ctx).Name)
	defer func() { done(err, recover()) }()
	return t.doAction(ctx, fn)
}

func (t *actor) doAction(ctx context.Context, fn resourceset.DoFunc) error {
	t.pg = t.pgConfig("")
	wd, _ := os.Getwd()
	action := actioncontext.Props(ctx)
	resourceSelector := resourceselector.FromContext(ctx, t)
	resources := resourceSelector.Resources()
	isDesc := resourceSelector.IsDesc()
	isActionForMaster := actioncontext.IsActionForMaster(ctx)
	encaperRIDsAddedForSelectedEncapResources := make([]string, 0)
	selectedEncapRIDs := make([]string, 0)

	barrier := resources.Barrier(actioncontext.To(ctx))
	if barrier != "" {
		t.log.Tracef("action barrier: %s", barrier)
	}

	// A selector naming a resource the object does not have asked for something
	// it cannot do. A selector filtering on a driver group or a pattern did
	// not: an object with no resource of that group has nothing to do, which
	// is not an error. So "om <obj> instance start --rid ip#12" is refused
	// where "om <obj> sync resync", which filters on the sync group, is a
	// no-op.
	if missing := resourceSelector.MissingRIDs(); len(missing) > 0 {
		return fmt.Errorf("resource does not exist: %s", strings.Join(missing, ", "))
	}

	for _, r := range resources {
		if r.IsEncap() {
			selectedEncapRIDs = append(selectedEncapRIDs, r.RID())
		}
	}
	if len(selectedEncapRIDs) > 0 {
		// add containers capable of encap to the selection
		for _, r := range t.Resources() {
			if _, ok := r.(resource.Encaper); ok {
				if !resources.HasRID(r.RID()) {
					encaperRIDsAddedForSelectedEncapResources = append(encaperRIDsAddedForSelectedEncapResources, r.RID())
				}
			}
		}
		resourceSelector.SelectRIDs(encaperRIDsAddedForSelectedEncapResources)
	}

	if !resourceSelector.IsZero() {
		// Tell the drivers which resources the action depends on, so the
		// status evaluations it runs before and after can spare the
		// provider api calls on the other ones.
		ctx = actioncontext.WithSelectedRIDs(ctx, t.path, actionSelectedRIDs(resourceSelector.Resources(), action.Name))
	}

	// The command line may hold secrets, which the log, and the action
	// lines reported to the collector from it, must not.
	argv := args.MaskSecrets(os.Args)
	logger := t.log.
		Attr("argv", argv).
		Attr("cwd", wd).
		Attr("action", action.Name).
		Attr("origin", env.Origin()).
		Attr("crm", "true")
	logger.Infof(">>> do %s %s (origin %s, session_id %s)", action.Name, argv, env.Origin(), xsession.SessionID())
	beginTime := time.Now()
	ctx = actioncontext.WithBeganAt(ctx, beginTime)
	ctx, stop := statusbus.WithContext(ctx, t.path)
	defer stop()
	defer func() {
		sb := statusbus.FromContext(ctx)
		statusIcon := sb.Get("avail").String()
		if overallStatus := sb.Get("overall"); overallStatus == status.Warn {
			statusIcon += ", with warnings"
		}
		logger.Attr("duration", time.Now().Sub(beginTime)).Infof("<<< done %s %s in %s, instance status is now %s", action.Name, argv, time.Now().Sub(beginTime), statusIcon)
	}()

	// daemon instance monitor updates
	t.announceProgressing(ctx)

	if mgr := pg.FromContext(ctx); mgr != nil {
		mgr.Register(t.pg)
	}

	// TODO: clarify timeouts: does start_timeout includes the eventual rollback,
	//       statusEval, postStartStopStatusEval, announceProgress "idle" and "failed"
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	ctxWithTimeout, cancelCtxWithTimeout := t.withActionTimeout(ctx)
	defer cancelCtxWithTimeout()

	// setStopped raises or lowers the flag saying the instance was stopped on
	// purpose, which is what tells the daemon whether it may start the
	// instance back on its own.
	//
	// A stop used to freeze the instance for that, which said more than it
	// meant: the frozen flag is how an operator says the daemon may not act
	// here, and an orchestration writing it left the operator unable to tell
	// their own decision from a side effect.
	setStopped := func() error {
		var (
			verb string
			fn   func() error
		)
		switch {
		case action.MarksStopped:
			verb, fn = "stopped", t.SetStopped
		case action.ClearsStopped:
			verb, fn = "wanted up", t.UnsetStopped
		default:
			return nil
		}
		if !resourceSelector.IsZero() {
			t.log.Tracef("skip flagging the instance %s: resource selection", verb)
			return nil
		}
		if !t.daemonMayStartOnItsOwn() {
			t.log.Tracef("skip flagging the instance %s: orchestrate value", verb)
			return nil
		}
		if env.HasDaemonMonitorOrigin() {
			t.log.Tracef("skip flagging the instance %s: action has daemon origin", verb)
			return nil
		}
		if v, err := t.Config().IsInEncapNodes(hostname.Hostname()); err != nil {
			return err
		} else if v {
			t.log.Tracef("skip flagging the instance %s: an encap node does not orchestrate ha start", verb)
			return nil
		}
		if err := fn(); err != nil {
			return err
		}
		t.log.Infof("instance %s", verb)
		return nil
	}

	if err := setStopped(); err != nil {
		_, _ = t.statusEval(ctxWithTimeout)
		t.announceFailure(ctxWithTimeout)
		return err
	}

	doEncap := func(ctx context.Context, r resource.Driver) error {
		encapContainer, ok := r.(resource.Encaper)
		if !ok {
			return nil
		}

		hostname := encapContainer.GetHostname()

		if !actioncontext.IsActionForSlave(ctx, hostname) && len(selectedEncapRIDs) == 0 {
			return nil
		}

		if actioncontext.MoveTo(ctx) != "" {
			if _, ok := r.(resource.Mover); ok {
				// let encap alone during live migrations
				return nil
			}
		}

		configFile := t.path.ConfigFile()
		rid := r.RID()

		if v, err := t.Config().IsInEncapNodes(hostname); err != nil {
			return err
		} else if !v {
			return nil
		}

		if e := t.encapAPI(ctx, encapContainer); e != nil && e.Supports(action.Name) {
			opts := encapapi.ActionOptions{
				Leader:          actioncontext.IsLeader(ctx),
				DisableRollback: actioncontext.IsRollbackDisabled(ctx),
				Force:           actioncontext.IsForce(ctx),
			}
			if actioncontext.RID(ctx) != "" || actioncontext.Tag(ctx) != "" || actioncontext.Subset(ctx) != "" || actioncontext.To(ctx) != "" {
				opts.RID = strings.Join(selectedEncapRIDs, ",")
			}
			return t.doEncapAPI(ctx, e, encapContainer, action.Name, rid, opts)
		}

		args := append([]string{encapContainer.GetOsvcRootPath(), t.path.String()}, "config", "mtime")
		envs := []string{
			xsession.SessionID().Var(),
			env.Origin().Var(),
		}
		if v := xsession.OrchestrationID().Var(); v != "" {
			envs = append(envs, v)
		}
		cmd, err := encapContainer.EncapCmd(ctx, args, envs, nil)
		if err != nil {
			return err
		}
		err = cmd.Run()
		if err != nil {
			if exitErr, ok := err.(exitcoder); ok {
				switch exitErr.ExitCode() {
				case xerrors.ExitCodeObjectNotFound:
					if err := t.installEncapConfig(ctx, encapContainer, configFile); err != nil {
						return fmt.Errorf("encap config install: %w", err)
					}
				case 127, 128:
					return ErrEncapAgentNotInstalled
				default:
					return fmt.Errorf("encap config mtime: %w", err)
				}
			}
		}

		options := make([]string, 0)
		if actioncontext.RID(ctx) != "" || actioncontext.Tag(ctx) != "" || actioncontext.Subset(ctx) != "" || actioncontext.To(ctx) != "" {
			options = append(options, "--rid", strings.Join(selectedEncapRIDs, ","))
		}
		if s := actioncontext.IsLeader(ctx); s {
			options = append(options, "--leader")
		}
		if s := actioncontext.IsRollbackDisabled(ctx); s {
			options = append(options, "--disable-rollback")
		}
		if s := actioncontext.IsForce(ctx); s {
			options = append(options, "--force")
		}
		if zerolog.GlobalLevel() == zerolog.DebugLevel {
			options = append(options, "--debug")
		}

		args = append([]string{encapContainer.GetOsvcRootPath(), t.path.String(), "instance", action.Name}, options...)
		cmd, err = encapContainer.EncapCmd(ctx, args, envs, nil)
		if err != nil {
			return err
		}
		if i, ok := cmd.(*exec.Cmd); ok {
			t.log.Infof("%s", strings.Join(i.Args, " "))
		}

		stderrPipe, err := cmd.StderrPipe()
		if err != nil {
			return fmt.Errorf("error creating StderrPipe: %w", err)
		}

		if err := cmd.Start(); err != nil {
			return fmt.Errorf("Error starting command: %w", err)
		}

		var wg sync.WaitGroup

		// Goroutine to read stderr line by line
		wg.Add(1)
		go func() {
			defer wg.Done()
			t.relayEncapLog(stderrPipe, rid)
		}()

		wg.Wait()
		return cmd.Wait()
	}

	// hostWrap does the action of the host on a resource, but on a container
	// selected only for the encap resources it runs.
	hostWrap := func(fn resourceset.DoFunc) resourceset.DoFunc {
		return func(ctx context.Context, r resource.Driver) error {
			if !isActionForMaster || slices.Contains(encaperRIDsAddedForSelectedEncapResources, r.RID()) {
				return nil
			}
			return fn(ctx, r)
		}
	}

	// encapStep does the action of the encap resources of a container up.
	encapStep := func(ctx context.Context, r resource.Driver) error {
		if _, ok := r.(resource.Encaper); !ok {
			return nil
		}
		sb := statusbus.FromContext(ctx)
		if !sb.Get(r.RID()).Is(status.Up, status.StandbyUp) {
			return nil
		}
		err := doEncap(ctx, r)
		if errors.Is(err, ErrEncapAgentNotInstalled) {
			r.Log().Warnf("%s: continue anyway", err)
			return nil
		}
		return err
	}

	progressWrap := func(fn resourceset.DoFunc) resourceset.DoFunc {
		return func(ctx context.Context, r resource.Driver) error {
			if err := r.GetConfigurationError(); err != nil {
				r.Log().Warnf("skip resource with configuration error: %s", err)
				return nil
			}
			if v, err := t.isEncapNodeMatchingResource(r); err != nil {
				return err
			} else if !v {
				return nil
			}
			logger := t.log.Attr("rid", r.RID())
			ctx = logger.WithContext(ctx)
			err := fn(ctx, r)
			switch {
			case errors.Is(err, resource.ErrDisabled):
				err = nil
			case errors.Is(err, resource.ErrActionNotSupported):
				err = nil
			}
			return err
		}
	}

	linkWrap := func(fn resourceset.DoFunc) resourceset.DoFunc {
		return func(ctx context.Context, r resource.Driver) error {
			if linkNameser, ok := r.(resource.LinkNameser); !ok {
				// No resource can depend on resource r.
				// e.g. a fs.flag resource does not expose link names, i.e. not linkable.
				return fn(ctx, r)
			} else {
				// Other resources can depend on resource r.
				// e.g. a "container#1" container.docker resource can be required by ip.cni resources.

				names := linkNameser.LinkNames()             // e.g. [container#1] link names of a "container#1" container.docker resource
				dependentRIDs := resources.LinkersRID(names) // e.g. [ip#1 ip#2] two ip.cni resources with netns=container#1

				if len(dependentRIDs) == 0 {
					return fn(ctx, r)
				}

				onDependantResource := func(fn resourceset.DoFunc) resourceset.DoFunc {
					return func(ctx context.Context, r resource.Driver) error {
						if !slices.Contains(dependentRIDs, r.RID()) {
							// don't execute fn: the resource is not dependent on the linkNameser
							return nil
						}
						return fn(ctx, r)
					}
				}

				// The errors of the linkers are theirs: the set of r
				// does not ignore them as the error of r, r optional.
				doDependentResources := func() error {
					return resourceset.Linked(t.ResourceSets().Do(ctx, resourceSelector, barrier, "linked-"+action.Name, progressWrap(onDependantResource(fn))))
				}

				if isDesc {
					// On descending actions, do action on linkers first.
					// e.g. stop ip#2 ip#1 container#1
					if err := doDependentResources(); err != nil {
						return err
					}
					if err := fn(ctx, r); err != nil {
						return err
					}
				} else {
					// On ascending actions, do action on linkers last.
					// e.g. start container#1 ip#1 ip#2
					//
					// The linkers of an optional resource that failed
					// are still acted on, as in v2: one that can not
					// start without it fails on its own, and is not
					// optional for being linked to it.
					err := fn(ctx, r)
					if err != nil && !r.IsOptional() {
						return err
					}
					if depErr := doDependentResources(); depErr != nil {
						return depErr
					}
					return err
				}
				return nil
			}
		}
	}

	// The triggers of the DEFAULT section run once around the action, as
	// in v2: before the checks that may abort a start and before the first
	// resource, then after the last one. A selection that selects nothing
	// has no action to run them around.
	runsTriggers := action.Triggers != "" && (resourceSelector.IsZero() || len(resources) > 0)
	if runsTriggers {
		if err := t.actionTriggers(ctxWithTimeout, trigger.Pre); err != nil {
			t.log.Errorf("%s", err)
			_, _ = t.statusEval(ctxWithTimeout)
			t.announceFailure(ctxWithTimeout)
			return err
		}
	}

	// Pre action resource evaluation.
	// For action requirements like fs#1(up)
	var evaluated sync.Map
	t.ResourceSets().Do(ctxWithTimeout, t, "", "pre-"+action.Name+" status", func(ctx context.Context, r resource.Driver) error {
		if v, err := t.isEncapNodeMatchingResource(r); err != nil {
			return err
		} else if !v {
			return nil
		}

		for requiredRID := range r.Requires(action.Name).Requirements() {
			if _, ok := evaluated.Load(requiredRID); ok {
				continue
			}
			requiredResource := t.getConfiguredResourceByID(requiredRID)
			if requiredResource == nil {
				continue
			}
			resource.EvalStatus(ctx, requiredResource)
			evaluated.Store(requiredRID, true)
		}
		rid := r.RID()
		resource.EvalStatus(ctx, r)
		evaluated.Store(rid, true)
		return nil
	})

	if err := t.abortStart(ctxWithTimeout, resources); err != nil {
		_, _ = t.statusEval(ctxWithTimeout)
		t.announceIdle(ctxWithTimeout)
		return err
	}
	if err := abortSyncTo(ctx); err != nil {
		t.announceIdle(ctxWithTimeout)
		return err
	}
	// The syncs of a sync update or full copy from snapshots taken at one
	// moment, before the first transfer, released after the last, before
	// the status of the instance is evaluated again.
	releaseSyncs := func() {}
	if action.Name == actioncontext.SyncUpdate.Name || action.Name == actioncontext.SyncFull.Name {
		release, err := t.prepareSync(ctxWithTimeout, resourceSelector.Resources())
		if err != nil {
			_, _ = t.statusEval(ctxWithTimeout)
			t.announceFailure(ctxWithTimeout)
			return err
		}
		releaseSyncs = sync.OnceFunc(release)
		defer releaseSyncs()
	}
	if action.PG {
		if pgErr := t.registerNamespacePG(ctxWithTimeout); pgErr != nil {
			t.log.Warnf("register namespace pg: %s", pgErr)
		}
		if pgErr := t.registerObjectPG(ctxWithTimeout); pgErr != nil {
			t.log.Warnf("register object pg: %s", pgErr)
		}
	}
	// The encap resources run in what the host makes of the container:
	// started once the host action is done, its resources depending on the
	// container started with it, as the address an ip.netns gives it, and
	// stopped before the host action takes them away. A host resource to
	// start after an encap one says so with start_requires.
	passes := []struct {
		name string
		fn   resourceset.DoFunc
	}{
		{"link-" + action.Name, progressWrap(linkWrap(hostWrap(fn)))},
		// Named link- too, and linked the same way, for the resources
		// linked to a container to be reached with it, as in the host
		// pass: a barrier on one of them is hit right after the
		// container, not before it nor never.
		{"link-encap-" + action.Name, progressWrap(linkWrap(encapStep))},
	}
	if isDesc {
		passes[0], passes[1] = passes[1], passes[0]
	}
	var actionErr error
	for _, pass := range passes {
		actionErr = t.ResourceSets().Do(ctxWithTimeout, resourceSelector, barrier, pass.name, pass.fn)
		if actionErr != nil && !errors.Is(actionErr, resource.ErrBarrier) {
			break
		}
	}
	releaseSyncs()
	if runsTriggers && (actionErr == nil || errors.Is(actionErr, resource.ErrBarrier)) {
		// A blocking post trigger that fails fails the action, as the
		// error of a resource does: a start and a provision are rolled
		// back.
		if err := t.actionTriggers(ctxWithTimeout, trigger.Post); err != nil {
			t.log.Errorf("%s", err)
			actionErr = err
		}
	}
	if err := actionErr; errors.Is(err, resource.ErrBarrier) {
		// pass
	} else if err != nil {
		if t.needRollback(ctxWithTimeout) {
			if rb := actionrollback.FromContext(ctxWithTimeout); rb != nil {
				t.Log().Infof("rollback")
				ctxWithTimeout, cancelCtxWithTimeout := t.withRollbackTimeout(ctx)
				defer cancelCtxWithTimeout()
				if errRollback := rb.Rollback(ctxWithTimeout); errRollback != nil {
					t.Log().Errorf("rollback: %s", errRollback)
				}
			}
		}
		ctxWithTimeout, cancelCtxWithTimeout = t.withPostActionStatusTimeout(ctx)
		defer cancelCtxWithTimeout()
		_, _ = t.statusEval(ctxWithTimeout)
		t.announceFailure(ctxWithTimeout)
		return err
	}

	if err := t.finalSync(ctx); err != nil {
		// The instance was stopped for a destination to start on its copy of
		// the data, older than the instance's: started back here, the object
		// keeps the newest data rather than move without it.
		t.log.Errorf("%s: start the instance back", err)
		t.startBack(ctx)
		ctxWithTimeout, cancelCtxWithTimeout = t.withPostActionStatusTimeout(ctx)
		defer cancelCtxWithTimeout()
		_, _ = t.statusEval(ctxWithTimeout)
		t.announceFailure(ctxWithTimeout)
		return err
	}

	// The action is done without error: start a new timeout for the status
	// evaluation. It starts after the final sync, which can copy data for
	// minutes: started before, it left the evaluation no time.
	ctxWithTimeout, cancelCtxWithTimeout = t.withPostActionStatusTimeout(ctx)
	defer cancelCtxWithTimeout()

	if action.Order.IsDesc() {
		t.PGClean(ctxWithTimeout)
	}
	err := t.postStartStopStatusEval(ctxWithTimeout)
	if removesPG(ctx, isActionForMaster) {
		// After the status evaluation: the check of an app runs in its
		// process group, which it would make again, uncapped and empty,
		// to outlive a purge.
		t.pgRemove()
	}
	if err == nil {
		t.announceIdle(ctxWithTimeout)
	} else {
		t.log.Errorf("%s", err)
		t.announceFailure(ctxWithTimeout)
	}
	return err
}

func (t *actor) postStartStopStatusEval(ctx context.Context) error {
	action := actioncontext.Props(ctx)
	instStatus, cut, err := t.statusEvalCut(ctx)
	if err != nil {
		return err
	}
	// A start or a stop whose closing evaluation reached its deadline
	// fails, also when it acts on part of the instance: a resource
	// selection, an encap selection, or a step of another action. The
	// resources not read are undef, and nothing tells the action did what
	// it should. statusEvalCut sets its own deadline, status_timeout,
	// under the one of ctx: the cause of the deadline that cut the
	// evaluation, if any, comes from statusEvalCut, not from ctx.
	if cut != nil {
		switch action.Name {
		case "start", "stop":
			return fmt.Errorf("the %s action returned no error, but its status evaluation reached its deadline (%s): end avail status is %s", action.Name, cut, instStatus.Avail)
		}
	}
	if actioncontext.HasResourceSelector(ctx) {
		// don't verify instance avail if a resource selection was requested
		return nil
	}
	if actioncontext.IsStep(ctx) {
		// A step of another action acts on part of the instance: the
		// stop ending a provision leaves what was up before, the steps
		// of a restore leave the heads up.
		return nil
	}
	if len(actioncontext.Slaves(ctx)) > 0 || actioncontext.AllSlaves(ctx) || actioncontext.Master(ctx) {
		// don't verify instance avail if a encap selection was requested
		return nil
	}
	availError := func() error {
		return fmt.Errorf("the %s action returned no error but end avail status is %s", action.Name, instStatus.Avail)
	}
	switch action.Name {
	case "stop":
		switch instStatus.Avail {
		case status.Down, status.StandbyUp, status.StandbyUpWithDown, status.NotApplicable, status.StandbyDown:
		default:
			return availError()
		}
	case "start":
		switch instStatus.Avail {
		case status.Up, status.NotApplicable, status.StandbyUpWithUp:
		default:
			return availError()
		}
	}
	return nil
}

// daemonMayStartOnItsOwn says the daemon starts this object without being
// asked to, which is what makes the stopped flag needed: without it, the next
// ha decision would undo a stop the operator asked for.
func (t *actor) daemonMayStartOnItsOwn() bool {
	switch t.Orchestrate() {
	case "ha", "start":
		return true
	default:
		return false
	}
}

// finalSync sends, once the instance is stopped, the sync resources
// replicating to the nodes the stop names, as a switch asks of its source:
// the destination starts on its copy of the data, which holds the writes
// since the last sync only if they are sent now. The replication of a zfs
// dataset is sent, a snapshot freezing it mounted or not. A sync reading files
// through a mount point is sent when the resource mounting its source is
// standby, mounted still once the instance is stopped, and said not sent
// otherwise, with the standby that would let it be.
//
// It runs before the status of the stopped instance is read and published,
// the destination starting as soon as the object is down.
// abortSyncTo refuses a stop sending the syncs of the instance to a node
// while it stops only some of its resources, selected by a resource or an
// encapsulation selector: the syncs would send the data of resources still
// running.
func abortSyncTo(ctx context.Context) error {
	if len(actioncontext.SyncTo(ctx)) == 0 || actioncontext.Props(ctx).Name != "stop" {
		return nil
	}
	if actioncontext.HasResourceSelector(ctx) || actioncontext.Master(ctx) || actioncontext.AllSlaves(ctx) || len(actioncontext.Slaves(ctx)) > 0 {
		return fmt.Errorf("--sync-to sends the syncs of a stopped instance: it can not be combined with a resource or encapsulation selector")
	}
	return nil
}

func (t *actor) finalSync(ctx context.Context) error {
	nodes := actioncontext.SyncTo(ctx)
	if len(nodes) == 0 || actioncontext.Props(ctx).Name != "stop" {
		return nil
	}
	for _, r := range t.Resources() {
		if r.IsDisabled() {
			continue
		}
		var targets []string
		switch i := r.(type) {
		case resource.FinalSyncer:
			targets = selectNodes(nodes, i.FinalSyncsTo)
		case resource.PeerSyncer:
			targets = selectNodes(nodes, i.SyncsTo)
			if len(targets) == 0 {
				continue
			}
			if holder := mountHolding(t.Resources(), i.SyncSource()); holder == nil || !holder.IsStandby() {
				t.log.Warnf("%s", finalSyncHint(r.RID(), i.SyncSource(), targets, holder))
				continue
			}
		}
		if len(targets) == 0 {
			continue
		}
		t.log.Infof("%s: final sync to %s", r.RID(), strings.Join(targets, ", "))
		syncCtx := actioncontext.WithTarget(ctx, targets)
		syncCtx = actioncontext.WithFinalSync(syncCtx, true)
		if err := resource.Update(syncCtx, r); err != nil {
			return fmt.Errorf("%s: final sync to %s: %w", r.RID(), strings.Join(targets, ", "), err)
		}
	}
	return nil
}

// startBack starts again the resources a stop stopped, after the final sync
// it was stopped for failed: in the order of a start, and on a best effort,
// what does not start saying so in the status.
func (t *actor) startBack(ctx context.Context) {
	startCtx := actioncontext.WithProps(ctx, actioncontext.Start)
	selector := resourceselector.FromContext(startCtx, t)
	if err := t.ResourceSets().Do(startCtx, selector, "", "start back", func(ctx context.Context, r resource.Driver) error {
		if err := resource.Start(ctx, r); err != nil && !errors.Is(err, resource.ErrActionNotSupported) {
			return err
		}
		return nil
	}); err != nil {
		t.log.Errorf("start back: %s", err)
	}
}

// selectNodes returns the nodes a function says yes to.
func selectNodes(nodes []string, fn func(string) bool) []string {
	l := make([]string, 0, len(nodes))
	for _, nodename := range nodes {
		if fn(nodename) {
			l = append(l, nodename)
		}
	}
	return l
}

// mountHolding returns the resource whose mount point holds the path, the
// deepest one, or nil when none does.
func mountHolding(resources resource.Drivers, p string) resource.Driver {
	type header interface {
		Head() string
	}
	var (
		found resource.Driver
		depth int
	)
	for _, r := range resources {
		i, ok := r.(header)
		if !ok || r.IsDisabled() {
			continue
		}
		head := filepath.Clean(i.Head())
		if head == "" || head == "." {
			continue
		}
		if cp := filepath.Clean(p); cp != head && !strings.HasPrefix(cp, head+"/") {
			continue
		}
		if len(head) > depth {
			found, depth = r, len(head)
		}
	}
	return found
}

// finalSyncHint says why a sync is not sent to the destination of a switch,
// and how it could be: it reads the files through a mount point the stop
// unmounts, which a standby resource keeps mounted.
func finalSyncHint(rid, src string, targets []string, holder resource.Driver) string {
	s := fmt.Sprintf("%s: not sent to %s before the switch, the writes since its last run left behind: it reads %s, unmounted by the stop", rid, strings.Join(targets, ", "), src)
	if holder != nil {
		return s + fmt.Sprintf(". A standby %s, mounted still once the instance is stopped, would let the switch send it", holder.RID())
	}
	return s + ". A standby resource mounting it, mounted still once the instance is stopped, would let the switch send it"
}

// disabledActionError returns the error of the action of ctx on the disabled
// instance, which does nothing: ErrDisabled, unless it is an unprovision
// and resources of the instance are recorded provisioned. Done, it would let
// a purge delete the object with its storage left on the node, which nothing
// would point at anymore: the instance has to be enabled first.
func (t *actor) disabledActionError(ctx context.Context) error {
	if actioncontext.Props(ctx).Name != "unprovision" {
		return ErrDisabled
	}
	var rids []string
	for _, r := range t.Resources() {
		if resource.RecordedProvisioned(r) {
			rids = append(rids, r.RID())
		}
	}
	if len(rids) == 0 {
		return ErrDisabled
	}
	return fmt.Errorf("object instance is disabled, with provisioned resources %s: enable it to unprovision", strings.Join(rids, ","))
}
