package daemonapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/daemon/rbac"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/pubsub"
)

// The key writes land only over the configuration they loaded, as the
// writes of the configuration do: one removed meanwhile, by a delete of the
// object, was created again by the write, the object back on the node with
// the id of the one deleted (card 361), and one written meanwhile lost what
// the other write changed.
func TestKeyWritesLandOnlyOverTheConfigLoaded(t *testing.T) {
	testhelper.Setup(t)
	t.Cleanup(func() { rawconfig.Load(map[string]string{}) })

	bus := pubsub.NewBus(t.Name())
	busCtx, cancel := context.WithCancel(context.Background())
	bus.Start(busCtx)
	defer func() {
		cancel()
		bus.Wait()
	}()
	a := &DaemonAPI{localhost: "node1", Bus: bus}
	p := naming.Path{Namespace: "test", Kind: naming.KindCfg, Name: "store"}
	cf := p.ConfigFile()
	instance.ConfigData.Set(p, "node1", &instance.Config{Path: p})
	t.Cleanup(func() { instance.ConfigData.Unset(p, "node1") })
	t.Cleanup(func() { keyWriteLoaded = nil })

	reset := func() {
		_ = os.Remove(cf)
		o, err := object.NewDataStore(p)
		require.NoError(t, err)
		require.NoError(t, o.AddKey("k0", []byte("v0")))
	}
	newCtx := func(method, body string) (echo.Context, *httptest.ResponseRecorder) {
		e := echo.New()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/", strings.NewReader(body))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		ctx := e.NewContext(req, rec)
		ctx.Set("grants", rbac.Grants{rbac.GrantRoot})
		ctx.Set("logger", plog.NewDefaultLogger())
		return ctx, rec
	}
	writes := map[string]func() *httptest.ResponseRecorder{
		"patch": func() *httptest.ResponseRecorder {
			ctx, rec := newCtx(http.MethodPatch, `[{"action":"add","name":"k1","string":"v1"}]`)
			require.NoError(t, a.PatchObjectData(ctx, p.Namespace, p.Kind, p.Name, api.PatchObjectDataParams{}))
			return rec
		},
		"post": func() *httptest.ResponseRecorder {
			ctx, rec := newCtx(http.MethodPost, "v1")
			require.NoError(t, a.PostObjectDataKey(ctx, p.Namespace, p.Kind, p.Name, api.PostObjectDataKeyParams{Name: "k1"}))
			return rec
		},
		"put": func() *httptest.ResponseRecorder {
			ctx, rec := newCtx(http.MethodPut, "v1")
			require.NoError(t, a.PutObjectDataKey(ctx, p.Namespace, p.Kind, p.Name, api.PutObjectDataKeyParams{Name: "k0"}))
			return rec
		},
		"delete": func() *httptest.ResponseRecorder {
			ctx, rec := newCtx(http.MethodDelete, "")
			require.NoError(t, a.DeleteObjectDataKey(ctx, p.Namespace, p.Kind, p.Name, api.DeleteObjectDataKeyParams{Name: "k0"}))
			return rec
		},
	}
	for name, write := range writes {
		t.Run(name, func(t *testing.T) {
			t.Run("lands over the config loaded", func(t *testing.T) {
				reset()
				keyWriteLoaded = nil
				before, err := os.ReadFile(cf)
				require.NoError(t, err)
				rec := write()
				require.Less(t, rec.Code, 300, rec.Body.String())
				after, err := os.ReadFile(cf)
				require.NoError(t, err)
				assert.NotEqual(t, string(before), string(after))
			})
			t.Run("does not bring back a config removed meanwhile", func(t *testing.T) {
				reset()
				keyWriteLoaded = func(naming.Path) { require.NoError(t, os.Remove(cf)) }
				rec := write()
				assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
				assert.NoFileExists(t, cf)
			})
			t.Run("does not replace a config written meanwhile", func(t *testing.T) {
				reset()
				other := "[DEFAULT]\nid = 7a87a5d8-dd17-4dc1-a2d6-25c4c7d43b61\n\n[data]\nk0 = literal:other\n"
				keyWriteLoaded = func(naming.Path) { require.NoError(t, os.WriteFile(cf, []byte(other), 0600)) }
				rec := write()
				assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
				assert.Contains(t, rec.Body.String(), "written by someone else meanwhile")
				b, err := os.ReadFile(cf)
				require.NoError(t, err)
				assert.Equal(t, other, string(b))
			})
			t.Run("is refused while the object is being deleted", func(t *testing.T) {
				for _, expect := range []instance.MonitorGlobalExpect{instance.MonitorGlobalExpectDeleted, instance.MonitorGlobalExpectPurged} {
					reset()
					keyWriteLoaded = nil
					before, err := os.ReadFile(cf)
					require.NoError(t, err)
					// The orchestration is known of a peer first.
					instance.MonitorData.Set(p, "node2", &instance.Monitor{GlobalExpect: expect})
					rec := write()
					instance.MonitorData.Unset(p, "node2")
					assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
					assert.Contains(t, rec.Body.String(), "test/cfg/store is being "+expect.String())
					after, err := os.ReadFile(cf)
					require.NoError(t, err)
					assert.Equal(t, string(before), string(after))
				}
			})
			t.Run("finds no object once the config is gone", func(t *testing.T) {
				reset()
				keyWriteLoaded = nil
				require.NoError(t, os.Remove(cf))
				rec := write()
				assert.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
				assert.NoFileExists(t, cf)
			})
		})
	}
}
