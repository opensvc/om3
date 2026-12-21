package object

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/env"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/util/hostname"
)

var (
	// ErrBeingDeleted is a configuration write refused because a delete
	// or a purge of the object is in progress.
	ErrBeingDeleted = errors.New("the object is being deleted")

	// beingDeletedTimeout bounds the wait for the daemon to say whether
	// an object is being deleted: a daemon not answering holds no write.
	beingDeletedTimeout = 2 * time.Second

	// daemonProcess says the process is the daemon, see SetDaemonProcess.
	daemonProcess atomic.Bool

	// localGlobalExpect returns the global expect of the instance monitor
	// of the object on this node, as the local daemon says it, and false
	// when it does not: a variable for the tests to stub.
	localGlobalExpect = daemonLocalGlobalExpect
)

// SetDaemonProcess says the process is the daemon: its configuration writes
// do not ask the daemon whether the object is being deleted. The writes of
// its api are judged by the api, as they land, and its own are part of what
// it orchestrates.
func SetDaemonProcess() {
	daemonProcess.Store(true)
}

// BeingDeleted returns an ErrBeingDeleted when the local daemon says a
// delete or a purge of the object p is in progress, for a command to refuse
// a write of its configuration: the write would be lost with the object, as
// the delete removes it next, or, landing after the delete, would bring the
// object back, which the write itself refuses then (see
// xconfig.ErrConfigDeleted).
//
// It is a courtesy, said early and in clear, not what keeps a deleted object
// from coming back: a daemon not running, not answering in time, or not
// knowing the object refuses nothing, and neither does a client pointed at
// another cluster by a context.
//
// The commands the daemon runs are not asked: the delete and the purge write
// the configuration themselves, as the unprovision of a purge unsetting what
// it deprovisioned.
func BeingDeleted(p naming.Path) error {
	if daemonProcess.Load() || env.HasDaemonOrigin() || env.Context() != "" {
		return nil
	}
	if p.Kind == naming.KindCcfg {
		// The cluster configuration is not deleted.
		return nil
	}
	expect, ok := localGlobalExpect(p)
	if !ok {
		return nil
	}
	switch expect {
	case instance.MonitorGlobalExpectDeleted, instance.MonitorGlobalExpectPurged:
		return fmt.Errorf("%w: %s is being %s, its configuration is not written", ErrBeingDeleted, p, expect)
	}
	return nil
}

// daemonLocalGlobalExpect asks the local daemon the global expect of the
// instance monitor of the object p on this node.
func daemonLocalGlobalExpect(p naming.Path) (instance.MonitorGlobalExpect, bool) {
	c, err := client.New(client.WithTimeout(beingDeletedTimeout))
	if err != nil {
		return instance.MonitorGlobalExpectInit, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), beingDeletedTimeout)
	defer cancel()
	resp, err := c.GetInstanceWithResponse(ctx, hostname.Hostname(), p.Namespace, p.Kind, p.Name)
	if err != nil || resp.JSON200 == nil || resp.JSON200.Data.Monitor == nil {
		return instance.MonitorGlobalExpectInit, false
	}
	return resp.JSON200.Data.Monitor.GlobalExpect, true
}

// configWriteGuard is run by the configuration before it writes its file:
// it refuses the write of an object being deleted or purged.
//
// Asked only for a configuration loaded from its file, as an object with no
// file has no instance the daemon may be deleting, and not for the writes
// an action makes of what it did, as a provision recording a size: the
// action ran, and its record is no change asked of the configuration.
func (t *core) configWriteGuard() error {
	if t.volatile || t.actionWrites || !t.config.FileExisted() {
		return nil
	}
	return BeingDeleted(t.path)
}
