package omcmd

import (
	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/core/object"
)

type CmdNodeFreeze struct {
	OptsGlobal
	commoncmd.OptsAsync
	NodeSelector string
}

func (t *CmdNodeFreeze) Run() error {
	if t.NodeSelector == "" {
		return t.doLocal()
	}
	return commoncmd.NodeFreeze(t.OptsGlobal.OptsGlobal, t.OptsAsync, t.NodeSelector)
}

// doLocal acts on this node directly, with or without the daemon. The
// action is done when it returns: there is no session to wait for nor to
// follow the logs of, so a wait and a follow change nothing. A watch runs
// the monitor after the action, when it is done.
func (t *CmdNodeFreeze) doLocal() error {
	n, err := object.NewNode()
	if err != nil {
		return err
	}
	return watchLocalNodeAction(n.Freeze(), t.Watch, t.ObjectSelector, t.Output, t.Color)
}
