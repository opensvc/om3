package omcmd

import (
	"github.com/opensvc/om3/v3/core/actionrouter"
)

// watchLocalNodeAction runs the monitor after a node action done on this
// node directly, when a watch is asked, on the objects selected.
//
// An action that failed is not watched: it changed nothing to watch, and
// its error would show only once the monitor is interrupted, which ends the
// command before it says it.
func watchLocalNodeAction(err error, watch bool, objectSelector, output, color string) error {
	if err != nil || !watch {
		return err
	}
	return actionrouter.Watch(actionrouter.T{
		ObjectSelector: objectSelector,
		Output:         output,
		Color:          color,
	})
}
