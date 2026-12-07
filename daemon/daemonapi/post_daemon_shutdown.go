package daemonapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/opensvc/om3/v3/core/clusternode"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/converters"
	"github.com/opensvc/om3/v3/util/errcontext"
	"github.com/opensvc/om3/v3/util/pubsub"
)

// daemonShutdowns has the daemon shutdowns of this node run one at a time.
// It is not a field of DaemonAPI: each listener has its own, and two
// requests may come through two listeners, as the one of the unit ExecStop
// and the one a peer relays.
var daemonShutdowns = struct {
	// gate is held by the daemon shutdown running.
	gate chan struct{}

	// succeeded says a daemon shutdown succeeded: the daemon is stopping,
	// and nothing is left to shut down. It is read and set by the holder
	// of the gate.
	succeeded bool
}{gate: make(chan struct{}, 1)}

func (a *DaemonAPI) PostDaemonShutdown(ctx echo.Context, nodename string, params api.PostDaemonShutdownParams) error {
	if v, err := assertRoot(ctx); !v {
		return err
	}

	nodename = a.parseNodename(nodename)
	if nodename == a.localhost {
		return a.localPostDaemonShutdown(ctx, params)
	} else if !clusternode.Has(nodename) {
		return JSONProblemf(ctx, http.StatusBadRequest, "Invalid nodename", "field 'nodename' with value '%s' is not a cluster node", nodename)
	}
	c, err := a.newProxyClient(ctx, nodename)
	if err != nil {
		return JSONProblemf(ctx, http.StatusInternalServerError, "New client", "%s: %s", nodename, err)
	}
	resp, err := c.PostDaemonShutdownWithResponse(ctx.Request().Context(), nodename, &params)
	if err != nil {
		return JSONProblemf(ctx, http.StatusInternalServerError, "Request peer", "%s: %s", nodename, err)
	} else if len(resp.Body) > 0 {
		return ctx.JSONBlob(resp.StatusCode(), resp.Body)
	}
	return nil
}

