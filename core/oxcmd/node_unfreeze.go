package oxcmd

import (
	"github.com/opensvc/om3/v3/core/commoncmd"
)

type CmdNodeUnfreeze struct {
	OptsGlobal
	commoncmd.OptsAsync
	NodeSelector string
}

func (t *CmdNodeUnfreeze) Run() error {
	return commoncmd.NodeUnfreeze(t.OptsGlobal.OptsGlobal, t.OptsAsync, t.NodeSelector)
}
