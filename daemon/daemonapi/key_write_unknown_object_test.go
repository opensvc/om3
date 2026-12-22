package daemonapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/daemon/rbac"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/plog"
)

// A key write of an object no node holds is answered 404, as its reads are:
// the POST, the PUT and the DELETE of a key wrote no answer, which a client
// receives as a 200 status with an empty body, a key written or removed.
func TestKeyWritesOfAnObjectNoNodeHoldsAreNotFound(t *testing.T) {
	testhelper.Setup(t)
	t.Cleanup(func() { rawconfig.Load(map[string]string{}) })

	a := &DaemonAPI{localhost: "node1"}
	p := naming.Path{Namespace: "test", Kind: naming.KindCfg, Name: "nowhere"}
	require.Empty(t, instance.ConfigData.GetByPath(p))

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
			rec := write()
			assert.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), "object not found: test/cfg/nowhere")
			assert.NoFileExists(t, p.ConfigFile())
		})
	}
}
