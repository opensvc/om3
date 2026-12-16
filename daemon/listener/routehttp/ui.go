package routehttp

import (
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"

	"github.com/opensvc/om3/v3/core/cluster"
)

// isUnder says whether path is prefix, or a path under it: "/uix" is not
// under "/ui".
func isUnder(path, prefix string) bool {
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

// mwUI answers 404 to the paths of the webapp, webappURL, its redirections
// from "" and "/", and the ones of the api documentation, docPrefixURL, when
// listener.ui is false, as when the webapp is not installed: the same error
// the router answers a path with no route. The other paths, the api
// included, go on.
func mwUI(webappURL, docPrefixURL string) echo.MiddlewareFunc {
	isUI := func(path string) bool {
		return path == "" || path == "/" || isUnder(path, webappURL) || isUnder(path, docPrefixURL)
	}
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if isUI(c.Request().URL.Path) && !uiServed() {
				return echo.ErrNotFound
			}
			return next(c)
		}
	}
}

// mwWebapp redirects "", "/" and webappURL to webappURL+"/", and docPrefixURL
// to docPrefixURL+"/", and serves indexFilename to the paths under
// webappURL, the webapp routing the rest in the browser. A path that only
// starts like webappURL, as "/uix", goes on to the routes, where it has none.
func mwWebapp(webappURL, docPrefixURL, indexFilename string) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			path := c.Request().URL.Path
			switch {
			case path == webappURL, path == "", path == "/":
				return c.Redirect(http.StatusMovedPermanently, webappURL+"/")
			case path == docPrefixURL:
				return c.Redirect(http.StatusMovedPermanently, docPrefixURL+"/")
			case isUnder(path, webappURL):
				return c.File(indexFilename)
			}
			return next(c)
		}
	}
}

// uiServed says whether listener.ui is true, read at each request so that a
// change takes effect with no restart. Before the cluster configuration is
// read, it is the default, false.
func uiServed() bool {
	if cluster.ConfigData == nil || !cluster.ConfigData.IsSet() {
		return false
	}
	return cluster.ConfigData.Get().Listener.UI
}
