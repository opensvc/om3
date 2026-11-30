package daemonapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/drbd"
)

func (a *DaemonAPI) PostNodeDRBDConfig(ctx echo.Context, nodename string, params api.PostNodeDRBDConfigParams) error {
	if v, err := assertRoot(ctx); !v {
		return err
	}
	payload := api.PostNodeDRBDConfigRequest{}
	if err := ctx.Bind(&payload); err != nil {
		return JSONProblemf(ctx, http.StatusBadRequest, "Invalid body", "%s", err)
	}
	nodename = a.parseNodename(nodename)
	if a.localhost == nodename {
		return a.postLocalDRBDConfig(ctx, params, payload)
	}
	return a.proxy(ctx, nodename, func(c *client.T) (*http.Response, error) {
		return c.PostNodeDRBDConfig(ctx.Request().Context(), nodename, &params, payload)
	})
}

func (a *DaemonAPI) postLocalDRBDConfig(ctx echo.Context, params api.PostNodeDRBDConfigParams, payload api.PostNodeDRBDConfigRequest) error {
	if a, ok := pendingDRBDAllocations.get(payload.AllocationID); !ok || time.Now().After(a.ExpiredAt) {
		return JSONProblemf(ctx, http.StatusBadRequest, "Invalid body", "drbd allocation expired: %#v", a)
	}
	if !isDRBDResName(params.Name) {
		return JSONProblem(ctx, http.StatusBadRequest, "Invalid body", "The 'name' parameter must be a basename.")
	}
	cf := fmt.Sprintf("/etc/drbd.d/%s.res", params.Name)
	previous, err := os.ReadFile(cf)
	if unchanged, code, err := drbdConfigChange(params.Name, previous, err, payload.Data); err != nil {
		return JSONProblemf(ctx, code, http.StatusText(code), "%s", err)
	} else if unchanged {
		return ctx.JSON(http.StatusOK, nil)
	}
	if err := writeDRBDConfig(cf, payload.Data); err != nil {
		return JSONProblemf(ctx, http.StatusInternalServerError, "Error writing drbd res file", "%s", err)
	}
	dev := drbd.New(params.Name, drbd.WithLogger(LogHandler(ctx, "PostNodeDRBDConfig")))
	if err := applyDRBDConfig(ctx.Request().Context(), dev, cf, previous); err != nil {
		return JSONProblemf(ctx, http.StatusInternalServerError, "Error applying the drbd configuration", "%s", err)
	}
	return ctx.JSON(http.StatusOK, nil)
}

// drbdResource is the resource a drbd configuration written is applied to.
type drbdResource interface {
	IsDefined(context.Context) (bool, error)
	Adjust(context.Context) error
}

// applyDRBDConfig applies the configuration written in cf, which replaced
// previous, to the resource up here, as a member joining it: the node
// connects to the new member, which resyncs from it. A resource not up
// reads the file when it comes up, and so does one with no previous
// configuration, the provision of the node bringing it up. A resource that
// can not be told up, or that refuses the configuration, has previous put
// back: a file applied to no resource up would stay so, a resend of the
// same configuration changing nothing.
func applyDRBDConfig(ctx context.Context, dev drbdResource, cf string, previous []byte) error {
	if previous == nil {
		return nil
	}
	defined, err := dev.IsDefined(ctx)
	if err == nil && defined {
		err = dev.Adjust(ctx)
	}
	if err == nil {
		return nil
	}
	if restoreErr := writeDRBDConfig(cf, previous); restoreErr != nil {
		return fmt.Errorf("%w: the former configuration could not be put back: %s", err, restoreErr)
	}
	return fmt.Errorf("%w: the former configuration is put back", err)
}

// writeDRBDConfig replaces the drbd configuration file cf by data, renaming
// a file written aside over it: a write failing leaves the file as it was,
// never a part of data. The file aside, a dot file not named .res, is no
// configuration drbdadm reads.
func writeDRBDConfig(cf string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(cf), "."+filepath.Base(cf)+".")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(f.Name(), 0644); err != nil {
		return err
	}
	return os.Rename(f.Name(), cf)
}

// drbdConfigChange says whether the configuration data of the resource name
// replaces previous, the configuration of the node read with readErr: the
// configuration of a resource of this node is replaced by one naming its
// members still, as one a member joining sends. A configuration dropping
// one, as a leader making the resource again would send, is refused, the
// members of the resource keeping theirs, and so is any configuration when
// the one of the node can not be read, which might name members. It returns
// unchanged when data is the configuration already, or the http status of
// the refusal and its error.
func drbdConfigChange(name string, previous []byte, readErr error, data []byte) (unchanged bool, code int, err error) {
	switch {
	case errors.Is(readErr, os.ErrNotExist):
		return false, 0, nil
	case readErr != nil:
		return false, http.StatusInternalServerError, fmt.Errorf("read the drbd configuration of %s: %w", name, readErr)
	case bytes.Equal(previous, data):
		return true, 0, nil
	}
	if missing := drbd.ResMissingHosts(previous, data); len(missing) > 0 {
		return false, http.StatusConflict, fmt.Errorf("the drbd configuration of %s drops its members %s: refused", name, strings.Join(missing, " "))
	}
	return false, 0, nil
}
