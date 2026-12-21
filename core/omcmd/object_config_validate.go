package omcmd

import (
	"context"
	"fmt"
	"sync"

	"github.com/opensvc/om3/v3/core/actioncontext"
	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/objectaction"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/hostname"
)

type (
	CmdObjectConfigValidate struct {
		OptsGlobal
		commoncmd.OptsLock

		// Config is a draft configuration the daemon validates, a file
		// path or - for stdin, rather than the one the object holds.
		Config string
	}
)

func (t *CmdObjectConfigValidate) Run(kind string) error {
	if t.Config != "" {
		// The checks of a write are the daemon's: the grants of the
		// caller, the claims and the holds of the cluster.
		return commoncmd.ValidateDraftConfig(context.Background(), t.ObjectSelector, t.Config, t.Output, t.Sort, t.Color)
	}
	mergedSelector := commoncmd.MergeSelector("", t.ObjectSelector, kind, "")
	// The alerts are listed as the api answers them, naming their node:
	// the ones of the objects of this node, validated here with or
	// without the daemon, and the ones of the objects with no instance
	// on this node, as the nodes holding them answer them.
	alerts := make(api.ConfigAlertItems, 0)
	alertsQ := make(chan api.ConfigAlertItems)
	done := make(chan bool)
	go func() {
		for {
			select {
			case moreAlerts := <-alertsQ:
				alerts = append(alerts, moreAlerts...)
			case <-done:
				return
			}
		}
	}()

	var wg sync.WaitGroup

	err := objectaction.New(
		objectaction.WithColor(t.Color),
		objectaction.WithIgnoreNotFound(t.IgnoreNotFound),
		objectaction.WithObjectSelector(mergedSelector),
		// An object with no instance on this node is validated by
		// the nodes holding it: the checks of the drivers are theirs.
		objectaction.WithPeerFunc(func(ctx context.Context, c *client.T, p naming.Path) (any, error) {
			wg.Add(1)
			defer wg.Done()
			nodes, err := commoncmd.InstanceNodes(ctx, c, p)
			if err != nil {
				return nil, err
			}
			l := make(api.ConfigAlertItems, 0)
			for _, node := range nodes {
				items, err := commoncmd.InstanceConfigValidate(ctx, c, p, node)
				if err != nil {
					return nil, err
				}
				l = append(l, items...)
			}
			alertsQ <- l
			return nil, nil
		}),
		objectaction.WithLocalFunc(func(ctx context.Context, p naming.Path) (interface{}, error) {
			wg.Add(1)
			defer wg.Done()
			o, err := object.New(p)
			if err != nil {
				return nil, err
			}
			c, ok := o.(object.Configurer)
			if !ok {
				return nil, fmt.Errorf("%s is not a configurer", o)
			}
			ctx = actioncontext.WithLockDisabled(ctx, t.Disable)
			ctx = actioncontext.WithLockTimeout(ctx, t.Timeout)
			if moreAlerts, err := c.ValidateConfig(ctx); err != nil {
				return nil, err
			} else {
				// The checks the drivers make when the object loads
				// its resources, on this node.
				if v, ok := o.(interface{ ValidateResources() xconfig.Alerts }); ok {
					moreAlerts = append(moreAlerts, v.ValidateResources()...)
				}
				alertsQ <- localConfigAlertItems(moreAlerts)
			}
			return nil, nil
		}),
	).Do()

	if err != nil {
		return err
	}

	wg.Wait()
	done <- true

	commoncmd.SortConfigAlerts(alerts)
	if err := commoncmd.PrintConfigAlerts(alerts, t.Output, t.Sort, t.Color); err != nil {
		return err
	}
	return commoncmd.ConfigAlertErrors(alerts)
}

// localConfigAlertItems returns the alerts of a validation run on this node,
// as the api answers them.
func localConfigAlertItems(alerts xconfig.Alerts) api.ConfigAlertItems {
	l := make(api.ConfigAlertItems, 0, len(alerts))
	for _, e := range alerts {
		path, drv := "", ""
		if !e.Path.IsZero() {
			path = e.Path.String()
		}
		if !e.Driver.IsZero() {
			drv = e.Driver.String()
		}
		l = append(l, api.ConfigAlert{
			Node:    hostname.Hostname(),
			Path:    path,
			Level:   api.ConfigAlertLevel(e.Level.String()),
			Kind:    e.Kind.String(),
			Key:     e.Key.String(),
			Driver:  drv,
			Comment: e.Comment,
		})
	}
	return l
}

// errorsOf returns an error when alerts has errors, so the validation exits
// non-zero for a configuration that is not good.
func errorsOf(alerts xconfig.Alerts) error {
	if n := len(alerts.Errors()); n > 0 {
		return fmt.Errorf("the configuration has %d error(s)", n)
	}
	return nil
}
