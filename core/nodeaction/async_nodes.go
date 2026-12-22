package nodeaction

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"

	"github.com/google/uuid"

	"github.com/opensvc/om3/v3/core/actionlogs"
	"github.com/opensvc/om3/v3/core/actionrouter"
	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/nodeselector"
	"github.com/opensvc/om3/v3/core/output"
	"github.com/opensvc/om3/v3/core/rawconfig"
)

type (
	// nodeAsyncResult is the answer of a node to an orchestration request,
	// in the shape an object orchestration request answers with, the node
	// in place of the path.
	nodeAsyncResult struct {
		Nodename        string    `json:"nodename"`
		OrchestrationID uuid.UUID `json:"orchestration_id,omitempty"`
		Status          string    `json:"status,omitempty"`

		// acceptedBy is the node that accepted the orchestration, which
		// a wait asks.
		acceptedBy string

		// err is what the node refused the request for.
		err error
	}

	nodeAsyncResults []nodeAsyncResult
)

// nodeAsyncDefaultOutput is the default output of an action each node
// selected orchestrates: the table of an object orchestration request, the
// node in place of the object.
const nodeAsyncDefaultOutput = "tab=NODE:nodename,ORCHESTRATION_ID:orchestration_id,STATUS:status"

func (t nodeAsyncResult) Unstructured() map[string]any {
	return map[string]any{
		"nodename":         t.Nodename,
		"orchestration_id": t.OrchestrationID.String(),
		"status":           t.Status,
	}
}

// doAsyncNodes submits the action to each of the nodes selected, which
// orchestrates it on its own, and renders a row per node, in the order of
// the selection: the orchestration id and "accepted" or "queued", or "error:
// " and what is wrong. A follow streams the logs of the orchestrations
// accepted in place of the rows, and says the refusals as errors. A wait or
// a follow waits for the end of every orchestration accepted.
//
// Every node is asked and every answer is collected before anything is
// rendered: the refusal of a node hides the answer of no other.
func (t T) doAsyncNodes() error {
	c, err := client.New(client.WithTimeout(0))
	if err != nil {
		return err
	}
	if t.NodeSelector == "" {
		return fmt.Errorf("a node selector expression is required")
	}
	var (
		ctx    context.Context
		cancel context.CancelFunc
		errs   error
		wg     sync.WaitGroup
	)
	if t.WaitDuration > 0 {
		ctx, cancel = context.WithTimeout(context.Background(), t.WaitDuration)
	} else {
		ctx, cancel = context.WithCancel(context.Background())
	}
	defer cancel()
	// The client has no timeout, for the waits: the selection of the nodes
	// is bounded by the time of the action, as its submission is.
	nodenames, err := nodeselector.New(t.NodeSelector, nodeselector.WithClient(c), nodeselector.WithContext(ctx)).Expand()
	if err != nil {
		return err
	}
	if len(nodenames) == 0 {
		return fmt.Errorf("no node matching %s", t.NodeSelector)
	}

	// A result per node, each written by the goroutine of its node only.
	rs := make(nodeAsyncResults, len(nodenames))
	for i, nodename := range nodenames {
		wg.Add(1)
		go func(i int, nodename string) {
			defer wg.Done()
			r := nodeAsyncResult{Nodename: nodename}
			if queued, err := t.AsyncNodeFunc(ctx, c, nodename); err != nil {
				r.err = err
				r.Status = "error: " + err.Error()
			} else {
				r.OrchestrationID = queued.OrchestrationID
				r.Status = queued.Status()
				if queued.Node != nil {
					r.acceptedBy = *queued.Node
				}
			}
			rs[i] = r
		}(i, nodename)
	}
	wg.Wait()

	accepted := make(nodeAsyncResults, 0, len(rs))
	for _, r := range rs {
		if r.err == nil {
			accepted = append(accepted, r)
		}
	}

	// A follow streams the logs of the orchestrations until they end, so
	// it waits for their end.
	wait := t.Wait || t.Follow
	if t.Follow {
		// The logs of the orchestrations accepted, rather than their ids,
		// and the refusals, which have no logs.
		ids := make([]uuid.UUID, 0, len(accepted))
		for _, r := range rs {
			if r.err != nil {
				errs = errors.Join(errs, fmt.Errorf("%s: %w", r.Nodename, r.err))
			} else {
				ids = append(ids, r.OrchestrationID)
			}
		}
		if len(ids) > 0 {
			orchestrationLogs, err := actionlogs.StartOrchestrationLogs(ctx, c, ids, t.Output)
			if err != nil {
				_, _ = fmt.Fprintln(os.Stderr, err)
			}
			defer orchestrationLogs.Stop()
		}
	} else {
		errs = errors.Join(errs, output.Renderer{
			DefaultOutput: nodeAsyncDefaultOutput,
			Output:        t.Output,
			Sort:          t.Sort,
			Color:         t.Color,
			Data:          rs,
			Colorize:      rawconfig.Colorize,
		}.Print())
	}
	if wait && len(accepted) > 0 {
		waitErrs := make([]error, len(accepted))
		for i, r := range accepted {
			wg.Add(1)
			go func(i int, r nodeAsyncResult) {
				defer wg.Done()
				var err error
				if t.WaitFunc != nil {
					err = t.WaitFunc(ctx, c, r.OrchestrationID, r.acceptedBy)
				} else {
					err = actionrouter.WaitOrchestration(ctx, c, r.OrchestrationID, r.acceptedBy)
				}
				if err != nil {
					waitErrs[i] = fmt.Errorf("%s: %w", r.Nodename, err)
				}
			}(i, r)
		}
		wg.Wait()
		errs = errors.Join(errs, errors.Join(waitErrs...))
	}
	if rejected := len(rs) - len(accepted); rejected > 0 {
		errs = errors.Join(errs, fmt.Errorf("actions rejected: %d", rejected))
	}
	if len(accepted) > 0 {
		return actionrouter.Taken(errs)
	}
	return errs
}
