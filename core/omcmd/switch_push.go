package omcmd

import (
	"context"
	"fmt"

	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/output"
	"github.com/opensvc/om3/v3/core/rawconfig"
)

type (
	CmdSwitchPush struct {
		OptsGlobal
	}
)

// Run inventories the SAN switches the selector selects and pushes their
// configuration to the collector, every switch when none is.
func (t *CmdSwitchPush) Run() error {
	n, err := object.NewNode()
	if err != nil {
		return err
	}
	items, err := commoncmd.SelectOfKind(n.ListSwitches(), naming.KindSwitch, SwitchItemPath, t.ObjectSelector)
	if err != nil {
		return err
	}
	if len(items) == 0 {
		if t.ObjectSelector != "" {
			return fmt.Errorf("no switch selected by %q", t.ObjectSelector)
		}
		// No switch to push.
		return renderSwitchPushes(make([]object.SwitchPush, 0), nil, t.OptsGlobal)
	}
	l, err := n.PushSwitchItems(context.Background(), items)
	return renderSwitchPushes(l, err, t.OptsGlobal)
}

// renderSwitchPushes prints what came of pushing each switch, a row per
// switch: pushed or failed, the switch commands whose output was pushed,
// and why it failed, a SwitchPushList in the machine formats. A push failing
// is said in its row, the error returned counting them, for the exit code.
func renderSwitchPushes(l []object.SwitchPush, err error, opts OptsGlobal) error {
	if l == nil {
		return err
	}
	if len(l) == 0 && commoncmd.IsTabularOutput(opts.Output) {
		// Nothing to push: nothing to say in a table, an empty list in
		// the machine formats.
		return err
	}
	if rerr := (output.Renderer{
		DefaultOutput: "tab=SWITCH:name,TYPE:type,RESULT:result,COMMANDS:commands,MESSAGE:message",
		Output:        opts.Output,
		Sort:          opts.Sort,
		Color:         opts.Color,
		Data:          commoncmd.ListingData(opts.Output, commoncmd.NewList("SwitchPushList", l), func() any { return l }),
		Colorize:      rawconfig.Colorize,
	}.Print()); rerr != nil {
		return rerr
	}
	failed := 0
	for _, push := range l {
		if push.Result == object.SwitchPushFailed {
			failed++
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d switches not pushed", failed, len(l))
	}
	return err
}
