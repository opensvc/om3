package oxcmd

import (
	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/util/render"
)

type (
	CmdObjectLogs struct {
		OptsGlobal
		commoncmd.OptsLogs
		NodeSelector string
	}
)

func (t *CmdObjectLogs) Run(kind string) error {
	render.SetColor(t.Color)
	mergedSelector := commoncmd.MergeSelector("", t.ObjectSelector, kind, "**")
	return t.asCommonCmd().Remote(mergedSelector)
}

func (t *CmdObjectLogs) asCommonCmd() *commoncmd.CmdObjectLogs {
	return &commoncmd.CmdObjectLogs{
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
