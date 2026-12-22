package runner

import (
	"context"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/priority"
	"github.com/opensvc/om3/v3/daemon/daemonsubsystem"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/prioqueue"
	"github.com/opensvc/om3/v3/util/pubsub"
)

type (
	Item struct {
		f        func() error
		priority priority.T
		errC     chan error

		// label names the action in the logs, as "svc1: start".
		label string

		// queuedAt is when the item was queued behind the max running
		// actions, zero when a slot was free.
		queuedAt time.Time

		// seq is the arrival rank of the item, which orders the items of
		// equal priority: the heap of the queue keeps no arrival order
		// between them, and ran the last queued first.
		seq uint64
	}

	T struct {
		// running is the number of the actions holding a slot. The
		// actions of a negative priority hold none.
		running atomic.Int32

		// maxRunning is the number of the actions running at once, set
		// by SetMaxRunning from any goroutine, and by the loop from the
		// node config.
		maxRunning atomic.Int32

		interval  time.Duration
		stage     chan Item
		queue     *prioqueue.Queue
		wg        sync.WaitGroup
		ctx       context.Context
		cancel    context.CancelFunc
		publisher pubsub.Publisher
		subQS     pubsub.QueueSizer
		log       *plog.Logger
		status    daemonsubsystem.RunnerImon

		// seq is the arrival rank of the last item queued, set in the
		// loop only.
		seq uint64
	}
)

// Before orders the items by priority, the more urgent first, then by
// arrival order: an action queued first runs first, as a preflight a
// provision of the same priority queued after it must not overtake.
func (t Item) Before(other prioqueue.Interface) bool {
	o := other.(Item)
	if t.priority != o.priority {
		return t.priority < o.priority
	}
	return t.seq < o.seq
}

var (
	def *T
)

func (t *T) startSubscriptions() *pubsub.Subscription {
	sub := pubsub.SubFromContext(t.ctx, "daemon.runner", t.subQS)
	labelLocalhost := pubsub.Label{"node", hostname.Hostname()}
	sub.AddFilter(&msgbus.AuditStart{})
	sub.AddFilter(&msgbus.AuditStop{})
	sub.AddFilter(&msgbus.NodeConfigUpdated{}, labelLocalhost)
	sub.Start()
	return sub
}

// start runs the item in a goroutine, and returns once it does. ended, when
// not nil, is called at its end.
func (t *T) start(item Item, ended func()) {
	started := make(chan struct{})
	go func() {
		close(started)
		err := item.f()
		if item.errC != nil {
			item.errC <- err
		}
		if ended != nil {
			ended()
		}
	}()
	<-started
}

// startUnlimited runs the item of a negative priority at once, out of the
// queue and of the max running count: the actions holding the slots may be
// waiting for what it starts.
func (t *T) startUnlimited(item Item) {
	if running, limit := t.running.Load(), t.maxRunning.Load(); running >= limit {
		t.log.Infof("%s: runs above the max running actions, its priority %d being negative (%d running, max %d)",
			item.label, item.priority, running, limit)
	}
	t.start(item, nil)
}

// TODO: expose queue len via prometheus
func (t *T) run() {
	for {
		running := t.running.Load()
		if running >= t.maxRunning.Load() {
			//t.log.Tracef("priority run queue full: %d running %d waiting", running, t.queue.Len())
			return
		}
		i := t.queue.Pop()
		if i == nil {
			//t.log.Tracef("priority run queue empty")
			return
		}
		item := i.(Item)
		t.running.Add(1)
		if !item.queuedAt.IsZero() {
			t.log.Infof("%s: runs after waiting %s (%d running, %d waiting)",
				item.label, time.Since(item.queuedAt).Round(time.Millisecond), running+1, t.queue.Len())
		}
		t.start(item, func() { t.running.Add(-1) })
	}
}

