package commoncmd

import (
	"fmt"
	"os"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/nodeselector"
	"github.com/opensvc/om3/v3/core/objectselector"
	"github.com/opensvc/om3/v3/util/logreader"
)

type (
	// CmdObjectLogs duplicates the omcmd and oxcmd CmdObjectLogs configuration
	// for fetching logs from nodes based on the specified NodeSelector.
	CmdObjectLogs struct {
		OptsGlobal
		OptsLogs
		NodeSelector string
	}
)

// Remote executes the object log retrieval operation for selected nodes and
// paths in an asynchronous manner.
// It leverages the provided selector string to identify target objects and
// nodes for log streaming.
func (t *CmdObjectLogs) Remote(selStr string) error {
	if err := t.Validate(); err != nil {
		return err
	}
	var (
		paths naming.Paths
		nodes []string
		err   error
	)
	c, err := client.New(client.WithTimeout(0))
	if err != nil {
		return err
	}
	if paths, err = objectselector.New(selStr, objectselector.WithClient(c)).MustExpand(); err != nil {
		return err
	}
	if t.NodeSelector != "" {
		nodes, err = nodeselector.New(t.NodeSelector, nodeselector.WithClient(c)).Expand()
		if err != nil {
			return err
		}
	} else {
		nodes, err = NodesFromPaths(c, selStr)
		if err != nil {
			return err
		}
	}

	// Create readers for all nodes
	streams := make([]logreader.NodeStream, 0, len(nodes))
	// unread counts the nodes whose logs could not be read, as one whose
	// journalctl can not apply the --grep asked, or refuses the --since or
	// --until asked: the command fails, after showing the logs of the
	// others.
	unread := 0
	l := paths.StrSlice()
	for i, node := range nodes {
		reader, err := c.NewGetLogs(node).
			SetFilters(&t.Filter).
			SetGrep(t.Grep).
			SetLines(t.LinesParam()).
			SetSince(t.SinceParam()).
			SetUntil(t.UntilParam()).
			SetFollow(&t.Follow).
			SetPaths(&l).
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