// localPostDaemonShutdown shuts down all local instances and transitions the daemon
// to a stop state upon success.
//
// It shuts down vol and svc objects then stop the daemon with following steps:
//   - announces node monitor state shutting
//   - sets local expect shutdown for vol and svc objects, whatever their
//     monitor state: the instance monitor lets the action running end, and
//     drops the orchestration in progress
//   - waits for vol and svc objects to reach monitor state shutdown
//   - announces node monitor state shutdown
//   - publishes DaemonCtl stop
//
// On unexpected errors it reverts pending local expect, and announces node monitor state shutdown failed.
//
// A request received while another daemon shutdown runs waits for its end,
// within its own duration: it is answered the success of that one, or runs
// after one that failed, as a request received just after it would.
// A request whose requester is gone before its turn comes is dropped.
func (a *DaemonAPI) localPostDaemonShutdown(eCtx echo.Context, params api.PostDaemonShutdownParams) error {
	var (
		log             = LogHandler(eCtx, "PostDaemonShutdown")
		orchestrationID = uuid.New()
		shutdownCancel  context.CancelFunc
		shutdownCtx     = context.Background()

		// shutdownWaiting is a map of instance paths where shutdown has been requested but has not yet occurred
		shutdownWaiting = make(map[naming.Path]struct{})

		// shutdownFail is a list of local instances that failed to shut down.
		shutdownFail = make([]naming.Path, 0)

		// pathsToResetOnFailure is a list of local instance paths where "local expect"
		// was set to shut down. If the daemon fails to shut down, it won't be stopped,
		// so we need to reset the "local expect" of the local instance to "none".
		pathsToResetOnFailure = make([]naming.Path, 0)
	)
	if params.Duration != nil {
		if v, err := converters.Duration.Convert(*params.Duration); err != nil {
			log.Infof("invalid parameter: field 'duration' with value '%s' validation error: %s", *params.Duration, err)
			return JSONProblemf(eCtx, http.StatusBadRequest, "Invalid parameter", "field 'duration' with value '%s' validation error: %s", *params.Duration, err)
		} else if timeout := *v.(*time.Duration); timeout > 0 {
			shutdownCtx, shutdownCancel = context.WithTimeout(shutdownCtx, timeout)
			defer shutdownCancel()
		}

	}

	// Two shutdowns running at once undo each other: an instance takes
	// the id of one, which the other waits for until its timeout, to
	// revert the instance and announce the node shutdown failed under
	// the one going on, and an instance shutting down for one is not
	// asked nor waited by the other, which stops the daemon under it.
	// So this one waits for the end of the one running, as OpenSVC v2
	// does. It is not refused: the stop of the unit promoted to a
	// shutdown when the system stops would return at once, and systemd
	// would end the daemon under the shutdown running.
	select {
	case daemonShutdowns.gate <- struct{}{}:
	default:
		log.Infof("a daemon shutdown is running: wait for its end")
		select {
		case daemonShutdowns.gate <- struct{}{}:
		case <-shutdownCtx.Done():
			// Nothing is announced nor reverted: nothing was asked,
			// and the shutdown running goes on.
			log.Errorf("failure: waiting for the end of the daemon shutdown running: %s", shutdownCtx.Err())
			return JSONProblemf(eCtx, http.StatusInternalServerError, "daemon shutdown failure",
				"cannot stop daemon: waiting for the end of the daemon shutdown running: %s", shutdownCtx.Err())
		case <-eCtx.Request().Context().Done():
			// The requester is gone before anything was asked: a
			// shutdown started later, after the one running failed,
			// would be one nobody asks for anymore.
			log.Infof("the requester is gone while waiting for the end of the daemon shutdown running")
			return nil
		}
	}
	// The turn may be taken though the requester is gone: of the turn and
	// the leave both ready, either is selected, and a request not waiting
	// selects none. Nothing is asked yet here either, so the turn is given
	// back, for the same reason. A requester leaving later is not looked
	// at: a shutdown that started goes on.
	if eCtx.Request().Context().Err() != nil {
		<-daemonShutdowns.gate
		log.Infof("the requester is gone as the daemon shutdown takes its turn")
		return nil
	}
	defer func() { <-daemonShutdowns.gate }()

	// The daemon stopping after a shutdown that succeeded has nothing
	// left to shut down: the node state shutdown is not announced over
	// again, and the answer is the one of the shutdown that succeeded.
	if daemonShutdowns.succeeded {
		log.Infof("a daemon shutdown succeeded: the daemon is stopping")
		return JSONProblem(eCtx, http.StatusOK, "a daemon shutdown succeeded: the daemon is stopping", "")
	}

	a.announceNodeState(log, node.MonitorStateShutdownProgress)

	sub := a.Bus.Sub(fmt.Sprintf("api.post_daemon_shutdown %s", eCtx.Get("uuid")))
	sub.AddFilter(&msgbus.InstanceMonitorUpdated{}, a.LabelLocalhost)
	sub.Start()
	defer func() {
		if err := sub.Stop(); err != nil {
			log.Errorf("sub stop %s", err)
		}
	}()

	getMonitorStates := func() map[naming.Path]instance.MonitorState {
		result := make(map[naming.Path]instance.MonitorState)
		for p, instanceMonitor := range instance.MonitorData.GetByNode(a.localhost) {
			switch p.Kind {
			case naming.KindSvc, naming.KindVol:
				result[p] = instanceMonitor.State
			default:
				// skipped (not svc or vol)
				continue
			}
		}
		return result
	}

	onInstanceMonitorUpdated := func(e *msgbus.InstanceMonitorUpdated) {
		if _, ok := shutdownWaiting[e.Path]; !ok {
			// not waiting => skipped
			return
		}
		if e.Value.OrchestrationID != orchestrationID {
			// An update published before the instance monitor took this
			// shutdown, as the shutdown failed state of a former one
			// still queued, says nothing of this one: the monitor
			// takes the id of the shutdown as it accepts it.
			return
		}
		switch e.Value.State {
		case instance.MonitorStateShutdownSuccess:
			delete(shutdownWaiting, e.Path)
		case instance.MonitorStateShutdownFailure:
			delete(shutdownWaiting, e.Path)
			shutdownFail = append(shutdownFail, e.Path)
		default:
			return
		}
		var waiting []string
		for p := range shutdownWaiting {
			waiting = append(waiting, p.String())
		}
		logP := naming.LogWithPath(log, e.Path)
		if len(waiting) > 0 {
			logP.Infof("the local instance '%s' is %s. Remaining local instances waiting for shutdown: %s", e.Path, e.Value.State, waiting)
		} else {
			logP.Infof("the local instance '%s' is %s", e.Path, e.Value.State)
		}
	}

	resetLocalExpectOnError := func(l ...naming.Path) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()

		for _, p := range l {
			// The instance monitor is gone with its instance: nothing
			// is left to revert, nor to answer.
			if instance.MonitorData.GetByPathAndNode(p, a.localhost) == nil {
				continue
			}
			// The local expect of the monitor published is not read:
			// the instance monitor took the shutdown of every path
			// given here, and publishes it with its next delayed update,
			// after it answered. Read before, the monitor published is
			// the one from before the request, and the instance was
			// left shutting down under a daemon going on.
			//
			// No local expect is set: the instance monitor is asked
			// to undo this shutdown, and gives back the local expect
			// it left for it, or none to an instance the shutdown
			// took down. Only the monitor knows it: the one
			// published lags it, and an instance whose ask timed out
			// may never have taken the shutdown, or take it later,
			// the ask still queued, this request queued after. A
			// monitor not in the local expect shutdown of this
			// shutdown keeps what it has: a value set from here
			// would overwrite the one of a monitor started again,
			// or changed since.
			//
			// No candidate orchestration id: the one of the shutdown
			// is the one the revert ends, which the instance monitor
			// drops with the local expect shutdown.
			value := instance.MonitorUpdate{RevertShutdownID: orchestrationID}
			msg, setImonErr := msgbus.NewSetInstanceMonitorWithErr(ctx, p, a.localhost, value)

			naming.LogWithPath(log, p).Warnf("revert %s local expect %s", p, instance.MonitorLocalExpectShutdown)
			a.Bus.Pub(msg, pubsub.Label{"namespace", p.Namespace}, pubsub.Label{"path", p.String()}, labelOriginAPI)

			if err := setImonErr.Receive(); err != nil {
				log.Warnf("can't revert %s local expect %s: %s", p, instance.MonitorLocalExpectShutdown, err)
			}
		}
	}

	log.Infof("prepare objects to accept local expect shutdown")
	// The asks are published first, then their answers are waited for
	// together: an instance monitor running an action reads no request
	// until the action ends, and waited for one after the other, each
	// would delay the ask of the next ones.
	askCtx, askCancel := context.WithTimeout(shutdownCtx, time.Second)
	defer askCancel()
	asks := make(map[naming.Path]errcontext.ErrReceiver)
	for p, state := range getMonitorStates() {
		logP := naming.LogWithPath(log, p)
		// An instance whose configuration is not known, as one being
		// deleted, is asked like the others: only a disabled one is not.
		if cfg := instance.ConfigData.GetByPathAndNode(p, a.localhost); cfg != nil && cfg.ActorConfig != nil && cfg.IsDisabled {
			logP.Tracef("shutdown skipped on disabled local instance")
			continue
		}
		// Every instance is asked, whatever its state: one running an
		// action, or in a step of an orchestration, was neither asked
		// nor waited for, and the daemon was stopped under it. No
		// state is set with the ask: the instance monitor knows if an
		// action runs, which it lets end before the shutdown, and
		// set idle under it, the shutdown ran along the action.
		logP.Infof("ask '%s' to shutdown (current state is %s)", p, state)

		localExpectShutdown := instance.MonitorLocalExpectShutdown
		value := instance.MonitorUpdate{
			CandidateOrchestrationID: orchestrationID,
			LocalExpect:              &localExpectShutdown,
		}
		msg, setImonErr := msgbus.NewSetInstanceMonitorWithErr(askCtx, p, a.localhost, value)

		a.Bus.Pub(msg, pubsub.Label{"namespace", p.Namespace}, pubsub.Label{"path", p.String()}, labelOriginAPI)

		// Reverted on a failure whatever the answer: an ask not
		// answered in time stays queued, and the instance monitor
		// may take the shutdown after.
		pathsToResetOnFailure = append(pathsToResetOnFailure, p)
		asks[p] = setImonErr
	}
	for p, setImonErr := range asks {
		logP := naming.LogWithPath(log, p)
		err := setImonErr.Receive()
		switch {
		case err == nil:
		case errors.Is(err, context.DeadlineExceeded) && shutdownCtx.Err() == nil:
			// The ask is not refused: it stays queued, and the
			// instance monitor, as one running an action, takes it
			// when it reads it. The instance is waited for like the
			// others, within the duration of the shutdown.
			logP.Infof("%s did not answer the local expect shutdown yet: wait for it", p)
		default:
			logP.Errorf("failure: %s refused local expect shutdown: %s", p, err)
			a.announceNodeState(log, node.MonitorStateShutdownFailure)
			// The instances asked, the one refusing included, are
			// reverted: the daemon goes on running them.
			resetLocalExpectOnError(pathsToResetOnFailure...)
			return JSONProblemf(eCtx, http.StatusInternalServerError, "daemon shutdown failure",
				"%s refused local expect shutdown: %s", p, err)
		}
		shutdownWaiting[p] = struct{}{}
	}

	if len(shutdownWaiting) == 0 {
		log.Infof("no local instances pending shutdown: daemon will stop immediately")
		daemonShutdowns.succeeded = true
		a.announceNodeState(log, node.MonitorStateShutdownSuccess)
		a.Bus.Pub(&msgbus.DaemonCtl{Component: "daemon", Action: "stop"},
			pubsub.Label{"id", "daemon"}, a.LabelLocalhost, labelOriginAPI)
		log.Infof("succeed")
		return JSONProblem(eCtx, http.StatusOK, "no local instances pending shutdown: daemon will stop immediately", "")
	}
	log.Infof("waiting for local instances to shut down")
	for {
		select {
		case i := <-sub.C:
			switch e := i.(type) {
			case *msgbus.InstanceMonitorUpdated:
				onInstanceMonitorUpdated(e)
				if len(shutdownWaiting) > 0 {
					// some local instance shut down are still pending
					continue
				}
				if len(shutdownFail) == 0 { // all local instance shut down occurred and no failures.
					log.Infof("all local instances are in the shutdown state: daemon will stop immediately")
					daemonShutdowns.succeeded = true
					a.announceNodeState(log, node.MonitorStateShutdownSuccess)
					a.Bus.Pub(&msgbus.DaemonCtl{Component: "daemon", Action: "stop"},
						pubsub.Label{"id", "daemon"}, a.LabelLocalhost, labelOriginAPI)
					log.Infof("succeed")
					return JSONProblem(eCtx, http.StatusOK, "all local instances are in the shutdown state: daemon will stop immediately", "")
				}
				// all local instance shut down occurred but some has failed to shut down.
				log.Errorf("failed to shut down local instances: %v", shutdownFail)
				a.announceNodeState(log, node.MonitorStateShutdownFailure)
				resetLocalExpectOnError(pathsToResetOnFailure...)
				return JSONProblemf(eCtx, http.StatusInternalServerError, "daemon shutdown failure",
					"cannot stop daemon: failed to shut down local instances: %v", shutdownFail)
			}
		case <-shutdownCtx.Done():
			log.Errorf("failure: %s", shutdownCtx.Err())
			a.announceNodeState(log, node.MonitorStateShutdownFailure)
			resetLocalExpectOnError(pathsToResetOnFailure...)
			return JSONProblemf(eCtx, http.StatusInternalServerError, "daemon shutdown failure",
				"cannot stop daemon: waiting for local instances to shut down: %s", shutdownCtx.Err())
		}
	}
}