func (t *T) do(ctx context.Context) {
	ticker := time.NewTicker(t.interval)

	t.publisher = pubsub.PubFromContext(ctx)
	sub := t.startSubscriptions()
	t.log.Infof("started")
	defer func() {
		sub.Stop()
		ticker.Stop()
		t.ctx = nil
		t.cancel = nil
		t.wg.Done()
		t.log.Infof("stopped")
	}()

	if nodeConfig := node.ConfigData.GetByNode(hostname.Hostname()); nodeConfig != nil {
		if nodeConfig.MaxParallel > 0 {
			t.maxRunning.Store(clampMaxRunning(nodeConfig.MaxParallel))
			t.status.MaxRunning = nodeConfig.MaxParallel
		} else {
			t.log.Warnf("ignore node config with MaxParallel value 0")
		}
	}

	t.publishUpdate()
	t.log.Infof("started with interval %s, max running: %d", t.interval, t.maxRunning.Load())

	for {
		select {
		case ev := <-sub.C:
			switch c := ev.(type) {
			case *msgbus.AuditStart:
				t.log.HandleAuditStart(c.Q, c.Subsystems, "runner")
			case *msgbus.AuditStop:
				t.log.HandleAuditStop(c.Q, c.Subsystems, "runner")
			case *msgbus.NodeConfigUpdated:
				if n := c.Value.MaxParallel; n > 0 {
					t.maxRunning.Store(clampMaxRunning(n))

					if t.status.MaxRunning != n {
						t.log.Infof("max running changed %d -> %d", t.status.MaxRunning, n)
						t.status.MaxRunning = n
						t.publishUpdate()
					}
				} else {
					t.log.Warnf("on NodeConfigUpdated ignore MaxParallel value 0")
				}
			}
		case item := <-t.stage:
			if item.priority.IsUnlimited() {
				t.startUnlimited(item)
				continue
			}
			// serialize pushes, in arrival order
			t.seq++
			item.seq = t.seq
			if running := t.running.Load(); int(running)+t.queue.Len() >= int(t.maxRunning.Load()) {
				// The max running actions are reached, counting the ones
				// queued for the free slots: the item waits for one of them
				// to end, which is max_parallel at work.
				item.queuedAt = time.Now()
				t.log.Infof("%s: queued behind %d running (max %d), %d waiting",
					item.label, running, t.maxRunning.Load(), t.queue.Len()+1)
			}
			t.queue.Push(item)
		case <-ticker.C:
			t.run()
		case <-ctx.Done():
			// clean up ?
			return
		}
	}
}

func SetDefault(t *T) {
	if def != nil {
		panic("a default runner is already installed")
	}
	def = t
}

func NewDefault(subQS pubsub.QueueSizer) *T {
	if def != nil {
		return def
	}
	def = New(subQS)
	return def
}

func New(subQS pubsub.QueueSizer) *T {
	t := &T{
		interval: 200 * time.Millisecond,

		stage: make(chan Item),
		queue: prioqueue.New(),
		subQS: subQS,
		log:   plog.NewDefaultLogger().Attr("pkg", "runner_imon").WithPrefix("daemon: runner_imon: "),

		status: daemonsubsystem.RunnerImon{
			Status: daemonsubsystem.Status{CreatedAt: time.Now(), ID: "runner_imon"},
		},
	}
	t.maxRunning.Store(5)
	return t
}

func (t *T) Stop() error {
	t.cancel()
	t.wg.Wait()
	return nil
}

func (t *T) Start(ctx context.Context) error {
	if t.ctx != nil {
		return nil
	}
	t.ctx, t.cancel = context.WithCancel(ctx)
	t.wg.Add(1)
	t.status.State = "running"
	go t.do(t.ctx)
	return nil
}

// Enqueue queues f, the action label names in the logs, to run when one of
// the max running slots is free, by priority, then by arrival order. With a
// negative priority, f runs at once and takes no slot.
func (t *T) Enqueue(p priority.T, label string, errC chan error, f func() error) {
	item := Item{
		f:        f,
		priority: p,
		errC:     errC,
		label:    label,
	}
	t.stage <- item
}

// Run runs f, the action label names in the logs, when one of the max
// running slots is free, by priority, then by arrival order, and returns its
// error. With a negative priority, f runs at once and takes no slot.
func (t *T) Run(p priority.T, label string, f func() error) error {
	errC := make(chan error)
	t.Enqueue(p, label, errC, f)
	return <-errC
}

// SetMaxRunning sets the number of the actions running at once, from any
// goroutine, the runner started or not.
func (t *T) SetMaxRunning(n int) {
	t.maxRunning.Store(clampMaxRunning(n))
}

// clampMaxRunning returns n as the max running the runner stores, on 32 bits:
// a larger n is clamped, not wrapped, a wrap to 0 or below having the runner
// start no action.
func clampMaxRunning(n int) int32 {
	if n > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(n)
}

// SetInterval sets the pace of the checks of the queue: set before Start,
// which reads it.
func (t *T) SetInterval(d time.Duration) {
	t.interval = d
}

func (t *T) publishUpdate() {
	t.status.UpdatedAt = time.Now()
	localhost := hostname.Hostname()
	daemonsubsystem.DataRunnerImon.Set(localhost, t.status.DeepCopy())
	t.publisher.Pub(&msgbus.DaemonRunnerImonUpdated{Node: localhost, Value: *t.status.DeepCopy()}, pubsub.Label{"node", localhost})
}

func Stop() error {
	return def.Stop()
}

func Start(ctx context.Context) error {
	return def.Start(ctx)
}

func Run(p priority.T, label string, f func() error) error {
	return def.Run(p, label, f)
}

func Enqueue(p priority.T, label string, errC chan error, f func() error) {
	def.Enqueue(p, label, errC, f)
}

func SetMaxRunning(n int) {
	def.SetMaxRunning(n)
}
