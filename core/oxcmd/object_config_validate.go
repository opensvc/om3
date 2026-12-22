package oxcmd

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/nodeselector"
	"github.com/opensvc/om3/v3/core/xerrors"
	"github.com/opensvc/om3/v3/daemon/api"
)

type (
	CmdObjectConfigValidate struct {
		OptsGlobal
		NodeSelector string

		// Config is a draft configuration to validate, a file path or -
		// for stdin, rather than the one the object holds.
		Config string
	}
)

// Run validates the configuration of the selected objects on the selected
// nodes of each, as om validate config does on the node it runs on: the
// checks the drivers make loading the resources are the node's.
//
// With Config, it validates that draft instead, as the daemon checks a
// write of it to the object.
func (t *CmdObjectConfigValidate) Run(kind string) error {
	if t.Config != "" {
		return commoncmd.ValidateDraftConfig(context.Background(), t.ObjectSelector, t.Config, t.Output, t.Sort, t.Color)
	}
	mergedSelector := commoncmd.MergeSelector("", t.ObjectSelector, kind, "")
	c, err := client.New()
	if err != nil {
		return err
	}
	ctx := context.Background()
	resp, err := c.GetObjectsWithResponse(ctx, &api.GetObjectsParams{Path: &mergedSelector})
	if err != nil {
		return err
	} else if resp.JSON200 == nil {
		return fmt.Errorf("get objects: %s", resp.Status())
	}
	nodes, err := nodeselector.New(t.NodeSelector, nodeselector.WithClient(c)).Expand()
	if err != nil {
		return err
	}
	type target struct {
		path naming.Path
		node string
	}
	targets := make([]target, 0)
	for _, item := range resp.JSON200.Items {
		p, err := naming.ParsePath(item.Meta.Object)
		if err != nil {
			return err
		}
		core, err := item.Data.AsObjectCore()
		if err != nil {
			return err
		}
		for _, node := range nodes {
			// An object scoped to no node, as a sec, is on every node.
			if len(core.Scope) == 0 || slices.Contains(core.Scope, node) {
				targets = append(targets, target{path: p, node: node})
			}
		}
	}
	if len(targets) == 0 {
		switch {
		case t.IgnoreNotFound:
			return nil
		case len(resp.JSON200.Items) == 0:
			// No node knows the object, where an object with no
			// instance on the nodes selected is one the cluster knows.
			return fmt.Errorf("%s: %w", mergedSelector, xerrors.ObjectNotFound)
		default:
			return fmt.Errorf("no instance of %s on %s", mergedSelector, t.NodeSelector)
		}
	}
	var (
		mu   sync.Mutex
		wg   sync.WaitGroup
		errs error
	)
	alerts := api.ConfigAlertList{Kind: "ConfigAlertList", Items: make(api.ConfigAlertItems, 0)}
	for _, e := range targets {
		wg.Add(1)
		go func(p naming.Path, node string) {
			defer wg.Done()
			items, err := commoncmd.InstanceConfigValidate(ctx, c, p, node)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = errors.Join(errs, err)
				return
			}
			alerts.Items = append(alerts.Items, items...)
		}(e.path, e.node)
	}
	wg.Wait()
	commoncmd.SortConfigAlerts(alerts.Items)
	errs = errors.Join(errs, commoncmd.PrintConfigAlerts(alerts.Items, t.Output, t.Sort, t.Color))
	return errors.Join(errs, commoncmd.ConfigAlertErrors(alerts.Items))
}
