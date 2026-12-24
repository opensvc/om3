package daemonapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/daemon/daemonauth"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/pubsub"
)

// The instance status is evaluated by the status command, which posts it to
// the daemon as json: the daemon reads the avail the command evaluated.
func TestAPostedInstanceStatusCarriesTheEvaluatedAvail(t *testing.T) {
	bus := pubsub.NewBus(t.Name())
	ctx, cancel := context.WithCancel(context.Background())
	bus.Start(ctx)
	t.Cleanup(func() {
		cancel()
		bus.Wait()
	})
	sub := bus.Sub(t.Name())
	sub.AddFilter(&msgbus.InstanceStatusPost{})
	sub.Start()
	t.Cleanup(func() { _ = sub.Stop() })
	a := &DaemonAPI{Bus: bus, localhost: "node1", LabelLocalhost: pubsub.Label{"node", "node1"}}
	p := naming.Path{Namespace: "ns1", Kind: naming.KindSvc, Name: "s1"}

	for _, avail := range []status.T{status.Up, status.Standby, status.Down, status.Warn, status.NotApplicable} {
		b, err := json.Marshal(instance.Status{Avail: avail, Overall: avail})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(b)))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		rec := httptest.NewRecorder()
		eCtx := echo.New().NewContext(req, rec)
		eCtx.Set("strategy", daemonauth.StrategyUX)
		eCtx.Set("logger", plog.NewDefaultLogger())
		require.NoError(t, a.PostInstanceStatus(eCtx, p.Namespace, p.Kind, p.Name))
		require.Equal(t, http.StatusOK, rec.Code)

		select {
		case i := <-sub.C:
			msg := i.(*msgbus.InstanceStatusPost)
			require.Equal(t, avail, msg.Value.Avail)
			require.Equal(t, avail, msg.Value.Overall)
		case <-time.After(3 * time.Second):
			t.Fatal("the instance status posted is published")
		}
	}
}
