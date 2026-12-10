package daemonapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/daemon/discovered"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/pubsub"
)

// An action asked of an object configured, whose instance monitor a daemon
// just started has not published yet, waits for the monitor, as a creation
// does, rather than answering the object not found: the purge of the QA
// teardown, asked right after a restart of the daemons, was refused so, with
// no detail. An object configured nowhere is not found, and says so; one
// whose monitor does not come in time is answered unavailable, to ask again.
func TestAnActionWaitsForTheInstanceMonitor(t *testing.T) {
	instance.InitData()
	t.Cleanup(instance.InitData)
	discovered.SetSettled()
	t.Cleanup(discovered.Reset)
	prevTimeout := objectKnownTimeout
	objectKnownTimeout = 300 * time.Millisecond
	t.Cleanup(func() { objectKnownTimeout = prevTimeout })

	bus := pubsub.NewBus(t.Name())
	ctx, cancel := context.WithCancel(context.Background())
	bus.Start(ctx)
	defer func() {
		cancel()
		bus.Wait()
	}()
	a := &DaemonAPI{localhost: "n1", Bus: bus}
	p := naming.Path{Namespace: "ns1", Kind: naming.KindSvc, Name: "data"}

	post := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		eCtx := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/", nil), rec)
		eCtx.Set("logger", plog.NewDefaultLogger())
		eCtx.Set("uuid", t.Name())
		require.NoError(t, a.postObjectAction(eCtx, p.Namespace, p.Kind, p.Name, instance.MonitorGlobalExpectPurged, nil))
		return rec
	}
	detail := func(rec *httptest.ResponseRecorder) string {
		var prob api.Problem
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &prob))
		return prob.Detail
	}

	rec := post()
	assert.Equal(t, http.StatusNotFound, rec.Code, "configured nowhere")
	assert.Contains(t, detail(rec), "no node of the cluster has a configuration of ns1/svc/data")

	instance.ConfigData.Set(p, "n1", &instance.Config{Path: p})
	rec = post()
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code, "the monitor not published in time")
	assert.Contains(t, detail(rec), "not started yet")

	go func() {
		time.Sleep(100 * time.Millisecond)
		v := instance.Monitor{}
		instance.MonitorData.Set(p, "n1", &v)
		bus.Pub(&msgbus.InstanceMonitorUpdated{Path: p, Node: "n1", Value: v}, pubsub.Label{"path", p.String()})
	}()
	begin := time.Now()
	rec = post()
	assert.Equal(t, http.StatusOK, rec.Code, "asked of the monitor once published: queued, no monitor reading it here")
	assert.Less(t, time.Since(begin), objectKnownTimeout+time.Second, "answered as the monitor is published")
	var queued api.OrchestrationQueued
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &queued))
	assert.NotEqual(t, "00000000-0000-0000-0000-000000000000", queued.OrchestrationID.String())
}
