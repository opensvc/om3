package omcmd

import (
	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/util/hostname"
)

type CmdNodeClear struct {
	OptsGlobal
	Local        bool
	NodeSelector string
}

// Run asks this node when no other is selected: its daemon holds the
// monitor state, so it is asked there too.
func (t *CmdNodeClear) Run() error {
	if t.NodeSelector == "" {
		t.NodeSelector = hostname.Hostname()
	}
	return commoncmd.NodeClear(t.OptsGlobal.OptsGlobal, t.NodeSelector)
}
