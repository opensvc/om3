package daemonapi

import (
	"net/http"

	"github.com/labstack/echo/v4"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/daemon/daemonauth"
	"github.com/opensvc/om3/v3/daemon/daemonctx"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/proc"
	"github.com/opensvc/om3/v3/util/pubsub"
	"github.com/opensvc/om3/v3/util/xsession"
)

func (a *DaemonAPI) PostInstanceProgress(ctx echo.Context, namespace string, kind naming.Kind, name string) error {
	if ok, err := assertStrategy(ctx, daemonauth.StrategyUX); !ok {
		return err
	}
	var (
		payload   = api.PostInstanceProgress{}
		isPartial bool
	)
	p, err := naming.NewPath(namespace, kind, name)
	if err != nil {
		JSONProblem(ctx, http.StatusBadRequest, "Invalid parameters", err.Error())
		return err
	}
	if err := ctx.Bind(&payload); err != nil {
		JSONProblem(ctx, http.StatusBadRequest, "Failed to json decode request body", err.Error())
		return err
	}
	state, ok := instance.StringToMonitorState[payload.State]
	if !ok {
		JSONProblemf(ctx, http.StatusBadRequest, "Invalid field", "state: %s", payload.State)
		return err
	}
	if payload.IsPartial != nil {
		isPartial = *payload.IsPartial
	}
	sessionID := xsession.NewSessionID(payload.SessionID)
	labels := []pubsub.Label{
		{"namespace", p.Namespace},
		{"path", p.String()},
		a.LabelLocalhost,
		labelOriginAPI,
	}
	a.Bus.Pub(&msgbus.ProgressInstanceMonitor{Path: p, Node: a.localhost, SessionID: sessionID, State: state, IsPartial: isPartial}, labels...)
	if state.IsDoing() {
		a.watchProgressReporter(ctx, p, sessionID, state, labels)
	}
	return ctx.JSON(http.StatusOK, nil)
}

// watchProgressReporter has the instance monitor told when the process
// reporting the action running ends.
//
// A command reports the end of its action as it reported its start. Killed,
// by a signal as the one of a terminal interrupt or of a session lost, or by
// the system out of memory, it reports nothing: the instance stayed in the
// state of its action, which every orchestration waits for the end of, the
// daemon shutdown included, until cleared by hand. The instance monitor
// drops the news of a command that reported its end, or of another command.
//
// The process is the peer of the connection, as the kernel recorded it: it
// waits for the answer of this request, so its pid is still its own when its
// end starts to be watched. It is watched from its report rather than
// looked for later, when something waits for the instance: its end is an
// event the kernel tells.
func (a *DaemonAPI) watchProgressReporter(ctx echo.Context, p naming.Path, sessionID xsession.ID, state instance.MonitorState, labels []pubsub.Label) {
	log := LogHandler(ctx, "PostInstanceProgress")
	peer := daemonctx.Peer(ctx.Request().Context())
	if peer == nil || peer.PID <= 0 {
		log.Tracef("%s: the process reporting %s is not known: its end is not watched", p, state)
		return
	}
	pid := int(peer.PID)
	exited, err := proc.New(pid).Exited()
	if err != nil {
		log.Warnf("%s: the end of the process %d reporting %s is not watched: %s", p, pid, state, err)
		return
	}
	go func() {
		<-exited
		a.Bus.Pub(&msgbus.ProgressInstanceMonitor{Path: p, Node: a.localhost, SessionID: sessionID, State: instance.MonitorStateIdle, IsOrphaned: true}, labels...)
	}()
}
