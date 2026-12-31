package daemonapi

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/opensvc/om3/v3/core/actioncontext"
	"github.com/opensvc/om3/v3/core/clusternode"
	"github.com/opensvc/om3/v3/core/flagfile"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/file"
	"github.com/opensvc/om3/v3/util/funcopt"
	"github.com/opensvc/om3/v3/util/key"
	"github.com/opensvc/om3/v3/util/pubsub"
)

// writeObjectConfigFile writes a whole configuration file, and with wait,
// holds the answer until it has reached every live node of the object, as a
// configuration update does.
//
// The file is written by the node the request reached, which need not be one
// of the nodes of the object, so the nodes waited for are the ones of the
// configuration written.
//
// The file is written only over the base the request was checked against,
// and the write is refused as a conflict if another landed since.
//
// With waitKnown, as a creation asks with wait_local, the answer is held
// until this daemon knows the object, so the request that follows finds it:
// the daemon learns of an object once the first status of its instance is
// in, and a provision asked before was told the object did not exist. It is
// held as long as the wait with one, objectKnownTimeout without.
//
// With flagStopped, as a creation asks of an object the daemon would start
// on its own, the instance is flagged stopped on this node before the
// configuration lands, which the daemon acts on, by the write that lands
// alone, under the lock of the file: a write refused, by a check or by
// another write landing first, leaves the flag as it found it.
//
// The first object of a namespace that does not exist, as check found, creates
// the namespace: its configuration is written before the object's, and the
// waits hold for both.
//
// The checks are the ones of check, which the caller ran the first of, the
// keyword policy and the resources up: with check collecting, as a dry run
// and the validation of a draft ask, every check runs, nothing is written,
// and the answer is the alerts the checks found.
func (a *DaemonAPI) writeObjectConfigFile(ctx echo.Context, check *configCheck, body []byte, base configBase, wait *api.Wait, waitKnown, force, flagStopped bool) error {
	p := check.p
	waitCtx, cancel, waiting, err := waitContext(ctx, wait)
	if err != nil {
		return JSONProblemf(ctx, http.StatusBadRequest, "Invalid parameters", "%s", err)
	}
	defer cancel()
	// The certificate of the nodes names them, written whole as by a set.
	if !check.certNames(body) {
		return check.answer()
	}
	// A dry run writes nothing, not even the lock of the object, which a
	// validation takes, nor its files.
	vctx := ctx.Request().Context()
	opts := []funcopt.O{object.WithConfigData(body)}
	if check.collect {
		vctx = actioncontext.WithLockDisabled(vctx, true)
		opts = append(opts, object.WithVolatile(true))
	}
	o, err := object.New(p, opts...)
	if err != nil {
		return JSONProblemf(ctx, http.StatusInternalServerError, "New object", "%s", err)
	}
	configurer := o.(object.Configurer)
	alerts, err := configurer.ValidateConfig(vctx)
	if err != nil {
		return JSONProblemf(ctx, http.StatusInternalServerError, "Validate config", "%s", err)
	}
	if !check.validate(alerts, func() configRefusal {
		// Say which keywords are wrong: the error of the validation is nil
		// when it ran and found them.
		detail := alerts.Errors().StringWithoutMeta()
		return configRefusal{status: http.StatusBadRequest, title: "Validate config", detail: detail, err: invalidConfigError{errors.New(detail)}}
	}) {
		return check.answer()
	}
	if ok, err := check.claims(o, configurer.Config()); err != nil {
		return JSONProblemf(ctx, http.StatusInternalServerError, "Claims", "%s", err)
	} else if !ok {
		return check.answer()
	}
	if ok, err := check.holds(body, configScope(p, configurer), force); err != nil {
		return JSONProblemf(ctx, http.StatusInternalServerError, "Holds", "%s", err)
	} else if !ok {
		return check.answer()
	}
	if check.collect {
		return check.answer()
	}
	var knownSub *pubsub.Subscription
	if waitKnown {
		knownSub = a.subscribeObjectKnown(fmt.Sprintf("api.write_object_config_file.known %s %s", p, ctx.Get("uuid")), p)
		defer func() { _ = knownSub.Stop() }()
	}
	var sub *pubsub.Subscription
	if waiting {
		// Subscribed before the write, so no landing is missed between the
		// write and the wait.
		sub = a.subscribeConfigPropagation(fmt.Sprintf("api.write_object_config_file %s %s", p, ctx.Get("uuid")), p)
		defer func() { _ = sub.Stop() }()
	}
	if flagStopped {
		base = base.landing(func() (func(bool), error) {
			raised, err := flagfile.Raise(p.StoppedFile())
			if raised == nil {
				return nil, err
			}
			done := func(landed bool) {
				if landed {
					_ = raised.Keep()
				} else if err := raised.Lower(); err != nil {
					LogHandler(ctx, "writeObjectConfigFile").Warnf("%s: the configuration was not written, and the stopped flag set for it is kept: %s", p, err)
				}
			}
			if err != nil {
				return done, fmt.Errorf("flag the instance stopped: %w", err)
			}
			return done, nil
		})
	}
	created, err := a.createNamespace(ctx, check, waitKnown, waiting, force)
	if errors.Is(err, ErrConfigChanged) {
		return JSONProblemf(ctx, http.StatusConflict, "Create namespace", "%s", err)
	} else if err != nil {
		return JSONProblemf(ctx, http.StatusInternalServerError, "Create namespace", "%s", err)
	}
	defer created.stop()
	// Use the non-validating commit func as we already validate to emit an explicit error
	if err := base.commit(configurer.Config(), configurer.Config().RecommitInvalid); errors.Is(err, ErrConfigChanged) {
		return JSONProblemf(ctx, http.StatusConflict, "Commit", "%s", err)
	} else if err != nil {
		return JSONProblemf(ctx, http.StatusInternalServerError, "Commit", "%s", err)
	}
	a.announceConfigFileWritten(p)
	if waitKnown {
		knownCtx, knownCancel, bound := objectKnownContext(ctx.Request().Context(), waitCtx, waiting)
		defer knownCancel()
		if !created.waitKnown(knownCtx) || !a.waitObjectKnown(knownCtx, knownSub, p) {
			return JSONProblemf(ctx, http.StatusRequestTimeout, "Object not known yet",
				"%s is created, and not known to this daemon after %s", p, bound)
		}
	}
	warnSharedRootlessAccounts(ctx, p)
	// Answer with the timestamp the configuration now carries, so the caller
	// can require it of the actions it goes on to ask of the instances. This
	// write lands on the peer nodes a moment after it is acknowledged here,
	// and without the timestamp a caller has nothing to name the configuration
	// it just wrote.
	mtime := file.ModTime(p.ConfigFile())
	if !mtime.IsZero() {
		ctx.Response().Header().Add(api.HeaderLastModified, mtime.Format(time.RFC3339Nano))
	}
	// Asked to wait, the answer is held until the configuration has reached
	// every live node of its scope. The write is done either way: a wait that
	// expires says where the configuration has not landed yet, and is not a
	// failure of the write.
	if waiting {
		if lagging := created.waitPropagated(waitCtx); len(lagging) > 0 {
			return JSONProblemf(ctx, http.StatusRequestTimeout, "Configuration still propagating", "%s", created.laggingDetail(lagging))
		}
	}
	if waiting && !mtime.IsZero() {
		scope := configScope(p, configurer)
		lagging := a.waitConfigPropagatedTo(waitCtx, sub, func() []string {
			return a.configLaggardsIn(p, mtime, scope)
		})
		if len(lagging) > 0 {
			return JSONProblemf(ctx, http.StatusRequestTimeout, "Configuration still propagating",
				"the configuration of %s is committed as of %s, and has not reached %s before the wait expired",
				p, mtime.Format(time.RFC3339Nano), strings.Join(lagging, ", "))
		}
	}
	return ctx.NoContent(http.StatusNoContent)
}

