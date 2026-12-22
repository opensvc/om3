package daemonapi

import (
	"errors"
	"net/http"

	"github.com/labstack/echo/v4"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/daemon/api"
)

func (a *DaemonAPI) DeleteObjectDataKey(ctx echo.Context, namespace string, kind naming.Kind, name string, params api.DeleteObjectDataKeyParams) error {
	log := LogHandler(ctx, "DeleteObjectDataKey")

	if v, err := assertAdmin(ctx, namespace); !v {
		return err
	}

	p, err := naming.NewPath(namespace, kind, name)
	if err != nil {
		return JSONProblemf(ctx, http.StatusBadRequest, "Invalid parameters", "%s", err)
	}
	log = naming.LogWithPath(log, p)

	instanceConfigData := instance.ConfigData.GetByPath(p)

	if _, ok := instanceConfigData[a.localhost]; ok {
		if v, err := assertUsrKeyWrite(ctx, p); !v {
			return err
		}
		ks, base, ok, err := keyWriteStore(ctx, p)
		if !ok {
			return err
		}

		err = ks.RemoveKey(params.Name)
		switch {
		case errors.Is(err, ErrConfigChanged):
			return JSONProblemf(ctx, http.StatusConflict, "RemoveKey", "%s: %s", params.Name, base.explain(err))
		case errors.Is(err, object.ErrKeyNotExist):
			return ctx.NoContent(http.StatusNoContent)
		case errors.Is(err, object.ErrKeyEmpty):
			return JSONProblemf(ctx, http.StatusBadRequest, "RemoveKey", "%s: %s", params.Name, err)
		case err != nil:
			return JSONProblemf(ctx, http.StatusInternalServerError, "RemoveKey", "%s: %s", params.Name, err)
		default:
			a.announceConfigFileWritten(p)
			return ctx.NoContent(http.StatusNoContent)
		}
	}

	for nodename := range instanceConfigData {
		c, err := a.newProxyClient(ctx, nodename)
		if err != nil {
			return JSONProblemf(ctx, http.StatusInternalServerError, "New client", "%s: %s", nodename, err)
		}
		if resp, err := c.DeleteObjectDataKeyWithResponse(ctx.Request().Context(), namespace, kind, name, &params); err != nil {
			return JSONProblemf(ctx, http.StatusInternalServerError, "Request peer", "%s: %s", nodename, err)
		} else if len(resp.Body) > 0 {
			return ctx.JSONBlob(resp.StatusCode(), resp.Body)
		} else {
			// The key is removed there: a 204, which has no body.
			return ctx.NoContent(resp.StatusCode())
		}
	}

	// No node holds the object: say so rather than answering a 200 status
	// with an empty body, which reads as a key removed.
	return JSONProblemf(ctx, http.StatusNotFound, "Not found", "object not found: %s", p)
}
