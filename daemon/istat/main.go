// Package istat implements the management of local instance status
package istat

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sys/unix"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/pubsub"
)

type (
	// T is used to publish local instance status updates
	//
	// It publishes following messages for localhost instances:
	//   - msgbus.InstanceStatusDeleted
	//   - msgbus.InstanceStatusUpdated
	T struct {
		localhost string

		// iStatusM is the localhost instances indexed by path
		//
		//   The iStatusM map is updated from:
		//      * local msgbus.InstanceConfigDeleted (delete)
		//      * local msgbus.InstanceStatusPost (set value)
		//      * local msgbus.InstanceFrozenFileUpdated (update value)
		//      * local msgbus.InstanceFrozenFileRemoved (update value)
		//      * local msgbus.InstanceStoppedFileUpdated (update value)
		//      * local msgbus.InstanceStoppedFileRemoved (update value)
		//
		//   The value for localhost is the source of localhost publication of
		//    msgbus.InstanceStatusUpdated.
		iStatusM map[string]instance.Status

		// computedAtM is, by path, the UpdatedAt of the last status
		// posted and kept: when it was computed. The UpdatedAt of the
		// status kept moves on with the flag and run file events, which
		// change it after, so it can not tell an outdated post.
		computedAtM map[string]time.Time

		// eventsM is, by path, when the flag and run file events last
		// changed the status kept: a status posted, computed before one,
		// takes what it changed from the status kept.
		eventsM map[string]*localEvents

		log *plog.Logger

		ctx    context.Context
		cancel context.CancelFunc

		publisher pubsub.Publisher

		sub   *pubsub.Subscription
		subQS pubsub.QueueSizer

		labelLocalhost pubsub.Label
		wg             sync.WaitGroup
	}

	// localEvents are the times of the last flag and run file events of an
	// instance.
	localEvents struct {
		frozen  time.Time
		stopped time.Time
		run     map[string]time.Time
	}
)

func New(subQS pubsub.QueueSizer) *T {
	localhost := hostname.Hostname()
	return &T{
		iStatusM:       make(map[string]instance.Status),
		computedAtM:    make(map[string]time.Time),
		eventsM:        make(map[string]*localEvents),
		localhost:      localhost,
		labelLocalhost: pubsub.Label{"node", localhost},
		subQS:          subQS,
	}
}

func (t *T) Start(ctx context.Context) error {
	t.log = plog.NewDefaultLogger().WithPrefix("daemon: istat: ").Attr("pkg", "daemon/istat")
	t.log.Tracef("starting")
	defer t.log.Tracef("started")
	err := make(chan error)
	t.wg.Add(1)
	go func(errC chan<- error) {
		defer t.wg.Done()
		defer t.log.Infof("stopped")

		t.ctx, t.cancel = context.WithCancel(ctx)
		t.publisher = pubsub.PubFromContext(t.ctx)

		sub := pubsub.SubFromContext(t.ctx, "daemon.istats", t.subQS)
		sub.AddFilter(&msgbus.AuditStart{})
		sub.AddFilter(&msgbus.AuditStop{})
		sub.AddFilter(&msgbus.InstanceConfigDeleted{}, t.labelLocalhost)
		sub.AddFilter(&msgbus.InstanceFrozenFileRemoved{}, t.labelLocalhost)
		sub.AddFilter(&msgbus.InstanceFrozenFileUpdated{}, t.labelLocalhost)
		sub.AddFilter(&msgbus.InstanceStoppedFileRemoved{}, t.labelLocalhost)
		sub.AddFilter(&msgbus.InstanceStoppedFileUpdated{}, t.labelLocalhost)
		sub.AddFilter(&msgbus.RunFileRemoved{}, t.labelLocalhost)
		sub.AddFilter(&msgbus.RunFileUpdated{}, t.labelLocalhost)
		sub.AddFilter(&msgbus.InstanceStatusPost{}, t.labelLocalhost)
		sub.Start()
		t.sub = sub

		defer func() {
			if err := sub.Stop(); err != nil && !errors.Is(err, context.Canceled) {
				t.log.Warnf("subscription stop: %s", err)
			}
		}()
		t.log.Infof("started")
		errC <- nil
		t.worker()
	}(err)

	return <-err
}

func (t *T) Stop() error {
	t.cancel()
	t.wg.Wait()
	return nil
}

