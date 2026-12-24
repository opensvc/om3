package object

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/status"
)

// statusDeadline handles a status evaluation that reaches its deadline
// before all the resources are read: status_timeout, the
// post_action_status_timeout of the evaluation that closes an action, the
// action timeout on the failure paths before the resources pass, or a
// deadline of the caller.
//
// Without it, a resource whose status command is killed at the deadline can
// report down: the daemon then restarts the resource, or starts the object
// on another node while it still runs on this one. The evaluation also
// stops with an error at the first resource it has not read yet, and no
// status is written.
//
// With it, the evaluation goes on to the end, and the status is written:
//   - A resource whose status read ended before the deadline keeps the
//     status read.
//   - A resource not read yet at the deadline is undef, with an error that
//     names the cause of the deadline. A resource whose status read ended
//     after the deadline is undef too: its commands were killed, and the
//     status read is not trusted. Both keep the fields that their
//     configuration gives, and the provisioned state of their flag file.
//   - The instance avail and overall status are warn. The warn status
//     shows that the status is not read, and the daemon orchestrations do
//     not act on it: the daemon does not restart a resource whose status
//     is undef, and does not start on another node a failover object whose
//     status is warn.
//
// An evaluation of all the resources does not use the status of the last
// evaluation: it can be the one of before an action, or of before a
// reboot. The evaluation of the monitored resources keeps the last status
// of a resource not monitored, and does not read it again, even when it is
// undef because of a deadline: the instance then stays warn, until an
// evaluation of all the resources reads the resource again. See
// keptNotRead.
//
// When the context is canceled before its deadline, the evaluation returns
// the error and writes no status.
type statusDeadline struct {
	t   *actor
	ctx context.Context

	// reached is set once a status is not read because of the deadline.
	reached atomic.Bool

	// notReadKept is set once the evaluation keeps the status of a
	// resource that an earlier evaluation did not read before its
	// deadline. See keptNotRead.
	notReadKept atomic.Bool
}

func newStatusDeadline(t *actor, ctx context.Context) *statusDeadline {
	return &statusDeadline{t: t, ctx: ctx}
}

// done says the context of the evaluation ended.
func (d *statusDeadline) done() bool {
	return d.ctx.Err() != nil
}

// cause returns the cause of the end of the context of the evaluation. It
// names the keyword when the deadline is one that a timeout keyword sets:
// see keywordTimeoutError.
func (d *statusDeadline) cause() error {
	return context.Cause(d.ctx)
}

// notReadPrefix starts the error that unknown adds to the log of a
// resource whose status is not read before the deadline.
const notReadPrefix = "status not read before the deadline: "

// unknown returns the status of the resource r when its status is not read
// before the deadline: undef, with an error that names the cause.
func (d *statusDeadline) unknown(r resource.Driver) resource.Status {
	d.reached.Store(true)
	return resource.UndefStatus(d.ctx, r, notReadPrefix+d.cause().Error())
}

// isNotRead says whether the resource status rs is the one that unknown
// returned: undef, with the error that says the status is not read before
// the deadline.
func isNotRead(rs resource.Status) bool {
	if rs.Status != status.Undef {
		return false
	}
	return slices.ContainsFunc(rs.Log, func(entry resource.StatusLogEntry) bool {
		return entry.Level == resource.ErrorLevel && strings.HasPrefix(entry.Message, notReadPrefix)
	})
}

// keptNotRead records that the evaluation of the monitored resources keeps
// the status of a resource not monitored that an earlier evaluation did not
// read before its deadline.
//
// The evaluation of the monitored resources does not read such a resource
// again: its status command can still block, and each evaluation of the
// monitored resources, run every minute, would then wait until its own
// deadline. The monitored resources read after it would stay undef, and
// the daemon would not restart them. The status kept is undef, and an
// undef resource adds nothing to the avail status of the instance: so the
// instance is set warn, as after the evaluation that did not read it.
func (d *statusDeadline) keptNotRead() {
	d.notReadKept.Store(true)
}

// encapNotReadPrefix starts the error that encapUnknown adds to the log of
// a container.
const encapNotReadPrefix = "encapsulated instance status not read: "

// encapUnknown records in the log of a container that the status of its
// encapsulated instance is not read before the deadline. The log holds no
// such error from a past evaluation: the evaluation of the monitored
// resources removes it with withoutEncapNotRead from the status of a
// container that it keeps, and a status read again starts from the log of
// the driver. The log then does not grow at each evaluation.
func (d *statusDeadline) encapUnknown(rs *resource.Status) {
	d.reached.Store(true)
	rs.Log = append(slices.Clone(rs.Log), resource.StatusLogEntry{
		Level:   resource.ErrorLevel,
		Message: encapNotReadPrefix + d.cause().Error(),
	})
}

// withoutEncapNotRead returns the log entries of a container status
// without the errors that encapUnknown added. The evaluation of the
// monitored resources calls it on the status of a container that it keeps
// from the last evaluation: an error of a past deadline would otherwise
// stay in the log, and keep the instance warn, after a read of the
// encapsulated instance that succeeds.
func withoutEncapNotRead(entries []resource.StatusLogEntry) []resource.StatusLogEntry {
	return slices.DeleteFunc(slices.Clone(entries), func(entry resource.StatusLogEntry) bool {
		return entry.Level == resource.ErrorLevel && strings.HasPrefix(entry.Message, encapNotReadPrefix)
	})
}

// canceled returns the error of a context canceled before its deadline.
func (d *statusDeadline) canceled() error {
	if err := d.ctx.Err(); errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

// apply sets the avail and overall status of the instance to warn when a
// status is not read because of the deadline, or when the evaluation keeps
// the status of a resource that an earlier evaluation did not read before
// its deadline. It returns the cause of the deadline when this evaluation
// reached it, and nil otherwise: a status kept does not cut this
// evaluation.
func (d *statusDeadline) apply(data *instance.Status) error {
	if !d.reached.Load() {
		if d.notReadKept.Load() {
			data.Avail = status.Warn
			data.Overall = status.Warn
			d.t.log.Warnf("the instance status is warn: a status not read before the deadline of an earlier evaluation is kept")
		}
		return nil
	}
	cause := d.cause()
	data.Avail = status.Warn
	data.Overall = status.Warn
	d.t.log.Warnf("the instance status is warn: a status is not read before the deadline: %s", cause)
	return cause
}
