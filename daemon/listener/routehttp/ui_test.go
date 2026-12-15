package routehttp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/daemon/daemonapi"
)

// setUI sets listener.ui for the test.
func setUI(t *testing.T, v bool) {
	t.Helper()
	cluster.InitData()
	cfg := cluster.Config{}
	cfg.Listener.UI = v
	cluster.ConfigData.Set(&cfg)
}

type uiAnswer struct {
	code     int
	body     string
	location string

	// reached says the request went past the authentication middleware.
	reached bool
}

// newUITestServer returns a function answering a GET of a path through the
// middlewares of New that decide what the webapp paths answer: mwUI,
// mwWebapp serving indexFilename, and the authentication, past which a
// marker notes the request reached the routes.
func newUITestServer(t *testing.T, indexFilename string) func(path string) uiAnswer {
	t.Helper()
	saved := cluster.ConfigData
	t.Cleanup(func() { cluster.ConfigData = saved })

	e := echo.New()
	e.Use(mwUI("/ui", "/api/docs"))
	e.Use(mwWebapp("/ui", "/api/docs", indexFilename))
	e.Use(daemonapi.AuthMiddleware(context.Background()))
	e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			c.Response().Header().Set("X-Reached", "1")
			return next(c)
		}
	})
	ok := func(c echo.Context) error { return c.String(http.StatusOK, "route") }
	e.GET("/api/openapi", ok)
	e.GET("/api/docs/*", ok)
	return func(path string) uiAnswer {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.URL.Path = path
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return uiAnswer{
			code:     rec.Code,
			body:     rec.Body.String(),
			location: rec.Header().Get("Location"),
			reached:  rec.Header().Get("X-Reached") == "1",
		}
	}
}

// listener.ui false, the webapp, its redirections and the api documentation
// answer what a path with no route does, as when the webapp is not
// installed, before the authentication. A path only starting like the
// webapp, as /uix, is no webapp path: it goes past the authentication, and
// has no route. The api is served. True, the webapp and the documentation
// are, and /uix still is no webapp path. Before the cluster configuration is
// read, listener.ui is its default, false.
func TestUI(t *testing.T) {
	index := filepath.Join(t.TempDir(), "index.html")
	require.NoError(t, os.WriteFile(index, []byte("INDEX"), 0o600))
	get := newUITestServer(t, index)
	ui := []string{"", "/", "/ui", "/ui/", "/ui/x", "/api/docs", "/api/docs/x"}
	notUI := []string{"/uix", "/uiX", "/ui.js", "/ui;x"}

	setUI(t, false)
	notFound := get("/nowhere")
	require.Equal(t, http.StatusNotFound, notFound.code)
	for _, p := range ui {
		a := get(p)
		assert.Equal(t, http.StatusNotFound, a.code, p)
		assert.Equal(t, notFound.body, a.body, p)
		assert.False(t, a.reached, "%s: answered before the authentication", p)
	}
	for _, p := range notUI {
		a := get(p)
		assert.Equal(t, http.StatusNotFound, a.code, p)
		assert.Equal(t, notFound.body, a.body, "%s: the index is not served", p)
		assert.True(t, a.reached, "%s: past the authentication", p)
	}
	a := get("/api/openapi")
	assert.Equal(t, http.StatusOK, a.code)
	assert.True(t, a.reached)

	setUI(t, true)
	for _, p := range []string{"", "/", "/ui"} {
		a := get(p)
		assert.Equal(t, http.StatusMovedPermanently, a.code, p)
		assert.Equal(t, "/ui/", a.location, p)
	}
	for _, p := range []string{"/ui/", "/ui/x"} {
		a := get(p)
		assert.Equal(t, http.StatusOK, a.code, p)
		assert.Equal(t, "INDEX", a.body, p)
	}
	a = get("/api/docs")
	assert.Equal(t, http.StatusMovedPermanently, a.code)
	assert.Equal(t, "/api/docs/", a.location)
	a = get("/api/docs/x")
	assert.Equal(t, http.StatusOK, a.code)
	assert.True(t, a.reached)
	for _, p := range notUI {
		a := get(p)
		assert.Equal(t, http.StatusNotFound, a.code, p)
		assert.Equal(t, notFound.body, a.body, "%s: the index is not served", p)
		assert.True(t, a.reached, "%s: past the authentication", p)
	}

	cluster.InitData()
	for _, p := range ui {
		a := get(p)
		assert.Equal(t, http.StatusNotFound, a.code, "%s, before the cluster configuration is read", p)
	}
}

// With no webapp installed, the webapp paths answer what listener.ui false
// makes them answer: what a path with no route does.
func TestUIWithNoWebapp(t *testing.T) {
	get := newUITestServer(t, filepath.Join(t.TempDir(), "index.html"))
	setUI(t, true)
	notFound := get("/nowhere")
	a := get("/ui/")
	assert.Equal(t, http.StatusNotFound, a.code)
	assert.Equal(t, notFound.body, a.body)

	setUI(t, false)
	b := get("/ui/")
	assert.Equal(t, a.code, b.code)
	assert.Equal(t, a.body, b.body)
}