func (t *T) worker() {
	for {
		select {
		case <-t.ctx.Done():
			return
		case i := <-t.sub.C:
			switch msg := i.(type) {
			case *msgbus.AuditStart:
				t.log.HandleAuditStart(msg.Q, msg.Subsystems, "istat")
			case *msgbus.AuditStop:
				t.log.HandleAuditStop(msg.Q, msg.Subsystems, "istat")
			case *msgbus.InstanceConfigDeleted:
				t.onInstanceConfigDeleted(msg)
			case *msgbus.InstanceFrozenFileRemoved:
				t.onInstanceFrozenFileRemoved(msg)
			case *msgbus.InstanceFrozenFileUpdated:
				t.onInstanceFrozenFileUpdated(msg)
			case *msgbus.InstanceStoppedFileRemoved:
				t.onInstanceStoppedFileRemoved(msg)
			case *msgbus.InstanceStoppedFileUpdated:
				t.onInstanceStoppedFileUpdated(msg)
			case *msgbus.RunFileRemoved:
				t.onRunFileDeleted(msg)
			case *msgbus.RunFileUpdated:
				t.onRunFileUpdated(msg)
			case *msgbus.InstanceStatusPost:
				t.onInstanceStatusPost(msg)
			}
		}
	}
}

// events returns the times of the last flag and run file events of the
// instance s.
func (t *T) events(s string) *localEvents {
	e, ok := t.eventsM[s]
	if !ok {
		e = &localEvents{run: make(map[string]time.Time)}
		t.eventsM[s] = e
	}
	return e
}

// later returns the later of a and b.
func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// mergeLaterEvents gives v, a status posted, what the flag and run file
// events after its computation changed in prev, the status kept: v was
// computed from the flags and run files read before them. A stopped flag
// removed as the instance came up, then a status computed just before it,
// posted just after, would have said the instance stopped again.
func mergeLaterEvents(v *instance.Status, prev instance.Status, e *localEvents) {
	if e == nil {
		return
	}
	if e.stopped.After(v.UpdatedAt) {
		v.StoppedAt = prev.StoppedAt
	}
	if e.frozen.After(v.UpdatedAt) {
		v.FrozenAt = prev.FrozenAt
		v.FrozenScope = prev.FrozenScope
	}
	for rid, at := range e.run {
		if !at.After(v.UpdatedAt) {
			continue
		}
		v.Running = slices.DeleteFunc(v.Running, func(r resource.RunningInfo) bool { return r.RID == rid })
		for _, r := range prev.Running {
			if r.RID == rid {
				v.Running = append(v.Running, r)
			}
		}
	}
}

func (t *T) onInstanceConfigDeleted(msg *msgbus.InstanceConfigDeleted) {
	s := msg.Path.String()
	delete(t.iStatusM, msg.Path.String())
	delete(t.computedAtM, s)
	delete(t.eventsM, s)
	instance.StatusData.Unset(msg.Path, t.localhost)
	t.publisher.Pub(&msgbus.InstanceStatusDeleted{Path: msg.Path, Node: t.localhost},
		t.labelLocalhost,
		pubsub.Label{"namespace", msg.Path.Namespace},
		pubsub.Label{"path", s},
	)
}

func (t *T) onInstanceFrozenFileRemoved(msg *msgbus.InstanceFrozenFileRemoved) {
	s := msg.Path.String()
	iStatus, ok := t.iStatusM[s]
	if !ok {
		// no instance status to update
		return
	}
	e := t.events(s)
	e.frozen = later(e.frozen, msg.At)
	if iStatus.FrozenAt.IsZero() {
		// no change
		return
	}
	iStatus.FrozenAt = time.Time{}
	iStatus.FrozenScope = ""
	if iStatus.UpdatedAt.Before(msg.At) {
		iStatus.UpdatedAt = msg.At
	}
	t.iStatusM[s] = iStatus
	naming.LogWithPath(t.log, msg.Path).Infof("%s: change frozen to false", s)
	instance.StatusData.Set(msg.Path, t.localhost, iStatus.DeepCopy())
	t.publisher.Pub(&msgbus.InstanceStatusUpdated{Path: msg.Path, Node: t.localhost, Value: *iStatus.DeepCopy()},
		t.labelLocalhost,
		pubsub.Label{"namespace", msg.Path.Namespace},
		pubsub.Label{"path", s},
	)
}

func (t *T) onRunFileUpdated(msg *msgbus.RunFileUpdated) {
	s := msg.Path.String()

	iStatus, ok := t.iStatusM[s]
	if !ok {
		// no instance status to update
		return
	}
	e := t.events(s)
	e.run[msg.RID] = later(e.run[msg.RID], msg.At)
	if msg.At.Before(iStatus.UpdatedAt) {
		// skip event from past
		return
	}
	if iStatus.Running.Has(msg.RID) {
		return
	}
	runningInfo, err := LoadRunningInfo(msg.RID, msg.File)
	if err != nil {
		t.log.Warnf("%s load running info failed: %s", msg.RID, err)
	} else {
		iStatus.Running = append(iStatus.Running, runningInfo)
	}
	iStatus.UpdatedAt = msg.At
	t.iStatusM[s] = iStatus
	instance.StatusData.Set(msg.Path, t.localhost, iStatus.DeepCopy())
	t.publisher.Pub(&msgbus.InstanceStatusUpdated{Path: msg.Path, Node: t.localhost, Value: *iStatus.DeepCopy()},
		t.labelLocalhost,
		pubsub.Label{"namespace", msg.Path.Namespace},
		pubsub.Label{"path", s},
	)
}

