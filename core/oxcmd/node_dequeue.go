package oxcmd

import "github.com/opensvc/om3/v3/core/commoncmd"

type CmdNodeDequeue struct {
	commoncmd.OptsNodeGlobal
	commoncmd.OptsAsync
}

func (t *CmdNodeDequeue) Run() error {
	return commoncmd.NodeDequeue(commoncmd.OptsGlobal{
		Color:  t.Color,
		Output: t.Output,
		Sort:   t.Sort,
	}, t.OptsAsync, t.NodeSelector)
}
