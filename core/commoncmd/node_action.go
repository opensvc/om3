package commoncmd

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/nodeaction"
	"github.com/opensvc/om3/v3/core/nodeselector"
	"github.com/opensvc/om3/v3/core/output"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/xsession"
)

type (
	// nodeClearResult is the answer of a node asked to reset its monitor
	// state.
	nodeClearResult struct {
		Nodename string `json:"nodename"`
		Status   string `json:"status"`
	}

	nodeClearResults []nodeClearResult
)

const (
	// NodeClearStatusCleared is the status of a node that reset its
	// monitor state.
	NodeClearStatusCleared = "cleared"

	nodeClearDefaultOutput = "tab=NODE:nodename,STATUS:status"
)

func (t nodeClearResult) Unstructured() map[string]any {
	return map[string]any{
		"nodename": t.Nodename,
		"status":   t.Status,
	}
}

// NodeDrain asks each of the nodes selected to drain: to freeze and shut
// its instances down. A node orchestrates its own drain, and the answers
// render as a row per node, NODE ORCHESTRATION_ID STATUS, as the answers to
// an object orchestration request do.
func NodeDrain(g OptsGlobal, a OptsAsync, nodeSelector string) error {
	return nodeOrchestration(g, a, nodeSelector, "drained", func(ctx context.Context, c *client.T, nodename string) (api.OrchestrationQueued, error) {
		resp, err := c.PostPeerActionDrainWithResponse(ctx, nodename)
		if err != nil {
			return api.OrchestrationQueued{}, err
		}
		if resp.JSON200 == nil {
			return api.OrchestrationQueued{}, errors.New(nodeProblemText(resp, resp.Body))
		}
		return *resp.JSON200, nil
	})
}

// NodeAbort asks each of the nodes selected to abort the orchestration it
// runs, and renders the answers as NodeDrain does.
func NodeAbort(g OptsGlobal, a OptsAsync, nodeSelector string) error {
	return nodeOrchestration(g, a, nodeSelector, "aborted", func(ctx context.Context, c *client.T, nodename string) (api.OrchestrationQueued, error) {
		resp, err := c.PostPeerActionAbortWithResponse(ctx, nodename)
		if err != nil {
			return api.OrchestrationQueued{}, err
		}
		if resp.JSON200 == nil {
			return api.OrchestrationQueued{}, errors.New(nodeProblemText(resp, resp.Body))
		}
		return *resp.JSON200, nil
	})
}

func nodeOrchestration(g OptsGlobal, a OptsAsync, nodeSelector, target string, f func(context.Context, *client.T, string) (api.OrchestrationQueued, error)) error {
	return nodeaction.New(
		nodeaction.WithRemoteNodes(nodeSelector),
		nodeaction.WithObjectSelector(g.ObjectSelector),
		nodeaction.WithAsyncTarget(target),
		nodeaction.WithAsyncTime(a.Time),
		nodeaction.WithAsyncWait(a.Wait),
		nodeaction.WithAsyncWatch(a.Watch),
		nodeaction.WithAsyncFollow(a.Follow),
		nodeaction.WithFormat(g.Output),
		nodeaction.WithSort(g.Sort),
		nodeaction.WithColor(g.Color),
		nodeaction.WithAsyncNodeFunc(f),
	).Do()
}

// NodeFreeze asks the daemon of each of the nodes selected to freeze its
// node, in an exec of the session of this command. The answers render as a
// row per node, NODE SESSION_ID EXEC_ID, as the answers to an instance
// action submitted to nodes do, and a wait or a follow waits for the end of
// these execs.
func NodeFreeze(g OptsGlobal, a OptsAsync, nodeSelector string) error {
	return nodeSessionAction(g, a, nodeSelector, func(ctx context.Context, c *client.T, nodename string) (any, error) {
		sessionID := xsession.SessionID().UUID()
		resp, err := c.PostPeerActionFreezeWithResponse(ctx, nodename, &api.PostPeerActionFreezeParams{SessionID: &sessionID})
		if err != nil {
			return nil, fmt.Errorf("%s: %w", nodename, err)
		}
		if resp.JSON200 == nil {
			return nil, NodeProblemError(nodename, resp, resp.Body)
		}
		return *resp.JSON200, nil
	})
}

// NodeUnfreeze asks the daemon of each of the nodes selected to unfreeze
// its node, as NodeFreeze asks to freeze it.
func NodeUnfreeze(g OptsGlobal, a OptsAsync, nodeSelector string) error {
	return nodeSessionAction(g, a, nodeSelector, func(ctx context.Context, c *client.T, nodename string) (any, error) {
		sessionID := xsession.SessionID().UUID()
		resp, err := c.PostPeerActionUnfreezeWithResponse(ctx, nodename, &api.PostPeerActionUnfreezeParams{SessionID: &sessionID})
		if err != nil {
			return nil, fmt.Errorf("%s: %w", nodename, err)
		}
		if resp.JSON200 == nil {
			return nil, NodeProblemError(nodename, resp, resp.Body)
		}
		return *resp.JSON200, nil
	})
}

