package omcmd

import (
	"context"

	"github.com/opensvc/om3/v3/core/object"
)

type (
	CmdNodePushSwitches struct {
		OptsGlobal
		Local                       bool
		Switch                      string
		IgnoreNoCollectorConfigured bool
	}
)

// Run pushes the switches and renders a row per switch, the ones that failed
// included: a switch out of reach does not hide the ones that were pushed.
func (t *CmdNodePushSwitches) Run() error {
	n, err := object.NewNode()
	if err != nil {
		return err
	}
	l, err := n.PushSwitches(context.Background(), t.Switch)
	err = renderSwitchPushes(l, err, t.OptsGlobal)
	if err != nil && t.IgnoreNoCollectorConfigured && isNoCollectorError(err) {
		return nil
	}
	return err
}
