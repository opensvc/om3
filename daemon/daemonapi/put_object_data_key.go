package daemonapi

import (
	"errors"
	"io/ioutil"
	"net/http"
	"slices"

	"github.com/labstack/echo/v4"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/daemon/api"
)

func (a *DaemonAPI) PutObjectDataKey(ctx echo.Context, namespace string, kind naming.Kind, name string, params api.PutObjectDataKeyParams) error {
	log := LogHandler(ctx, "PutObjectDataKey")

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

		ok, err = a.CheckDataSize(ctx)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}

		keys, err := ks.AllKeys()
		if err != nil {
			return JSONProblemf(ctx, http.StatusInternalServerError, "AllKeys", "%s", err)
		}
		if !slices.Contains(keys, params.Name) {
			return JSONProblemf(ctx, http.StatusNotFound, "ChangeKey", "%s: %s. consider using the POST method.", params.Name, err)
		}
		b, err := ioutil.ReadAll(ctx.Request().Body)
		if err != nil {
			return JSONProblemf(ctx, http.StatusInternalServerError, "ReadAll", "%s: %s", params.Name, err)
		}
		changed := false
		if err = ks.TransactionChangeKey(params.Name, b); err == nil {
			changed = ks.Config().Changed()
			err = ks.Config().Commit()
		}
		warnings, err := object.ConsumersInstallWarnings(err)
		switch {
		case errors.Is(err, ErrConfigChanged):
			return JSONProblemf(ctx, http.StatusConflict, "ChangeKey", "%s: %s", params.Name, base.explain(err))
		case errors.Is(err, object.ErrKeyEmpty):
			return JSONProblemf(ctx, http.StatusBadRequest, "ChangeKey", "%s: %s", params.Name, err)
		case err != nil:
			return JSONProblemf(ctx, http.StatusInternalServerError, "ChangeKey", "%s: %s", params.Name, err)
		default:
			a.announceConfigFileWritten(p)
			return ctx.JSON(http.StatusOK, keysCommitted(changed, warnings))
		}
	}

	for nodename := range instanceConfigData {
		c, err := a.newProxyClient(ctx, nodename)
		if err != nil {
			return JSONProblemf(ctx, http.StatusInternalServerError, "New client", "%s: %s", nodename, err)
		}
		if resp, err := c.PutObjectDataKeyWithBodyWithResponse(ctx.Request().Context(), namespace, kind, name, &params, "application/octet-stream", ctx.Request().Body); err != nil {
			return JSONProblemf(ctx, http.StatusInternalServerError, "Request peer", "%s: %s", nodename, err)
		} else if len(resp.Body) > 0 {
			return ctx.JSONBlob(resp.StatusCode(), resp.Body)
		} else {
			return ctx.NoContent(resp.StatusCode())
		}
	}

	// No node holds the object: say so rather than answering a 200 status
	// with an empty body, which reads as a key written.
	return JSONProblemf(ctx, http.StatusNotFound, "Not found", "object not found: %s", p)
}
