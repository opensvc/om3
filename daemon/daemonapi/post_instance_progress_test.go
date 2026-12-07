package daemonapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/daemon/daemonauth"
	"github.com/opensvc/om3/v3/daemon/daemonctx"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/peercred"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/pubsub"
)

// A command killed reports no end of the action it reported running: the
// end of its process is published for the instance monitor, as the end of a
// command that reported its end is, the monitor telling them apart. The
// process of a command that reports a state it does not run an action in, as
// a failure, is not watched.
func TestTheEndOfAProcessReportingAnActionIsPublished(t *testing.T) {
	bus := pubsub.NewBus(t.Name())
	ctx, cancel := context.WithCancel(context.Background())
	bus.Start(ctx)
	t.Cleanup(func() {
		cancel()
		bus.Wait()
	})
	sub := bus.Sub(t.Name())
	sub.AddFilter(&msgbus.ProgressInstanceMonitor{})
	sub.Start()
	t.Cleanup(func() { _ = sub.Stop() })
	a := &DaemonAPI{Bus: bus, localhost: "node1", LabelLocalhost: pubsub.Label{"node", "node1"}}
	p := naming.Path{Namespace: "root", Kind: naming.KindSvc, Name: "obj"}

	// report posts the state as the command process does, and returns
	// the progress published.
	report := func(t *testing.T, process *exec.Cmd, sessionID uuid.UUID, state instance.MonitorState) *msgbus.ProgressInstanceMonitor {
		t.Helper()
		body := strings.NewReader(`{"state":"` + state.String() + `","session_id":"` + sessionID.String() + `"}`)
		req := httptest.NewRequest(http.MethodPost, "/", body)
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		if process != nil {
			req = req.WithContext(daemonctx.WithPeer(req.Context(), &peercred.T{PID: int32(process.Process.Pid)}))
		}
		rec := httptest.NewRecorder()
		eCtx := echo.New().NewContext(req, rec)
		eCtx.Set("logger", plog.NewDefaultLogger())
		eCtx.Set("strategy", daemonauth.StrategyUX)
		require.NoError(t, a.PostInstanceProgress(eCtx, p.Namespace, p.Kind, p.Name))
		require.Equal(t, http.StatusOK, rec.Code)
		return next(t, sub, true)
	}
	command := func(t *testing.T) *exec.Cmd {
		t.Helper()
		cmd := exec.Command("sleep", "60")
		require.NoError(t, cmd.Start())
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		return cmd
	}

	t.Run("a command killed during its action", func(t *testing.T) {
		cmd, sessionID := command(t), uuid.New()
		reported := report(t, cmd, sessionID, instance.MonitorStateStartProgress)
		assert.Equal(t, instance.MonitorStateStartProgress, reported.State)
		assert.False(t, reported.IsOrphaned)
		assert.Nil(t, next(t, sub, false), "nothing is published while the process runs")

		require.NoError(t, cmd.Process.Kill())
		orphaned := next(t, sub, true)
		assert.True(t, orphaned.IsOrphaned)
		assert.Equal(t, instance.MonitorStateIdle, orphaned.State)
		assert.Equal(t, sessionID, orphaned.SessionID.UUID())
		assert.Equal(t, p, orphaned.Path)
		assert.Equal(t, p.String(), orphaned.GetLabels()["path"], "the instance monitor filters on the path")
	})

	t.Run("a command reporting a failure", func(t *testing.T) {
		cmd := command(t)
		report(t, cmd, uuid.New(), instance.MonitorStateStartFailure)
		require.NoError(t, cmd.Process.Kill())
		assert.Nil(t, next(t, sub, false))
	})

	t.Run("a process not known", func(t *testing.T) {
		report(t, nil, uuid.New(), instance.MonitorStateStartProgress)
		assert.Nil(t, next(t, sub, false))
	})
}

// next returns the next progress published, expected or not: nil when none
// is within the time one is given.
func next(t *testing.T, sub *pubsub.Subscription, expected bool) *msgbus.ProgressInstanceMonitor {
	t.Helper()
	wait := 200 * time.Millisecond
	if expected {
		wait = 5 * time.Second
	}
	select {
	case i := <-sub.C:
		return i.(*msgbus.ProgressInstanceMonitor)
	case <-time.After(wait):
		if expected {
			t.Fatalf("no progress is published")
		}
		return nil
	}
}