func LoadRunningInfo(rid, file string) (data resource.RunningInfo, errs error) {
	data.RID = rid
	if b, err := readRunFile(file); err != nil {
		errs = errors.Join(errs, err)
	} else {
		if sessionID, err := uuid.ParseBytes(bytes.TrimSpace(b)); err != nil {
			errs = errors.Join(errs, err)
		} else {
			data.SessionID = sessionID
		}
	}
	if pid, err := strconv.Atoi(filepath.Base(file)); err != nil {
		errs = errors.Join(errs, err)
	} else {
		data.PID = pid
	}
	return
}

// readRunFile returns the content of a run file, a session id.
//
// The run directory is named after the resource id, and lies in a directory
// the object may share with what its users write: the file is read only when
// it is a regular file, not through a symlink, nor from a fifo whose writer
// never comes, and only as long as a session id is.
func readRunFile(file string) ([]byte, error) {
	f, err := os.OpenFile(file, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	if fi, err := f.Stat(); err != nil {
		return nil, err
	} else if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", file)
	}
	return io.ReadAll(io.LimitReader(f, 64))
}

func (t *T) onRunFileDeleted(msg *msgbus.RunFileRemoved) {
	s := msg.Path.String()

	iStatus, ok := t.iStatusM[s]
	if !ok {
		// no instance status to update
		return
	}
	e := t.events(s)
	e.run[msg.RID] = later(e.run[msg.RID], msg.At)
	if msg.At.Before(iStatus.UpdatedAt) {
		// skip event from past
		return
	}
	if !iStatus.Running.Has(msg.RID) {
		return
	}
	iStatus.Running = slices.DeleteFunc(iStatus.Running, func(data resource.RunningInfo) bool {
		return data.RID == msg.RID
	})
	iStatus.UpdatedAt = msg.At
	t.iStatusM[s] = iStatus
	instance.StatusData.Set(msg.Path, t.localhost, iStatus.DeepCopy())
	t.publisher.Pub(&msgbus.InstanceStatusUpdated{Path: msg.Path, Node: t.localhost, Value: *iStatus.DeepCopy()},
		t.labelLocalhost,
		pubsub.Label{"namespace", msg.Path.Namespace},
		pubsub.Label{"path", s},
	)
}

func (t *T) onInstanceFrozenFileUpdated(msg *msgbus.InstanceFrozenFileUpdated) {
	s := msg.Path.String()

	iStatus, ok := t.iStatusM[s]
	if !ok {
		// no instance status to update
		return
	}
	e := t.events(s)
	e.frozen = later(e.frozen, msg.At)
	if msg.At.Before(iStatus.FrozenAt) {
		// skip event from past
		return
	}

	iStatus.FrozenAt = msg.At
	iStatus.FrozenScope = msg.Scope
	if msg.At.After(iStatus.UpdatedAt) {
		iStatus.UpdatedAt = msg.At
	}
	naming.LogWithPath(t.log, msg.Path).Infof("%s: change frozen to true", s)
	t.iStatusM[s] = iStatus
	instance.StatusData.Set(msg.Path, t.localhost, iStatus.DeepCopy())
	t.publisher.Pub(&msgbus.InstanceStatusUpdated{Path: msg.Path, Node: t.localhost, Value: *iStatus.DeepCopy()},
		t.labelLocalhost,
		pubsub.Label{"namespace", msg.Path.Namespace},
		pubsub.Label{"path", s},
	)
}

