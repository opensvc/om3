package oxcmd

import (
	"github.com/opensvc/om3/v3/core/commoncmd"
)

type CmdNodeClear struct {
	OptsGlobal
	NodeSelector string
}

func (t *CmdNodeClear) Run() error {
	return commoncmd.NodeClear(t.OptsGlobal.OptsGlobal, t.NodeSelector)
}
