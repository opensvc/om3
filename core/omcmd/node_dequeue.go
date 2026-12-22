package omcmd

import (
	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/core/object"
)

type CmdNodeDequeue struct {
	commoncmd.OptsNodeGlobal
	commoncmd.OptsAsync
}

// Run dequeues on this node directly when no node is selected. The actions
// are then done when it returns: a wait and a follow change nothing. A watch
// runs the monitor after them, on all the objects: the actions the collector
// queued name their own.
func (t *CmdNodeDequeue) Run() error {
	if t.NodeSelector == "" {
		n, err := object.NewNode()
		if err != nil {
			return err
		}
		return watchLocalNodeAction(n.Dequeue(), t.Watch, "", t.Output, t.Color)
	}
	return commoncmd.NodeDequeue(commoncmd.OptsGlobal{
		Color:  t.Color,
		Output: t.Output,
		Sort:   t.Sort,
	}, t.OptsAsync, t.NodeSelector)
}
