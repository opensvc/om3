package daemonapi

import (
	"errors"
	"net/http"
	"unicode/utf8"

	"github.com/labstack/echo/v4"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/daemon/api"
)

func (a *DaemonAPI) GetObjectDataKey(ctx echo.Context, namespace string, kind naming.Kind, name string, params api.GetObjectDataKeyParams) error {
	log := LogHandler(ctx, "GetObjectDataKey")

	// A cfg key is readable by the guests of its namespace, a sec or a
	// registry key by its administrators and its secret readers, each read logged at the debug level. A usr key is the password or the certificate private
	// key of a user, which authenticates as that user, whatever its grants:
	// root alone reads it.
	switch kind {
	case naming.KindUsr:
		if v, err := assertRoot(ctx); !v {
			return err
		}
	case naming.KindSec, naming.KindRegistry, naming.KindStore, naming.KindArray, naming.KindSwitch:
		if v, err := assertSecReader(ctx, namespace); !v {
			return err
		}
	default:
		if v, err := assertGuest(ctx, namespace); !v {
			return err
		}
	}

	p, err := naming.NewPath(namespace, kind, name)
	if err != nil {
		return JSONProblemf(ctx, http.StatusBadRequest, "Invalid parameters", "%s", err)
	}
	log = naming.LogWithPath(log, p)

	instanceConfigData := instance.ConfigData.GetByPath(p)

	if _, ok := instanceConfigData[a.localhost]; ok {
		ks, err := object.NewDataStore(p)

		switch {
		case errors.Is(err, object.ErrWrongType):
			return JSONProblemf(ctx, http.StatusBadRequest, "NewDataStore", "%s", err)
		case err != nil:
			return JSONProblemf(ctx, http.StatusInternalServerError, "NewDataStore", "%s", err)
		}

		b, err := ks.DecodeKey(params.Name)
		switch {
		case err == nil:
			if secretKeyKinds.Has(kind) {
				auditSecRead(ctx, log, p, []string{params.Name}, "")
			}
			var contentType string
			if utf8.Valid(b) {
				contentType = "text/plain"
			} else {
				contentType = "application/octet-stream"
			}
			return ctx.Blob(http.StatusOK, contentType, b)
		case errors.Is(err, object.ErrKeyEmpty):
			return JSONProblemf(ctx, http.StatusBadRequest, "DecodeKey", "%s", err)
		case errors.Is(err, object.ErrKeyNotExist):
			return JSONProblemf(ctx, http.StatusNotFound, "DecodeKey", "%s", err)
		default:
			return JSONProblemf(ctx, http.StatusInternalServerError, "DecodeKey", "%s: %s", params.Name, err)
		}
	}

	for nodename := range instanceConfigData {
		c, err := a.newProxyClient(ctx, nodename)
		if err != nil {
			return JSONProblemf(ctx, http.StatusInternalServerError, "New client", "%s: %s", nodename, err)
		}
		if resp, err := c.GetObjectDataKeyWithResponse(ctx.Request().Context(), namespace, kind, name, &params); err != nil {
			return JSONProblemf(ctx, http.StatusInternalServerError, "Request peer", "%s: %s", nodename, err)
		} else if resp.StatusCode() == http.StatusOK {
			if secretKeyKinds.Has(kind) {
				auditSecRead(ctx, log, p, []string{params.Name}, nodename)
			}
			// The value of the key, as the peer answers it: an
			// empty one is a value too.
			contentType := resp.HTTPResponse.Header.Get(echo.HeaderContentType)
			if contentType == "" {
				contentType = "text/plain"
			}
			return ctx.Blob(http.StatusOK, contentType, resp.Body)
		} else if len(resp.Body) > 0 {
			return ctx.JSONBlob(resp.StatusCode(), resp.Body)
		}
	}

	// No node has an instance of the datastore.
	return JSONProblemf(ctx, http.StatusNotFound, "Not found", "object %s not found", p)
}
