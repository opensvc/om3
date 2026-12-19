package daemonapi

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/keyop"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/file"
	"github.com/opensvc/om3/v3/util/funcopt"
	"github.com/opensvc/om3/v3/util/key"
	"github.com/opensvc/om3/v3/util/pubsub"
)

func (a *DaemonAPI) PatchObjectConfig(ctx echo.Context, namespace string, kind naming.Kind, name string, params api.PatchObjectConfigParams) error {
	log := LogHandler(ctx, "patchObjectConfig")

	if kind == naming.KindNscfg {
		if v, err := assertNamespaceConfigWriter(ctx); !v {
			return err
		}
	} else if v, err := assertAdmin(ctx, namespace); !v {
		return err
	}

	sets := make(keyop.L, 0)
	unsets := make(key.L, 0)
	deletes := make([]string, 0)

	if params.Set != nil {
		sets = keyop.ParseOps(*params.Set)
	}
	if params.Unset != nil {
		unsets = key.ParseStrings(*params.Unset)
	}
	if params.Delete != nil {
		for _, section := range *params.Delete {
			if section == "" {
				// Prevents from accidental remove DEFAULT section. SectionsByName("")
				// return "DEFAULT". Use explicit section="DEFAULT" to remove DEFAULT section.
				continue
			}
			deletes = append(deletes, section)
		}
	}
	if len(sets)+len(unsets)+len(deletes) == 0 {
		return JSONProblemf(ctx, http.StatusBadRequest, "No valid update requested", "")
	}

	p, err := naming.NewPath(namespace, kind, name)
	if err != nil {
		return JSONProblemf(ctx, http.StatusBadRequest, "Invalid parameters", "%s", err)
	}
	log = naming.LogWithPath(log, p)

	// The size an object is configured to hold is the target a running resize
	// reads on every node, so changing it while one runs makes that resize
	// grow to a size its own request never named. The daemon is where the
	// write and the orchestration meet, so it is where this is caught: the
	// client cannot, its view of a monitor trailing the request that set it.
	if err := refuseSizeWhileResizing(p, sets); err != nil {
		return JSONProblemf(ctx, http.StatusConflict, "Resize in progress", "%s", err)
	}

	waitCtx, cancel, waiting, err := waitContext(ctx, params.Wait)
	if err != nil {
		return JSONProblemf(ctx, http.StatusBadRequest, "Invalid parameters", "%s", err)
	}
	defer cancel()

	instanceConfigData := instance.ConfigData.GetByPath(p)

	if _, ok := instanceConfigData[a.localhost]; ok && params.DryRun != nil && *params.DryRun {
		// Every check of the update, and no write: the answer is the
		// alerts of the checks, as a dry run of a configuration file
		// write answers them.
		check := a.newConfigCheck(ctx, p, true)
		if _, err := planConfigUpdate(check, log, deletes, unsets, sets, params.Force != nil && *params.Force); err != nil {
			return configUpdateProblem(ctx, err)
		}
		return check.answer()
	} else if ok {
		var sub *pubsub.Subscription
		if waiting {
			sub = a.subscribeConfigPropagation(fmt.Sprintf("api.patch_object_config %s %s", p, ctx.Get("uuid")), p)
			defer func() { _ = sub.Stop() }()
		}
		changed, err := configUpdate(ctx, log, p, deletes, unsets, sets, params.Force != nil && *params.Force)
		if err != nil {
			return configUpdateProblem(ctx, err)
		}
		if changed {
			a.announceConfigFileWritten(p)
		}
		// Answer with the timestamp the configuration now carries, as a
		// configuration file write does, so the caller can require it of what
		// it goes on to ask of the instances.
		mtime := file.ModTime(p.ConfigFile())
		if !mtime.IsZero() {
			ctx.Response().Header().Add(api.HeaderLastModified, mtime.Format(time.RFC3339Nano))
		}
		// Asked to wait, the answer is held until the configuration has
		// reached every live node of the object, which is when an action
		// asked of any of them runs on it. The write is done either way: a
		// wait that expires says where the configuration has not landed yet,
		// and is not a failure of the write.
		if waiting && !mtime.IsZero() {
			if lagging := a.waitConfigPropagated(waitCtx, sub, p, mtime); len(lagging) > 0 {
				return JSONProblemf(ctx, http.StatusRequestTimeout, "Configuration still propagating",
					"the configuration of %s is committed as of %s, and has not reached %s before the wait expired",
					p, mtime.Format(time.RFC3339Nano), strings.Join(lagging, ", "))
			}
		}
		answer := api.Committed{IsChanged: changed}
		if changed && kind == naming.KindNscfg {
			if l := namespaceClaimWarnings(namespace); len(l) > 0 {
				for _, w := range l {
					log.Warnf("%s", w)
				}
				answer.Warnings = &l
			}
		}
		return ctx.JSON(http.StatusOK, answer)
	}

	for nodename := range instanceConfigData {
		var proxyOpts []funcopt.O
		if waiting {
			// The peer holds the answer for as long as the wait, which is
			// longer than a client allows an answer by default. The request
			// of the caller bounds it instead.
			proxyOpts = append(proxyOpts, client.WithTimeout(0))
		}
		c, err := a.newProxyClient(ctx, nodename, proxyOpts...)
		if err != nil {
			log.Warnf("new client for %s@%s: %s", p, nodename, err)
			return JSONProblemf(ctx, http.StatusInternalServerError, "New client", "%s: %s", nodename, err)
		}
		if resp, err := c.PatchObjectConfigWithResponse(ctx.Request().Context(), namespace, kind, name, &params); err != nil {
			log.Warnf("request proxy %s@%s: %s", p, nodename, peerErrCause(err))
			return JSONProblemf(ctx, http.StatusInternalServerError, "Request peer", "%s: %s", nodename, err)
		} else {
			log.Tracef("request proxy to %s for %s status: %s", nodename, p, resp.Status())
			// The peer is where the write landed, so the timestamp the
			// configuration now carries is in its answer and nowhere else.
			// Dropping it here leaves a caller that reached the cluster
			// through a node not holding the object with nothing to name what
			// it just wrote, and so nothing to require of the actions it goes
			// on to ask of the instances.
			if v := resp.HTTPResponse.Header.Get(api.HeaderLastModified); v != "" {
				ctx.Response().Header().Add(api.HeaderLastModified, v)
			}
			if len(resp.Body) > 0 {
				return ctx.JSONBlob(resp.StatusCode(), resp.Body)
			} else {
				return ctx.NoContent(resp.StatusCode())
			}
		}
	}

	log.Tracef("can't patch: object not found %s", p)
	return JSONProblemf(ctx, http.StatusNotFound, "Not found", "object not found: %s", p)
}

