package daemonapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/errcontext"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/pubsub"
)

// A daemon shutdown refused by an instance reverts the instance that took
// the local expect shutdown before it, though its monitor published is still
// the one from before the request: the instance monitor answers a request
// when it reads it, and publishes what the request changed with its next
// delayed update. Read from the monitor published, the instance was taken
// for one not expecting a shutdown, and went on shutting down under a daemon
// going on.
func TestARefusedDaemonShutdownRevertsAnInstanceWhoseShutdownIsNotPublishedYet(t *testing.T) {
	bus := pubsub.NewBus(t.Name())
	ctx, cancel := context.WithCancel(context.Background())
	bus.Start(ctx)
	defer func() {
		cancel()
		bus.Wait()
	}()

	localhost := "node1"
	paths := []naming.Path{
		{Namespace: "ns1", Kind: naming.KindSvc, Name: "shutdown1"},
		{Namespace: "ns1", Kind: naming.KindSvc, Name: "shutdown2"},
	}
	for _, p := range paths {
		instance.ConfigData.Set(p, localhost, &instance.Config{ActorConfig: &instance.ActorConfig{}})
		instance.MonitorData.Set(p, localhost, &instance.Monitor{
			State:       instance.MonitorStateIdle,
			LocalExpect: instance.MonitorLocalExpectStarted,
		})
		defer instance.ConfigData.Unset(p, localhost)
		defer instance.MonitorData.Unset(p, localhost)
	}

	// The instance monitors: the first asked takes the shutdown, the
	// second refuses it, and neither publishes its monitor.
	var (
		mu       sync.Mutex
		accepted []naming.Path
		reverted []naming.Path
	)
	sub := bus.Sub(t.Name())
	sub.AddFilter(&msgbus.SetInstanceMonitor{})
	sub.Start()
	defer func() { _ = sub.Stop() }()
	go func() {
		for i := range sub.C {
			c, ok := i.(*msgbus.SetInstanceMonitor)
			if !ok {
				continue
			}
			var err error
			mu.Lock()
			switch {
			case *c.Value.LocalExpect == instance.MonitorLocalExpectNone:
				reverted = append(reverted, c.Path)
			case len(accepted) == 0:
				accepted = append(accepted, c.Path)
			default:
				err = errors.New("refused")
			}
			mu.Unlock()
			if v, ok := c.Err.(errcontext.ErrCloseSender); ok {
				v.Send(err)
				v.Close()
			}
		}
	}()

	rec := httptest.NewRecorder()
	eCtx := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/", nil), rec)
	eCtx.Set("logger", plog.NewDefaultLogger())
	a := &DaemonAPI{Bus: bus, localhost: localhost, LabelLocalhost: pubsub.Label{"node", localhost}}
	require.NoError(t, a.localPostDaemonShutdown(eCtx, api.PostDaemonShutdownParams{}))
	require.Equal(t, http.StatusInternalServerError, rec.Code)

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(reverted) == 1
	}, time.Second, 10*time.Millisecond, "the instance asked before the refusal is reverted")
	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, accepted, reverted)
}
