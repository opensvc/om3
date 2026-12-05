package commoncmd

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/opensvc/om3/v3/core/actionrouter"
	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/nodeaction"
	"github.com/opensvc/om3/v3/core/nodeselector"
	"github.com/opensvc/om3/v3/daemon/api"
)

type CmdClusterUpdatePkg struct {
	OptsAsync
	Color  string
	Output string
	Sort   string
}

// NewCmdClusterUpdate is the parent of the cluster update commands. It is
// the orchestrated one, its commands sitting under it.
func NewCmdClusterUpdate() *cobra.Command {
	return &cobra.Command{
		GroupID: GroupIDOrchestrated,
		Use:     "update",
		Short:   "update the opensvc packages of the cluster nodes",
	}
}

func NewCmdClusterUpdatePkg() *cobra.Command {
	var options CmdClusterUpdatePkg
	cmd := &cobra.Command{
		Use:   "pkg",
		Args:  cobra.NoArgs,
		Short: "upgrade the opensvc packages of all the nodes, one node at a time",
		Long: `Upgrade the opensvc packages of all the cluster nodes, one node at a time.

The nodes are asked by an orchestration, as a freeze of the cluster is, which
--wait waits for the end of and "om cluster abort" stops. Each node runs
"om node update pkg" in turn, in the order of the cluster nodes, once every
node of the cluster is live and idle: the upgrade of opensvc-server restarts
the daemon, and the next node waits for the one before it to be back. The
upgrade is given up when it fails on a node, and refused while a node of the
cluster is not live.

A node upgrading is in the "upgrade" state, which the peers treat as a
maintenance: its data is kept while its daemon restarts, and the services it
runs go on running.

An upgrade to a new data format level ends the exchange of data between the
nodes upgraded and the others: the nodes left upgrade then all at once, to
exchange their data again as soon as can be, and the orchestration of the
services is paused meanwhile. It is refused while a node runs a lower level
than the node asked, which ignores the request: run "om node update pkg" on
that node. A node whose daemon restarts freezes itself when its peers are not
back within node.rejoin_grace_period: the nodes left frozen once the upgrade
is over are said, to thaw with "om cluster thaw" once checked.

The wait of --wait goes through the restart of the daemon the command talks
to, and holds until every node is back idle: an hour at most by default, a
package manager run, a daemon restart and a rejoin per node taking longer
than the few minutes other orchestrations are given. The logs --follow
streams stop at that restart.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return options.Run()
		},
	}
	flags := cmd.Flags()
	FlagColor(flags, &options.Color)
	FlagOutput(flags, &options.Output)
	FlagSort(flags, &options.Sort)
	FlagsAsync(flags, &options.OptsAsync)
	// A cluster takes longer to upgrade than the default wait of an
	// orchestration: a package manager run, a daemon restart and a rejoin
	// per node.
	if f := flags.Lookup("time"); f != nil {
		_ = f.Value.Set("1h")
		f.DefValue = "1h"
	}
	return cmd
}

func (t *CmdClusterUpdatePkg) Run() error {
	// The nodes to wait for are read before the upgrade is asked: the daemon
	// asked may be the first to restart.
	var nodes []string
	if t.Wait || t.Follow {
		c, err := client.New()
		if err != nil {
			return err
		}
		if nodes, err = nodeselector.New("*", nodeselector.WithClient(c)).Expand(); err != nil {
			return err
		}
	}
	return nodeaction.New(
		nodeaction.WithAsyncTarget(node.MonitorGlobalExpectUpgraded.String()),
		nodeaction.WithAsyncTime(t.Time),
		nodeaction.WithAsyncWait(t.Wait),
		nodeaction.WithAsyncWatch(t.Watch),
		nodeaction.WithAsyncFollow(t.Follow),
		nodeaction.WithAsyncWaitFunc(func(ctx context.Context, c *client.T, id uuid.UUID, _ string) error {
			if err := actionrouter.WaitOrchestrationThroughRestarts(ctx, c, id, nodes); err != nil {
				return err
			}
			if frozen := frozenNodes(ctx, c, nodes); len(frozen) > 0 {
				fmt.Fprintln(os.Stderr, frozenNodesWarning(frozen))
			}
			return nil
		}),
		nodeaction.WithFormat(t.Output),
		nodeaction.WithSort(t.Sort),
		nodeaction.WithColor(t.Color),
		nodeaction.WithLocal(false),
	).Do()
}

// frozenNodes returns the nodes frozen once the upgrade is over, nothing when
// they can not be read: the upgrade is done, and this is only what is left
// to look at.
func frozenNodes(ctx context.Context, c *client.T, nodes []string) []string {
	resp, err := c.GetNodesWithResponse(ctx, &api.GetNodesParams{})
	if err != nil || resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
		return nil
	}
	frozen := make(map[string]bool)
	for _, item := range resp.JSON200.Items {
		if item.Data.Status != nil && !item.Data.Status.FrozenAt.IsZero() {
			frozen[item.Meta.Node] = true
		}
	}
	var l []string
	for _, nodename := range nodes {
		if frozen[nodename] {
			l = append(l, nodename)
		}
	}
	return l
}

// frozenNodesWarning says the nodes left frozen after the upgrade. A node
// whose daemon restarts freezes itself when its peers are not all back
// within node.rejoin_grace_period, as when the upgrade restarts them at
// once, and as a node of a new data format level does, its peers not
// upgraded yet not counted back: the upgrade succeeded all the same.
func frozenNodesWarning(nodes []string) string {
	return fmt.Sprintf("warning: the nodes %s are frozen: a node whose daemon restarts freezes itself when its peers are not back within node.rejoin_grace_period, as during an upgrade. Check them, then thaw with: om cluster thaw",
		strings.Join(nodes, ", "))
}
