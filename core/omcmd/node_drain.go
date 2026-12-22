package omcmd

import (
	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/util/hostname"
)

type CmdNodeDrain struct {
	OptsGlobal
	commoncmd.OptsAsync
	NodeSelector string
}

func (t *CmdNodeDrain) Run() error {
	if t.NodeSelector == "" {
		t.NodeSelector = hostname.Hostname()
	}
	return commoncmd.NodeDrain(t.OptsGlobal.OptsGlobal, t.OptsAsync, t.NodeSelector)
}
