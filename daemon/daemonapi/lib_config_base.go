package daemonapi

import (
	"errors"
	"fmt"
	"sort"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/xconfig"
)

// ErrConfigChanged is a configuration write refused because the file changed
// after the write was checked against it.
var ErrConfigChanged = xconfig.ErrConfigChanged

// configBase is the configuration file a write was checked against.
//
// A write is checked, by the rbac policy, the validation and the claims,
// against the configuration read before it, and lands as a whole file. A
// file changed in between, as another user may change it, is replaced by
// the one checked against the older file: a keyword the other write changed
// is put back to the value it had, without the grant that change needs being
// asked of anyone. A cap holds its write until its orchestration is queued,
// which makes the window wide enough to hit. So the write lands only if the
// file is still the one it was checked against, and is refused otherwise,
// for the caller to ask again against the file as it now is.
//
// It is read before anything the checks read, so a file changed while they
// read it is one changed since the base, and is refused too. The comparison
// and the write are made by xconfig, under the lock of the file every writer
// takes.
type configBase struct {
	p    naming.Path
	base xconfig.Base
}

func readConfigBase(p naming.Path) (configBase, error) {
	base, err := xconfig.ReadBase(p.ConfigFile())
	if err != nil {
		return configBase{}, err
	}
	// Judged as the write lands, under the lock of the file the delete
	// takes to remove it: a write landing before the global expect is
	// known here lands before the delete of this node, which removes
	// it, and one landing after is refused.
	base = base.Landing(func() (func(bool), error) {
		return nil, objectBeingDeleted(p)
	})
	return configBase{p: p, base: base}, nil
}

// ErrBeingDeleted is a configuration write refused because a delete or a
// purge of the object is in progress: the write would be lost with the
// object, or bring it back once deleted.
var ErrBeingDeleted = errors.New("the object is being deleted")

// beingDeletedError is the refusal of a write of the configuration of an
// object being deleted or purged. It is an ErrConfigChanged too, for the
// write to be answered as the others refused as they land, a conflict.
type beingDeletedError struct {
	p      naming.Path
	node   string
	expect instance.MonitorGlobalExpect
}

func (e *beingDeletedError) Error() string {
	return fmt.Sprintf("%s is being %s (orchestration seen on node %s): its configuration is not written", e.p, e.expect, e.node)
}

func (e *beingDeletedError) Is(target error) bool {
	return target == ErrBeingDeleted || target == ErrConfigChanged
}

// objectBeingDeleted returns the refusal of a write of the configuration of
// the object p when the instance monitor of a node carries the global
// expect of a delete or a purge: the orchestration is in progress, on a peer
// first when this node has not taken it on yet.
func objectBeingDeleted(p naming.Path) error {
	monitors := instance.MonitorData.GetByPath(p)
	nodes := make([]string, 0, len(monitors))
	for node := range monitors {
		nodes = append(nodes, node)
	}
	sort.Strings(nodes)
	for _, node := range nodes {
		mon := monitors[node]
		if mon == nil {
			continue
		}
		switch mon.GlobalExpect {
		case instance.MonitorGlobalExpectDeleted, instance.MonitorGlobalExpectPurged:
			return &beingDeletedError{p: p, node: node, expect: mon.GlobalExpect}
		}
	}
	return nil
}

// exists says whether the configuration file existed when the base was
// read.
func (t configBase) exists() bool {
	return t.base.Exists()
}

// landing returns the base with fn run as the write lands, under the lock
// of the file, as xconfig.Base.Landing says.
func (t configBase) landing(fn func() (done func(landed bool), err error)) configBase {
	t.base = t.base.Landing(fn)
	return t
}

// commit runs the write of cfg, landing only over the base.
func (t configBase) commit(cfg *xconfig.T, write func() error) error {
	cfg.SetBase(t.base)
	return t.explain(write())
}

// explain says of a write refused with ErrConfigChanged what the caller is
// to do. Any other error is returned as it is.
func (t configBase) explain(err error) error {
	if errors.Is(err, ErrBeingDeleted) {
		// Asked again, it is refused again: said as it is.
		return err
	}
	if errors.Is(err, ErrConfigChanged) {
		return fmt.Errorf("%w: the configuration of %s was written by someone else meanwhile, ask again", ErrConfigChanged, t.p)
	}
	return err
}
