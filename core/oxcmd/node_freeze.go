package oxcmd

import (
	"github.com/opensvc/om3/v3/core/commoncmd"
)

type CmdNodeFreeze struct {
	OptsGlobal
	commoncmd.OptsAsync
	NodeSelector string
}

func (t *CmdNodeFreeze) Run() error {
	return commoncmd.NodeFreeze(t.OptsGlobal.OptsGlobal, t.OptsAsync, t.NodeSelector)
}
