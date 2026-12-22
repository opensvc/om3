package priority

import (
	"fmt"
)

// T is the scheduling priority of an object instance on a its node.
type T int

// Default is the default priority
const Default = 50

// IsUnlimited says the actions of the instance run at once, whatever the
// number of the ones running: the priority is below 0, the top of the ones
// ordering the actions waiting for a slot of node.max_parallel.
//
// An order alone can not have an object started before the ones waiting for
// it: they hold their slots while they wait, as the starts waiting for their
// dns record while the nameserver object is queued behind them.
func (t T) IsUnlimited() bool {
	return t < 0
}

// StatusString returns a short string representation of the priority
// to embed in printed status.
func (t T) StatusString() string {
	if t != Default {
		return fmt.Sprintf("p%d", t)
	}
	return ""
}

// New allocates and set to default a priority.
func New() *T {
	var t T
	t = 50
	return &t
}
