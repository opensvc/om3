package commoncmd

import (
	"fmt"
	"os"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/nodeselector"
	"github.com/opensvc/om3/v3/util/logreader"
)

type (
	// CmdNodeLogs duplicates the omcmd and oxcmd CmdNodeLogs configuration for
	// fetching logs from nodes based on the specified NodeSelector.
	CmdNodeLogs struct {
		OptsGlobal
		OptsLogs
		NodeSelector string
	}
)

// Remote fetches logs remotely from the nodes specified by the NodeSelector,
// using concurrent streaming for each node.
// Returns an error if the client setup fails, no nodes are selected,
// or if there are issues during the process.
func (t *CmdNodeLogs) Remote() error {
	if err := t.Validate(); err != nil {
		return err
	}
	c, err := client.New(client.WithTimeout(0))
	if err != nil {
		return err
	}
	nodes, err := nodeselector.New(t.NodeSelector, nodeselector.WithClient(c)).Expand()
	if err != nil {
		return err
	}
	if len(nodes) == 0 {
		return fmt.Errorf("no nodes to fetch logs from")
	}

	// Create readers for all nodes
	streams := make([]logreader.NodeStream, 0, len(nodes))
	// unread counts the nodes whose logs could not be read, as one whose
	// journalctl can not apply the --grep asked, or refuses the --since or
	// --until asked: the command fails, after showing the logs of the
	// others.
	unread := 0
	for i, node := range nodes {
		reader, err := c.NewGetLogs(node).
			SetFilters(&t.Filter).
			SetGrep(t.Grep).
			SetLines(t.LinesParam()).
			SetSince(t.SinceParam()).
			SetUntil(t.UntilParam()).
			SetFollow(&t.Follow).
			GetReader()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			unread++
			continue
		}
		streams = append(streams, logreader.NodeStream{
			Node:   node,
			Reader: reader,
			Index:  i,
		})
	}

	if len(streams) == 0 {
		return fmt.Errorf("no valid log streams to read from")
	}

	// Use the logreader utility to collect, sort, and display logs
	// Pass os.Stdout as the writer (the actual output destination)
	dropped := logreader.CollectAndSortWithFormat(
		streams,
		os.Stdout, // output writer
		t.Output,  // format (e.g., "", "json")
		t.Follow,  // follow mode
	)
	warnDroppedLogs(dropped)

	if unread > 0 {
		return fmt.Errorf("the logs of %d node(s) could not be read", unread)
	}
	return nil
}

// warnDroppedLogs says on stderr the output misses the oldest entries of the
// window read, past the most the command keeps to sort them, rather than
// letting it look complete. A read that ends only drops entries: a follow
// writes them.
func warnDroppedLogs(dropped int) {
	if dropped == 0 {
		return
	}
	fmt.Fprintf(os.Stderr, "warning: the %d oldest log entries are not shown, past the last %d the command sorts: narrow --since or --until, or set --lines\n", dropped, logreader.DefaultMaxEntries)
}