// refuseSizeWhileResizing stops a write of the configured size of an object a
// resize orchestration is running on.
func refuseSizeWhileResizing(p naming.Path, sets keyop.L) error {
	setsSize := false
	for _, op := range sets {
		if op.Key.Option == "size" && (op.Key.Section == "" || op.Key.Section == "DEFAULT") {
			setsSize = true
			break
		}
	}
	if !setsSize {
		return nil
	}
	for nodename, instMon := range instance.MonitorData.GetByPath(p) {
		if instMon.GlobalExpect == instance.MonitorGlobalExpectResized {
			return fmt.Errorf("%s is already resizing, asked of %s: wait for it to end, or abort it with \"om %s abort\"", p, nodename, p)
		}
	}
	return nil
}

// configUpdateProblem answers the refusal of a configuration update, or its
// failure. A refusal of the checks is answered as the write of the whole
// file answers it, with its own status, title and detail.
func configUpdateProblem(ctx echo.Context, err error) error {
	var refusal *configRefusal
	if errors.As(err, &refusal) {
		return JSONProblemf(ctx, refusal.status, refusal.title, "%s", refusal.detail)
	}
	status := configUpdateStatus(err)
	title := "Update config"
	switch {
	case status == http.StatusForbidden:
		title = "Forbidden"
	case errors.Is(err, ErrHoldConflict):
		title = api.ProblemTitleHeld
	}
	return JSONProblemf(ctx, status, title, "%s", err)
}

// configUpdateStatus returns the status the error of a configuration update
// is answered with: the one of the refusal for a refusal of the checks,
// whatever its error wraps, so a check added later is answered as it says
// without a word here. The other errors are told by what they wrap, and one
// wrapping nothing known is a failure of the update itself.
func configUpdateStatus(err error) int {
	var refusal *configRefusal
	switch {
	case errors.As(err, &refusal):
		return refusal.status
	case errors.Is(err, ErrDenied) || errors.Is(err, ErrClaimOverrun):
		return http.StatusForbidden
	case errors.Is(err, ErrInvalidConfig), errors.Is(err, xconfig.ErrUnknownType):
		return http.StatusBadRequest
	case errors.Is(err, ErrHoldConflict), errors.Is(err, ErrConfigChanged):
		return http.StatusConflict
	default:
		return http.StatusInternalServerError
	}
}
