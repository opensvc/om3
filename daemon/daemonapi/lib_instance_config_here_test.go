package daemonapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/pubsub"
)

// An instance action asked of a node that has not the configuration of the
// object yet, as "instance provision --node '*'" right after a create that
// waited for the local daemon only, forks no command: the command found no
// object and exited 2 after the action was answered accepted, the caller
// told nothing (QA run 30022, check 310.01.18). A node no peer names in the
// scope of the object refuses at once; a node a peer names holds until the
// configuration it fetches lands, and says so when it does not in time.
func TestAnInstanceActionNeedsTheConfigurationHere(t *testing.T) {
	testhelper.Setup(t)
	instance.InitData()
	t.Cleanup(instance.InitData)
	prevTimeout := instanceConfigTimeout
	instanceConfigTimeout = 300 * time.Millisecond
	t.Cleanup(func() { instanceConfigTimeout = prevTimeout })

	bus := pubsub.NewBus(t.Name())
	ctx, cancel := context.WithCancel(context.Background())
	bus.Start(ctx)
	defer func() {
		cancel()
		bus.Wait()
	}()
	a := &DaemonAPI{localhost: "n2", Bus: bus}
	p := naming.Path{Namespace: "ns1", Kind: naming.KindSvc, Name: "p30b"}

	ask := func() (bool, *httptest.ResponseRecorder) {
		rec := httptest.NewRecorder()
		eCtx := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/", nil), rec)
		eCtx.Set("logger", plog.NewDefaultLogger())
		eCtx.Set("uuid", t.Name())
		ok, err := a.assertInstanceConfig(eCtx, p)
		require.NoError(t, err)
		return ok, rec
	}
	detail := func(rec *httptest.ResponseRecorder) string {
		var prob api.Problem
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &prob))
		return prob.Detail
	}

	begin := time.Now()
	ok, rec := ask()
	assert.False(t, ok, "no configuration here, none heard of")
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Contains(t, detail(rec), "ns1/svc/p30b has no configuration on node n2")
	assert.Less(t, time.Since(begin), instanceConfigTimeout, "refused at once")

	instance.ConfigData.Set(p, "n1", &instance.Config{Path: p, Scope: []string{"n1"}})
	ok, rec = ask()
	assert.False(t, ok, "a peer has it, with a scope that does not name this node")
	assert.Equal(t, http.StatusNotFound, rec.Code)

	instance.ConfigData.Set(p, "n1", &instance.Config{Path: p, Scope: []string{"n1", "n2"}})
	ok, rec = ask()
	assert.False(t, ok, "a peer names this node, the configuration not landed in time")
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Contains(t, detail(rec), "has not landed on node n2")

	go func() {
		time.Sleep(100 * time.Millisecond)
		_ = os.MkdirAll(filepath.Dir(p.ConfigFile()), 0o755)
		_ = os.WriteFile(p.ConfigFile(), []byte("[DEFAULT]\nnodes = n1 n2\n"), 0o600)
		v := instance.Config{Path: p, Scope: []string{"n1", "n2"}}
		instance.ConfigData.Set(p, "n2", &v)
		bus.Pub(&msgbus.InstanceConfigUpdated{Path: p, Node: "n2", Value: v}, pubsub.Label{"path", p.String()})
	}()
	begin = time.Now()
	ok, rec = ask()
	assert.True(t, ok, "held until the configuration landed")
	assert.GreaterOrEqual(t, time.Since(begin), 90*time.Millisecond)
	assert.Less(t, time.Since(begin), instanceConfigTimeout, "answered as the configuration lands, not at the safety tick")
	assert.Zero(t, rec.Body.Len(), "nothing answered: the handler goes on")

	ok, _ = ask()
	assert.True(t, ok, "the configuration here")
}