func (t *T) onInstanceStatusPost(msg *msgbus.InstanceStatusPost) {
	if instance.ConfigData.GetByPathAndNode(msg.Path, t.localhost) == nil {
		return
	}
	s := msg.Path.String()
	prev := t.iStatusM[s]
	// A status computed before the one kept is outdated, as the status of
	// a scheduled refresh posted after the one of the end of an action, and
	// is ignored: it would revert the status until the next refresh, and
	// fail an orchestration --wait. The time compared is the computation of
	// the one kept, not its UpdatedAt, which the flag and run file events
	// move on: a status computed just before the stopped flag was removed,
	// and posted just after, was ignored, so a configuration changed meanwhile
	// was not seen in the status before the next scheduled refresh, and the
	// orchestrations waiting for it, as a purge, waited as long.
	if computedAt := t.computedAtM[s]; msg.Value.UpdatedAt.Before(computedAt) {
		naming.LogWithPath(t.log, msg.Path).Tracef("%s: ignore outdated %s vs %s", s, msg.Value.UpdatedAt, computedAt)
		return
	}
	value := *msg.Value.DeepCopy()
	t.computedAtM[s] = value.UpdatedAt
	mergeLaterEvents(&value, prev, t.eventsM[s])
	if !value.UpdatedAt.After(prev.UpdatedAt) {
		// newer than the status kept, for the instance monitor and the
		// peers to take it
		value.UpdatedAt = prev.UpdatedAt.Add(time.Nanosecond)
	}
	t.logResourceStatusChanges(msg.Path, prev.Resources, value.Resources)
	if prev.Avail != value.Avail {
		naming.LogWithPath(t.log, msg.Path).Infof("%s: change avail %s -> %s", s, prev.Avail, value.Avail)
	}
	if prev.Overall != value.Overall {
		naming.LogWithPath(t.log, msg.Path).Infof("%s: change overall %s -> %s", s, prev.Overall, value.Overall)
	}
	if prev.Provisioned != value.Provisioned {
		naming.LogWithPath(t.log, msg.Path).Infof("%s: change provisioned %s -> %s", s, prev.Provisioned, &value.Provisioned)
	}
	if prev.IsFrozen() != value.IsFrozen() {
		naming.LogWithPath(t.log, msg.Path).Infof("%s: change frozen to %v", s, value.IsFrozen())
	}
	// A copy is kept: the slices of the status kept are changed in place, as
	// Running by a run file removed, and the value published is not.
	t.iStatusM[s] = *value.DeepCopy()
	instance.StatusData.Set(msg.Path, msg.Node, value.DeepCopy())
	t.publisher.Pub(&msgbus.InstanceStatusUpdated{Path: msg.Path, Node: msg.Node, Value: value},
		t.labelLocalhost,
		pubsub.Label{"namespace", msg.Path.Namespace},
		pubsub.Label{"path", s})
}

// logResourceStatusChanges logs the resources whose status changes from prev
// to next. A resource missing from either side has the undef status.
func (t *T) logResourceStatusChanges(p naming.Path, prev, next instance.ResourceStatuses) {
	rids := make([]string, 0, len(next))
	for rid := range next {
		rids = append(rids, rid)
	}
	for rid := range prev {
		if _, ok := next[rid]; !ok {
			rids = append(rids, rid)
		}
	}
	slices.Sort(rids)
	s := p.String()
	for _, rid := range rids {
		prevStatus, nextStatus := prev[rid].Status, next[rid].Status
		if prevStatus != nextStatus {
			naming.LogWithPath(t.log, p).Attr("rid", rid).Infof("%s: change resource %s status %s -> %s", s, rid, prevStatus, nextStatus)
		}
	}
}

func (t *T) onInstanceStoppedFileUpdated(msg *msgbus.InstanceStoppedFileUpdated) {
	s := msg.Path.String()

	iStatus, ok := t.iStatusM[s]
	if !ok {
		// no instance status to update
		return
	}
	e := t.events(s)
	e.stopped = later(e.stopped, msg.At)
	if msg.At.Before(iStatus.StoppedAt) {
		// skip event from past
		return
	}

	iStatus.StoppedAt = msg.At
	if msg.At.After(iStatus.UpdatedAt) {
		iStatus.UpdatedAt = msg.At
	}
	naming.LogWithPath(t.log, msg.Path).Infof("%s: change stopped to true", s)
	t.iStatusM[s] = iStatus
	instance.StatusData.Set(msg.Path, t.localhost, iStatus.DeepCopy())
	t.publisher.Pub(&msgbus.InstanceStatusUpdated{Path: msg.Path, Node: t.localhost, Value: *iStatus.DeepCopy()},
		t.labelLocalhost,
		pubsub.Label{"namespace", msg.Path.Namespace},
		pubsub.Label{"path", s},
	)
}

func (t *T) onInstanceStoppedFileRemoved(msg *msgbus.InstanceStoppedFileRemoved) {
	s := msg.Path.String()
	iStatus, ok := t.iStatusM[s]
	if !ok {
		// no instance status to update
		return
	}
	e := t.events(s)
	e.stopped = later(e.stopped, msg.At)
	if iStatus.StoppedAt.IsZero() {
		// no change
		return
	}
	iStatus.StoppedAt = time.Time{}
	if iStatus.UpdatedAt.Before(msg.At) {
		iStatus.UpdatedAt = msg.At
	}
	t.iStatusM[s] = iStatus
	naming.LogWithPath(t.log, msg.Path).Infof("%s: change stopped to false", s)
	instance.StatusData.Set(msg.Path, t.localhost, iStatus.DeepCopy())
	t.publisher.Pub(&msgbus.InstanceStatusUpdated{Path: msg.Path, Node: t.localhost, Value: *iStatus.DeepCopy()},
		t.labelLocalhost,
		pubsub.Label{"namespace", msg.Path.Namespace},
		pubsub.Label{"path", s},
	)
}