// NodeDequeue asks the daemon of each of the nodes selected to run the
// actions the collector queued for its node, as NodeFreeze asks to freeze
// it.
func NodeDequeue(g OptsGlobal, a OptsAsync, nodeSelector string) error {
	return nodeSessionAction(g, a, nodeSelector, func(ctx context.Context, c *client.T, nodename string) (any, error) {
		sessionID := xsession.SessionID().UUID()
		resp, err := c.PostPeerActionDequeueWithResponse(ctx, nodename, &api.PostPeerActionDequeueParams{SessionID: &sessionID})
		if err != nil {
			return nil, fmt.Errorf("%s: %w", nodename, err)
		}
		if resp.JSON200 == nil {
			return nil, NodeProblemError(nodename, resp, resp.Body)
		}
		return *resp.JSON200, nil
	})
}

func nodeSessionAction(g OptsGlobal, a OptsAsync, nodeSelector string, f func(context.Context, *client.T, string) (any, error)) error {
	if nodeSelector == "" {
		return fmt.Errorf("--node must be specified")
	}
	c, err := client.New()
	if err != nil {
		return err
	}
	if g.Sort == "" {
		// The nodes answer in no order: the rows are in the order of
		// their names unless another is asked.
		g.Sort = "nodename"
	}
	return nodeaction.New(
		nodeaction.WithRemoteNodes(nodeSelector),
		nodeaction.WithObjectSelector(g.ObjectSelector),
		nodeaction.WithNodesRequired(),
		nodeaction.WithAsyncTime(a.Time),
		nodeaction.WithAsyncWait(a.Wait),
		nodeaction.WithAsyncWatch(a.Watch),
		nodeaction.WithAsyncFollow(a.Follow),
		nodeaction.WithFormat(g.Output),
		nodeaction.WithSort(g.Sort),
		nodeaction.WithColor(g.Color),
		nodeaction.WithRemoteFunc(func(ctx context.Context, nodename string) (any, error) {
			return f(ctx, c, nodename)
		}),
	).Do()
}

// nodeClearOne asks the node nodename to reset its monitor state to idle.
// Its error is what is wrong, with no node name.
func nodeClearOne(ctx context.Context, c *client.T, nodename string) error {
	resp, err := c.PostNodeActionClearWithResponse(ctx, nodename)
	if err != nil {
		return err
	}
	if resp.StatusCode() != 200 {
		return errors.New(nodeProblemText(resp, resp.Body))
	}
	return nil
}

// NodeClear asks each of the nodes selected to reset its monitor state to
// idle, and renders a row per node, NODE STATUS, in the order of the
// selection: "cleared", or "error: " and what is wrong.
//
// A node has done it when it answers: there is no session nor orchestration
// to wait for. Every node is asked and every answer is collected before
// anything is rendered: the refusal of a node hides the answer of no other.
func NodeClear(g OptsGlobal, nodeSelector string) error {
	if nodeSelector == "" {
		return fmt.Errorf("--node must be specified")
	}
	c, err := client.New()
	if err != nil {
		return err
	}
	nodenames, err := nodeselector.New(nodeSelector, nodeselector.WithClient(c)).Expand()
	if err != nil {
		return err
	}
	if len(nodenames) == 0 {
		return fmt.Errorf("no node matching %s", nodeSelector)
	}
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		rejected int
	)
	ctx := context.Background()
	// A result per node, each written by the goroutine of its node only.
	rs := make(nodeClearResults, len(nodenames))
	for i, nodename := range nodenames {
		wg.Add(1)
		go func(i int, nodename string) {
			defer wg.Done()
			r := nodeClearResult{Nodename: nodename, Status: NodeClearStatusCleared}
			if err := nodeClearOne(ctx, c, nodename); err != nil {
				r.Status = "error: " + err.Error()
				mu.Lock()
				rejected++
				mu.Unlock()
			}
			rs[i] = r
		}(i, nodename)
	}
	wg.Wait()
	errs := output.Renderer{
		DefaultOutput: nodeClearDefaultOutput,
		Output:        g.Output,
		Sort:          g.Sort,
		Color:         g.Color,
		Data:          rs,
		Colorize:      rawconfig.Colorize,
	}.Print()
	if rejected > 0 {
		errs = errors.Join(errs, fmt.Errorf("actions rejected: %d", rejected))
	}
	return errs
}
