package omcmd

import (
	"context"

	"github.com/opensvc/om3/v3/core/object"
)

type (
	CmdNodePushArrays struct {
		OptsGlobal
		Local                       bool
		NodeSelector                string
		Array                       string
		IgnoreNoCollectorConfigured bool
	}
)

func (t *CmdNodePushArrays) Run() error {
	n, err := object.NewNode()
	if err != nil {
		return err
	}
	l, err := n.PushArrays(context.Background(), t.Array)
	err = renderArrayPushes(l, err, t.OptsGlobal)
	if err != nil && t.IgnoreNoCollectorConfigured && isNoCollectorError(err) {
		return nil
	}
	return err
}
