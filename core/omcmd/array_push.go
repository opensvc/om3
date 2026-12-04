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
	CmdArrayPush struct {
		OptsGlobal
	}
)

// Run pushes the configuration of the arrays the selector selects to the
// collector, every array when none is: an array whose driver reports
// nothing is said to have nothing to push, and fails nothing.
func (t *CmdArrayPush) Run() error {
	n, err := object.NewNode()
	if err != nil {
		return err
	}
	items, err := commoncmd.SelectOfKind(n.ListAllArrays(), naming.KindArray, ArrayItemPath, t.ObjectSelector)
	if err != nil {
		return err
	}
	if len(items) == 0 {
		if t.ObjectSelector != "" {
			return fmt.Errorf("no array selected by %q", t.ObjectSelector)
		}
		// No array to push.
		return renderArrayPushes(make([]object.ArrayPush, 0), nil, t.OptsGlobal)
	}
	l, err := n.PushArrayItems(context.Background(), items)
	// Named as the listing names them: an array object of a namespace by
	// its path, the system one of the same name by its name.
	for i := range l {
		if i < len(items) && items[i].Path != "" {
			l[i].Name = commoncmd.KindRef(items[i].Path)
		}
	}
	return renderArrayPushes(l, err, t.OptsGlobal)
}

// renderArrayPushes prints what came of pushing each array, a row per array:
// pushed, skipped or failed, the sections of its configuration pushed, and
// why it was skipped or failed, an ArrayPushList in the machine formats. A
// push failing is said in its row, the error returned counting them, for
// the exit code.
func renderArrayPushes(l []object.ArrayPush, err error, opts OptsGlobal) error {
	if l == nil {
		// Nothing pushed nor tried, as with no collector configured.
		return err
	}
	if len(l) == 0 && commoncmd.IsTabularOutput(opts.Output) {
		// Nothing to push: nothing to say in a table, an empty list in
		// the machine formats.
		return err
	}
	if rerr := (output.Renderer{
		DefaultOutput: "tab=ARRAY:name,TYPE:type,RESULT:result,SECTIONS:sections,MESSAGE:message",
		Output:        opts.Output,
		Sort:          opts.Sort,
		Color:         opts.Color,
		Data:          commoncmd.ListingData(opts.Output, commoncmd.NewList("ArrayPushList", l), func() any { return l }),
		Colorize:      rawconfig.Colorize,
	}.Print()); rerr != nil {
		return rerr
	}
	failed := 0
	for _, push := range l {
		if push.Result == object.ArrayPushFailed {
			failed++
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d arrays not pushed", failed, len(l))
	}
	return err
}
