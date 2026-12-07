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
// the daemon as json: the avail of an instance whose standby resources are
// up with the others reaches the daemon as up, or as stdby up when the
// others are down. The daemon reads no combined standby value, so its
// orchestrations have none to handle.
func TestAPostedInstanceStatusCarriesNoCombinedStandbyAvail(t *testing.T) {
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

	for evaluated, posted := range map[status.T]status.T{
		status.StandbyUpWithUp:   status.Up,
		status.StandbyUpWithDown: status.StandbyUp,
	} {
		b, err := json.Marshal(instance.Status{Avail: evaluated, Overall: evaluated})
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
			require.Equal(t, posted, msg.Value.Avail)
			require.Equal(t, posted, msg.Value.Overall)
		case <-time.After(3 * time.Second):
			t.Fatal("the instance status posted is published")
		}
	}
}
