package daemonapi

import (
	"context"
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
	"github.com/opensvc/om3/v3/util/pubsub"
)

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
//   - sets local expect shutdown for vol and svc objects
//   - waits for vol and svc objects to reach monitor state shutdown
//   - announces node monitor state shutdown
//   - publishes DaemonCtl stop
//
// On unexpected errors it reverts pending local expect, and announces node monitor state shutdown failed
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

		// localExpectBefore is the local expect of each instance asked,
		// read before the ask, which a revert gives back.
		localExpectBefore = make(map[naming.Path]instance.MonitorLocalExpect)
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
			// The local expect is given back as it was before the ask,
			// not set to none: an instance whose ask timed out may never
			// have taken the shutdown, and keeps what it had, its
			// monitoring on, while one that takes it later, the ask
			// still queued, is reverted by this request queued after.
			//
			// No orchestration id: the one of the shutdown is the one
			// the revert ends, which the instance monitor drops with the
			// local expect shutdown.
			before := localExpectBefore[p]
			value := instance.MonitorUpdate{LocalExpect: &before}
			msg, setImonErr := msgbus.NewSetInstanceMonitorWithErr(ctx, p, a.localhost, value)

			naming.LogWithPath(log, p).Warnf("revert %s local expect %s to %s", p, instance.MonitorLocalExpectShutdown, before)
			a.Bus.Pub(msg, pubsub.Label{"namespace", p.Namespace}, pubsub.Label{"path", p.String()}, labelOriginAPI)

			if err := setImonErr.Receive(); err != nil {
				log.Warnf("can't revert %s local expect %s to %s: %s", p, instance.MonitorLocalExpectShutdown, before, err)
			}
		}
	}

	log.Infof("prepare objects to accept local expect shutdown")
	for p, state := range getMonitorStates() {
		logP := naming.LogWithPath(log, p)
		// An instance whose configuration is not known, as one being
		// deleted, is asked like the others: only a disabled one is not.
		if cfg := instance.ConfigData.GetByPathAndNode(p, a.localhost); cfg != nil && cfg.ActorConfig != nil && cfg.IsDisabled {
			logP.Tracef("shutdown skipped on disabled local instance")
			continue
		}
		// TODO: perhaps here we should shutdown all local instance that are not shutdown ?
		//       if !state.Is(instance.MonitorStateShutdown)
		if state.IsOneOf(instance.MonitorStateIdle) || state.IsOneOf(instance.MonitorStatesFailure...) {
			logP.Infof("ask '%s' to shutdown (current state is %s)", p, state)

			ctx, cancel := context.WithTimeout(shutdownCtx, time.Second)

			localExpectShutdown := instance.MonitorLocalExpectShutdown
			stateIdle := instance.MonitorStateIdle
			value := instance.MonitorUpdate{
				CandidateOrchestrationID: orchestrationID,
				LocalExpect:              &localExpectShutdown,
				State:                    &stateIdle,
			}
			msg, setImonErr := msgbus.NewSetInstanceMonitorWithErr(ctx, p, a.localhost, value)

			if mon := instance.MonitorData.GetByPathAndNode(p, a.localhost); mon != nil {
				localExpectBefore[p] = mon.LocalExpect
			}
			a.Bus.Pub(msg, pubsub.Label{"namespace", p.Namespace}, pubsub.Label{"path", p.String()}, labelOriginAPI)

			// Reverted on a failure whatever the answer: an ask not
			// answered in time stays queued, and the instance monitor
			// may take the shutdown after.
			pathsToResetOnFailure = append(pathsToResetOnFailure, p)

			err := setImonErr.Receive()
			cancel()

			if err != nil {
				logP.Errorf("failure: %s refused local expect shutdown: %s", p, err)
				a.announceNodeState(log, node.MonitorStateShutdownFailure)
				// The instances asked, the one refusing included, are
				// reverted: the daemon goes on running them.
				resetLocalExpectOnError(pathsToResetOnFailure...)
				return JSONProblemf(eCtx, http.StatusInternalServerError, "daemon shutdown failure",
					"%s refused local expect shutdown: %s", p, err)
			} else {
				shutdownWaiting[p] = struct{}{}
			}
		}
	}

	if len(shutdownWaiting) == 0 {
		log.Infof("no local instances pending shutdown: daemon will stop immediately")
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
