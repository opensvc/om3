package oxcmd

import (
	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/util/render"
)

type (
	CmdNodeLogs struct {
		OptsGlobal
		commoncmd.OptsLogs
		NodeSelector string
	}
)

func (t *CmdNodeLogs) Run() error {
	render.SetColor(t.Color)
	if t.NodeSelector == "" {
		t.NodeSelector = "*"
	}
	return t.asCommonCmd().Remote()
}

func (t *CmdNodeLogs) asCommonCmd() *commoncmd.CmdNodeLogs {
	return &commoncmd.CmdNodeLogs{
		OptsGlobal: commoncmd.OptsGlobal{
			Color:          t.Color,
			Output:         t.Output,
			ObjectSelector: t.ObjectSelector,
		},
		// Whole, an option added later not to be lost on the way.
		OptsLogs:     t.OptsLogs,
		NodeSelector: t.NodeSelector,
	}
}