// configScope is the nodes a configuration is installed on, as the instance
// config manager reads them: the cluster nodes for the cluster configuration,
// the nodes keyword for any other.
func configScope(p naming.Path, configurer object.Configurer) []string {
	if p.Kind == naming.KindCcfg {
		return clusternode.Get()
	}
	v, err := configurer.Config().Eval(key.New("DEFAULT", "nodes"))
	if err != nil {
		return nil
	}
	l, _ := v.([]string)
	return l
}

func (a *DaemonAPI) writeNodeConfigFile(ctx echo.Context, nodename string) error {
	body, err := io.ReadAll(ctx.Request().Body)
	if err != nil {
		return JSONProblemf(ctx, http.StatusInternalServerError, "Read body", "%s", err)
	}
	o, err := object.NewNode(object.WithConfigData(body))
	if err != nil {
		return JSONProblemf(ctx, http.StatusInternalServerError, "New object", "%s", err)
	}
	alerts, err := o.ValidateConfig()
	if err != nil {
		return JSONProblemf(ctx, http.StatusInternalServerError, "Validate config", "%s", err)
	}
	if alerts.HasError() {
		// Say which keywords are wrong: the error of the validation is nil
		// when it ran and found them.
		return JSONProblemf(ctx, http.StatusBadRequest, "Validate config", "%s", alerts.Errors().StringWithoutMeta())
	}
	// Use the non-validating commit func as we already validate to emit an explicit error
	if err := o.Config().RecommitInvalid(); err != nil {
		return JSONProblemf(ctx, http.StatusInternalServerError, "Commit", "%s", err)
	}
	return ctx.NoContent(http.StatusNoContent)
}
