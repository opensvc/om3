package daemonapi

import (
	"errors"
	"io/ioutil"
	"net/http"
	"strconv"

	"github.com/labstack/echo/v4"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/hostname"
)

func (a *DaemonAPI) PostObjectDataKey(ctx echo.Context, namespace string, kind naming.Kind, name string, params api.PostObjectDataKeyParams) error {
	log := LogHandler(ctx, "PostObjectDataKey")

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

		b, err := ioutil.ReadAll(ctx.Request().Body)
		if err != nil {
			return JSONProblemf(ctx, http.StatusInternalServerError, "ReadAll", "%s: %s", params.Name, err)
		}
		if err = ks.TransactionAddKey(params.Name, b); err == nil {
			err = ks.Config().Commit()
		}
		warnings, err := object.ConsumersInstallWarnings(err)
		switch {
		case errors.Is(err, ErrConfigChanged):
			return JSONProblemf(ctx, http.StatusConflict, "AddKey", "%s: %s", params.Name, base.explain(err))
		case errors.Is(err, object.ErrKeyExist):
			return JSONProblemf(ctx, http.StatusConflict, "AddKey", "%s: %s. consider using the PUT method.", params.Name, err)
		case errors.Is(err, object.ErrKeyEmpty):
			return JSONProblemf(ctx, http.StatusBadRequest, "AddKey", "%s: %s", params.Name, err)
		case err != nil:
			return JSONProblemf(ctx, http.StatusInternalServerError, "AddKey", "%s: %s", params.Name, err)
		default:
			a.announceConfigFileWritten(p)
			return ctx.JSON(http.StatusOK, keysCommitted(true, warnings))
		}
	}

	for nodename := range instanceConfigData {
		c, err := a.newProxyClient(ctx, nodename)
		if err != nil {
			return JSONProblemf(ctx, http.StatusInternalServerError, "New client", "%s: %s", nodename, err)
		}
		if resp, err := c.PostObjectDataKeyWithBodyWithResponse(ctx.Request().Context(), namespace, kind, name, &params, "application/octet-stream", ctx.Request().Body); err != nil {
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

func (a *DaemonAPI) CheckDataSize(ctx echo.Context) (bool, error) {
	contentLength := ctx.Request().Header.Get("Content-Length")
	if contentLength != "" {
		nodeData := node.ConfigData.GetByNode(a.localhost)
		if nodeData == nil {
			return false, JSONProblemf(ctx, http.StatusInternalServerError, "NodeConfig", "no config found for node %s", hostname.Hostname())
		}
		maxSize := nodeData.MaxKeySize
		if size, err := strconv.ParseInt(contentLength, 10, 64); err == nil && size > maxSize {
			return false, JSONProblemf(ctx, http.StatusRequestEntityTooLarge, "Body too large", "%s", object.ValueTooBig(size, maxSize))
		}
	}
	return true, nil
}
