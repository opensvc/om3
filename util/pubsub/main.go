// Package pubSub implements simple pub-sub bus with filtering by labels
//
// Example:
//    import (
//    	"context"
//    	"fmt"
//
//    	"opensvc.com/opensvc/util/pubsub"
//    )
//
//    func main() {
//      ctx, cancel := context.WithCancel(context.Background())
//      defer cancel()
//
//  	// Start the pub-sub
//      c := pubSub.Start(ctx, "pub-sub example")
//
//    	// register a subscription that watch all string-typed data
//    	sub := pubSub.Sub(c, pubSub.Subscription{Name: "watch all", "template string"})
//	defer sub.Stop()
//
//    	go func() {
//		select {
//		case i := <-sub.C:
//			fmt.Printf("detected from subscription 2: value '%s' have been published\n", i)
//		}
//	}()
//
//    	// publish a string message with some labels
//    	pubSub.Pub(c, "a dataset", Label{"ns": "ns1"}, Label{"op": "create"})
//
//    	// publish a string message with different labels
//    	pubSub.Pub(c, "another dataset", Label{"ns", "ns2"}, Label{"op", "update"})
//    }
//

package pubsub

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/opensvc/om3/v3/util/metricsreg"

	"github.com/opensvc/om3/v3/util/durationlog"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/xmap"
)

type (
	contextKey int
)

const (
	busContextKey contextKey = 0
)

type (
	// Labels allow message routing filtering based on key/value matching
	Labels map[string]string

	// Label is a {key, val} array
	Label [2]string

	// subscriptions is a hash of subscription indexed by multiple lookup criteria
	subscriptionMap map[string]map[uuid.UUID]any

	filter struct {
		labels   Labels
		dataType string
	}

	filters []filter

	Subscription struct {
		filters filters

		// name is the subscription name, from which the family is deducted.
		name string

		id  uuid.UUID
		bus *Bus

		publisher Publisher

		// family value is deducted from the first field of name.
		// example: with name = "daemon.imon foo@nodex" family is "daemon.imon"
		family string

		// C is the channel exposed to the subscriber for polling. It is
		// closed when the bus stops the subscription, its subscriber not
		// taking its messages within its timeout.
		C chan any

		// when non 0, the subscription is stopped if the push timeout exceeds timeout
		timeout time.Duration

		// mu guards pending and head.
		mu sync.Mutex

		// pending are the messages published to the subscription and not
		// yet handed over to C, in their order, from head. The bus appends
		// to it and never waits: a subscriber slower than its messages, or
		// stuck, holds neither the bus nor the other subscribers.
		pending []any
		head    int

		// pendingCount is the number of messages in pending, and the one
		// the forwarder holds until it is in C.
		pendingCount atomic.Uint64

		// closed tells C is closed, the subscription stopped by the bus:
		// the bus sends no more to C. Guarded by mu, as the close.
		closed bool

		// wake tells the forwarder messages were appended to pending.
		wake chan struct{}

		// blockedSince is when the forwarder started to wait for room in
		// C, in unix nanoseconds, zero when it does not wait: the
		// subscriber has made no progress since.
		blockedSince atomic.Int64

		// queueSize is the capacity of C, and the number of messages
		// waiting from which the subscription is said to lag: a warning
		// threshold, not a limit.
		queueSize uint64

		// lagThreshold is the lag threshold last crossed, zero when the
		// subscription does not lag. The bus goroutine alone uses it.
		lagThreshold uint64

		// stallWarned is the stall duration last warned of. The bus
		// goroutine alone uses it.
		stallWarned time.Duration

		// watched tells the subscription is one of the watched ones of
		// the bus, see Bus.watched. The bus goroutine alone uses it.
		watched bool

		// block is 'yes' when subscription timeout is 0 (the subscription is not
		// stopped when blocked on full internal queue).
		block string

		// cancel defines the subscription canceler
		cancel context.CancelFunc

		// drainChanDuration is the max duration during draining channels
		drainChanDuration time.Duration
	}

	cmdPub struct {
		labels   Labels
		dataType string
		data     any
		pubKeys  []string
		resp     chan<- bool
	}

	cmdSubAddFilter struct {
		id       uuid.UUID
		labels   Labels
		dataType string
		resp     chan<- error
	}

	// cmdSubAddFilters is the command adding several filters to a
	// subscription in one operation of the bus.
	cmdSubAddFilters struct {
		id      uuid.UUID
		filters []filter
		resp    chan<- error
	}

	// Filters is a list of filters a subscription adds in one operation of
	// the bus, see Subscription.AddFilters.
	Filters []filter

	// cmdBufferPublications is the command to enable or disable publication buffer
	cmdBufferPublications struct {
		enabled  bool
		capacity uint32
		done     chan<- bool
	}

	cmdSubDelFilter struct {
		id       uuid.UUID
		labels   Labels
		dataType string
		resp     chan<- error
	}

	cmdSub struct {
		name      string
		resp      chan<- *Subscription
		timeout   time.Duration
		queueSize uint64
		family    string
	}

	cmdUnsub struct {
		id  uuid.UUID
		err chan<- error
	}

	Bus struct {
		sync.WaitGroup
		name    string
		cmdC    chan any
		cancel  func()
		log     *plog.Logger
		ctx     context.Context
		subs    map[uuid.UUID]*Subscription
		subMap  subscriptionMap
		started bool

		// drainChanDuration is the max duration during draining private and exposed
		// channel
		drainChanDuration time.Duration

		// default queue size for subscriptions
		subQueueSize uint64

		// stallTimeout is how long a subscription with no timeout may make
		// no progress, messages waiting, before the bus panics. Zero, the
		// default, never panics.
		stallTimeout time.Duration

		// maxPending is the number of messages waiting in all the
		// subscriptions from which the bus panics, a bound of the memory
		// they hold. Zero, the default, is no bound.
		maxPending uint64

		// watchInterval is the interval of the watch of the subscriptions:
		// their lag, their progress, and the messages waiting in all.
		watchInterval time.Duration

		// watched are the subscriptions the next watch looks at: the ones
		// a message was published to since the last watch, and the ones
		// the last watch found with messages waiting, or warned of. The
		// others have no message waiting, as the bus alone gives them
		// messages: a watch looking at every subscription, most of them
		// idle, was the largest cost of the bus of an idle daemon.
		watched []*Subscription

		// fatal ends the daemon on a stuck subscriber, or too many
		// messages waiting: it panics, and is replaced by the tests.
		fatal func(error)

		// onPubCmd is the function called when a publication is received
		onPubCmd func(cmdPub)
		// bufferedPublicationCount is the number of publications that have been buffered
		bufferedPublicationCount uint32
		// bufferedPublicationMax is the maximum number of publications that can be buffered
		bufferedPublicationMax uint32
		// bufferedPublicationC is the channel where buffered publications are pushed
		bufferedPublicationC chan cmdPub
		// bufferedPublicationEnabled is true if publication buffering is enabled
		bufferedPublicationEnabled bool
	}

	stringer interface {
		String() string
	}

	Msg struct {
		Labels Labels `json:"labels"`
	}

	Messager interface {
		AddLabels(...Label)
		GetLabels() Labels
	}

	// Publisher is an interface for publishing messages with optional associated labels.
	// Pub publishes a Messager with an optional set of Label parameters to the subscribers.
	Publisher interface {
		Pub(Messager, ...Label)
	}

	// Subscriber defines the interface for subscribing to a topic with filters,
	// returning a Subscription instance.
	Subscriber interface {
		Sub(string, ...interface{}) *Subscription
	}

	Auditor interface {
		AuditStart(q chan plog.LogMessage) error
		AuditStop(q chan plog.LogMessage)
	}

	Buser interface {
		Publisher
		Subscriber
		Auditor
	}
)

func NewLabels(l ...string) Labels {
	var k string
	m := make(Labels)
	for i, s := range l {
		switch i % 2 {
		case 0:
			k = s
		case 1:
			m[k] = s
		}
	}
	return m
}

func (p *Msg) GetLabels() Labels {
	m := make(Labels)
	if p.Labels == nil {
		return m
	}
	for k, v := range p.Labels {
		m[k] = v
	}
	return m
}

func (p *Msg) AddLabels(l ...Label) {
	if len(l) == 0 {
		return
	}
	if p.Labels == nil {
		p.Labels = make(Labels)
	}
	for _, e := range l {
		p.Labels[e[0]] = e[1]
	}
}

var (
	// defaultSubscriptionQueueSize is default size of internal subscription queue
	defaultSubscriptionQueueSize uint64 = 4000

	cmdDurationWarn = time.Second

	// stallWarn is the first stall of a subscription warned of, then
	// each time it doubles.
	stallWarn = 5 * time.Second

	// defaultWatchInterval is the default interval of the watch of the
	// subscriptions.
	defaultWatchInterval = time.Second

	// defaultDrainChanDuration is the default duration to wait while draining channel
	defaultDrainChanDuration = 10 * time.Millisecond

	// The counters below are split between the default registry, which is
	// scraped at the cluster's normal interval, and the pubsub registry
	// served at /metrics/pubsub. What decides is whether the label set
	// grows with the cluster: publicationPushedByFilterTotal alone is 425
	// series on a 103 object cluster, three quarters of all pubsub series.
	//
	// The aggregates carry the plain names and the detail says which
	// dimension it is broken down by, following what the scheduler
	// already does with runs_total against object_runs_total.

	publicationTotal = promauto.NewCounter(
		prometheus.CounterOpts{
			Name: "opensvc_pubsub_publication_total",
			Help: "The total number of pubsub publications (per message kind at /metrics/pubsub)",
		})

	publicationPushedTotal = promauto.NewCounter(
		prometheus.CounterOpts{
			Name: "opensvc_pubsub_publication_pushed_total",
			Help: "The total number of pubsub publications pushed to a subscriber (per subscription filter key at /metrics/pubsub)",
		})

	subscriptionFilterTotal = promauto.NewCounter(
		prometheus.CounterOpts{
			Name: "opensvc_pubsub_subscription_filter_total",
			Help: "The total number of pubsub subscription filter operations (per message kind at /metrics/pubsub)",
		})

	// filterKeys reports how many distinct filter keys
	// publicationPushedByFilterTotal is broken down by, which is what
	// makes /metrics/pubsub big. Watching it is how the size of the
	// detail set is known without scraping the detail.
	filterKeys = promauto.NewGauge(
		prometheus.GaugeOpts{
			Name: "opensvc_pubsub_filterkeys",
			Help: "The number of distinct pubsub filter keys published to (the keys themselves at /metrics/pubsub)",
		})

	subscriptionTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "opensvc_pubsub_subscription_total",
			Help: "The total number of pubsub subscriptions",
		},
		[]string{"operation"})

	subscriptionQueueThresholdTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "opensvc_pubsub_subscription_queue_threshold_total",
			Help: "The total number of pubsub subscription lag threshold crossings" +
				" (family: the subscription family," +
				" change: increase or decrease," +
				" block: yes for a subscription with no timeout," +
				" level: the level of the log line)",
		},
		[]string{"family", "change", "block", "level"})

	pendingTotal = promauto.NewGauge(
		prometheus.GaugeOpts{
			Name: "opensvc_pubsub_pending",
			Help: "The number of pubsub messages published and not yet taken by their subscribers, in all the subscriptions",
		})

	pendingByFamily = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "opensvc_pubsub_subscription_pending",
			Help: "The number of pubsub messages published and not yet taken by their subscribers (family: the subscription family)",
		},
		[]string{"family"})

	stalledSecondsByFamily = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "opensvc_pubsub_subscription_stalled_seconds",
			Help: "The longest time a subscriber of the family has taken no message, messages waiting (family: the subscription family)",
		},
		[]string{"family"})

	// Detail, served at /metrics/pubsub.

	publicationByKindTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "opensvc_pubsub_publication_by_kind_total",
			Help: "The total number of pubsub publications, by message kind",
		},
		[]string{"kind"})

	publicationPushedByFilterTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "opensvc_pubsub_publication_pushed_by_filter_total",
			Help: "The total number of pubsub publications pushed, by subscription filter key",
		},
		[]string{"filterkey"})

	subscriptionFilterByKindTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "opensvc_pubsub_subscription_filter_by_kind_total",
			Help: "The total number of pubsub subscription filter operations, by message kind",
		},
		[]string{"kind"})
)

func init() {
	metricsreg.Pubsub.MustRegister(
		publicationByKindTotal,
		publicationPushedByFilterTotal,
		subscriptionFilterByKindTotal,
	)
}

var (
	// pushedFilterKeys is what filterKeys reports the size of. Only
	// doPublication writes it, and that runs on the bus command
	// goroutine, the same one that reads subMap and subs without a mutex.
	pushedFilterKeys = make(map[string]struct{})
)

// Key returns labelMap key as a string
// with ordered label names, to ensure matching publication filter label combination
func (t Labels) Key() string {
	s := ""
	var sortKeys []string
	for key := range t {
		sortKeys = append(sortKeys, key)
	}
	sort.Strings(sortKeys)
	for _, key := range sortKeys {
		s += "{" + key + "=" + t[key] + "}"
	}
	return s
}

// Keys returns all the combination of the labels, including the empty label.
// keys are sorted first to avoid need of permutation.
// ex:
//
//			keys of l1=foo l2=foo l3=foo:
//	      [
//	     	"",
//			 	"{l1=foo}",
//			 	"{l1=foo}{l2=foo}",
//			 	"{l1=foo}{l2=foo}{l3=foo}",
//			 	"{l1=foo}{l3=foo}",
//			 	"{l2=foo}",
//			 	"{l2=foo}{l3=foo}",
//			 	"{l3=foo}",
//	      ]
func (t Labels) Keys() []string {
	m := map[string]any{"": ""}
	keys := xmap.Keys(t)
	slices.Sort(keys)
	for _, comb := range combinations(keys) {
		var builder strings.Builder
		for _, key := range comb {
			builder.WriteString("{")
			builder.WriteString(key)
			builder.WriteString("=")
			builder.WriteString(t[key])
			builder.WriteString("}")
		}
		m[builder.String()] = nil
	}
	return xmap.Keys(m)
}

// FilterFmt returns a string that identify a filter
func FilterFmt(kind string, labels ...Label) string {
	return fmtKey(kind, newLabels(labels...))
}

func (t Labels) Is(labels Labels) bool {
	m1 := make(map[string]any)
	m2 := make(map[string]any)
	for k, v := range t {
		m1[fmt.Sprintf("%#v", []string{k, v})] = nil
	}
	for k, v := range labels {
		m2[fmt.Sprintf("%#v", []string{k, v})] = nil
	}
	for l1 := range m1 {
		if _, ok := m2[l1]; !ok {
			return false
		} else {
			delete(m2, l1)
		}
	}
	for l2 := range m2 {
		if _, ok := m1[l2]; !ok {
			return false
		}
	}
	return true
}

func newLabels(labels ...Label) Labels {
	m := make(Labels)
	for _, label := range labels {
		m[label[0]] = label[1]
	}
	return m
}

// NewBus allocate and runs a new Bus and return a pointer
func NewBus(name string) *Bus {
	b := &Bus{}
	b.name = name
	b.cmdC = make(chan any)
	b.watchInterval = defaultWatchInterval
	b.fatal = func(err error) { panic(err) }
	b.log = plog.NewDefaultLogger().WithPrefix(fmt.Sprintf("%s: pubsub: ", name)).Attr("pkg", "util/pubsub").Attr("bus_name", name)
	b.drainChanDuration = defaultDrainChanDuration
	b.subQueueSize = defaultSubscriptionQueueSize
	return b
}

func (b *Bus) Name() string {
	return b.name
}

func (b *Bus) Start(ctx context.Context) {
	b.ctx, b.cancel = context.WithCancel(ctx)
	started := make(chan bool)
	b.subs = make(map[uuid.UUID]*Subscription)
	b.subMap = make(subscriptionMap)
	b.onPubCmd = b.doPublication

	b.Add(1)
	go func() {
		defer b.Done()

		watchDuration := &durationlog.T{Log: b.log}
		watchDurationCtx, watchDurationCancel := context.WithCancel(context.Background())
		defer watchDurationCancel()
		var beginCmd = make(chan any)
		var endCmd = make(chan bool)
		b.Add(1)
		go func() {
			defer b.Done()
			watchDuration.WarnExceeded(watchDurationCtx, beginCmd, endCmd, cmdDurationWarn, "msg")
		}()

		// The subscriptions are watched on the bus goroutine, which
		// alone reads and writes them.
		watchTicker := time.NewTicker(b.watchInterval)
		defer watchTicker.Stop()

		started <- true
		for {
			select {
			case <-b.ctx.Done():
				return
			case now := <-watchTicker.C:
				b.watch(now)
			case cmd := <-b.cmdC:
				beginCmd <- cmd
				switch c := cmd.(type) {
				case cmdPub:
					b.onPubCmd(c)
				case cmdSubAddFilter:
					b.onSubAddFilter(c)
				case cmdSubAddFilters:
					b.onSubAddFilters(c)
				case cmdSubDelFilter:
					b.onSubDelFilter(c)
				case cmdSub:
					b.onSubCmd(c)
				case cmdUnsub:
					b.onUnsubCmd(c)
				case cmdBufferPublications:
					if c.enabled {
						b.enablePublicationBuffering(c)
					} else {
						b.disablePublicationBuffering(c)
					}
					c.done <- true
				}
				endCmd <- true
			}
		}
	}()
	b.started = <-started
	b.log.Infof("bus started")
}

func (b *Bus) enablePublicationBuffering(c cmdBufferPublications) {
	if b.bufferedPublicationEnabled {
		b.log.Errorf("can't enable: publication buffering is already enabled")
		return
	}
	b.log.Infof("publication buffering is now enabled")
	b.bufferedPublicationEnabled = true
	b.bufferedPublicationMax = c.capacity
	b.bufferedPublicationC = make(chan cmdPub, b.bufferedPublicationMax)
	b.onPubCmd = b.doBufferedPublication
}

func (b *Bus) disablePublicationBuffering(_ cmdBufferPublications) {
	if !b.bufferedPublicationEnabled {
		b.log.Tracef("publication buffering is already disabled")
		return
	}
	b.log.Infof("disabling publication buffering, emit queued publications %d", b.bufferedPublicationCount)
	defer func() {
		if b.bufferedPublicationC != nil {
			close(b.bufferedPublicationC)
		}
		b.bufferedPublicationEnabled = false
		b.bufferedPublicationC = nil
		b.onPubCmd = b.doPublication
		b.log.Infof("publication buffering is now disabled")
	}()

	for {
		select {
		case <-b.ctx.Done():
			return
		case c := <-b.bufferedPublicationC:
			b.bufferedPublicationCount--
			b.doPublication(c)
		default:
			return
		}
	}
}

// SetDrainChanDuration overrides defaultDrainChanDuration for not yet started bus.
//
// It panics if called on started bus.
func (b *Bus) SetDrainChanDuration(duration time.Duration) {
	if b.started {
		panic("can't set drain channel duration on started bus")
	}
	b.drainChanDuration = duration
}

// SetDefaultSubscriptionQueueSize overrides the default queue size of subscribers for not yet started bus.
//
// It panics if called on started bus.
func (b *Bus) SetDefaultSubscriptionQueueSize(i uint64) {
	if b.started {
		panic("can't set default subscription queue size on started bus")
	}
	b.subQueueSize = i
}

// SetStallTimeout sets how long a subscription with no timeout may take no
// message, messages waiting, before the bus panics: its subscriber is
// stuck, and a daemon going on without it is worse off than one restarted.
// A slow subscriber still taking messages is not stuck. Zero, the default,
// never panics.
//
// It panics if called on started bus.
func (b *Bus) SetStallTimeout(timeout time.Duration) {
	if b.started {
		panic("can't set the stall timeout of a started bus")
	}
	b.stallTimeout = timeout
}

// SetMaxPending sets the number of messages waiting in all the
// subscriptions from which the bus panics, a bound of the memory a lagging
// subscriber holds. Zero, the default, is no bound.
//
// It panics if called on started bus.
func (b *Bus) SetMaxPending(n uint64) {
	if b.started {
		panic("can't set the maximum of pending messages of a started bus")
	}
	b.maxPending = n
}

// SetWatchInterval overrides the interval of the watch of the subscriptions,
// for the tests.
//
// It panics if called on started bus.
func (b *Bus) SetWatchInterval(interval time.Duration) {
	if b.started {
		panic("can't set the watch interval of a started bus")
	}
	b.watchInterval = interval
}

func (b *Bus) onSubCmd(c cmdSub) {
	id := uuid.New()
	sub := &Subscription{
		name:      c.name,
		family:    c.family,
		C:         make(chan any, c.queueSize),
		wake:      make(chan struct{}, 1),
		id:        id,
		timeout:   c.timeout,
		bus:       b,
		publisher: b,
		queueSize: c.queueSize,

		drainChanDuration: b.drainChanDuration,
	}
	if c.timeout > 0 {
		sub.block = "no"
	} else {
		sub.block = "yes"
	}
	b.subs[id] = sub
	c.resp <- sub
	b.log.Tracef("subscribe %s timeout %s queueSize %d", sub.name, c.timeout, c.queueSize)
	subscriptionTotal.With(prometheus.Labels{"operation": "create"}).Inc()
}

func (b *Bus) onUnsubCmd(c cmdUnsub) {
	sub, ok := b.subs[c.id]
	if !ok {
		c.err <- ErrSubscriptionIDNotFound{id: c.id}
		return
	}
	sub.cancel()
	delete(b.subs, c.id)
	b.subMap.Del(c.id, sub.keys()...)
	select {
	case <-b.ctx.Done():
		c.err <- b.ctx.Err()
	case c.err <- nil:
	}
	b.log.Tracef("unsubscribe %s", sub.name)
	subscriptionTotal.With(prometheus.Labels{"operation": "delete"}).Inc()
}

func (b *Bus) doBufferedPublication(c cmdPub) {
	resp := c.resp
	c.resp = nil
	b.bufferedPublicationC <- c
	b.bufferedPublicationCount++
	if b.bufferedPublicationCount >= b.bufferedPublicationMax {
		b.log.Infof("publication buffering is full, disabling buffering")
		b.disablePublicationBuffering(cmdBufferPublications{enabled: false})
	}
	resp <- true
}

func (b *Bus) doPublication(c cmdPub) {
	for _, toFilterKey := range c.pubKeys {
		// search subscribers that listen to on one of cmdPub.keys
		if subIDMap, ok := b.subMap[toFilterKey]; ok {
			for subID := range subIDMap {
				sub, ok := b.subs[subID]
				if !ok {
					// This should not happen
					b.log.Warnf("filter key %s has a dead subscription %s", toFilterKey, subID)
					continue
				}
				b.log.Tracef("route %s to %s", c, sub)
				sub.enqueue(c.data)
				if !sub.watched {
					sub.watched = true
					b.watched = append(b.watched, sub)
				}
				publicationPushedTotal.Inc()
				publicationPushedByFilterTotal.With(prometheus.Labels{"filterkey": toFilterKey}).Inc()
				if _, ok := pushedFilterKeys[toFilterKey]; !ok {
					pushedFilterKeys[toFilterKey] = struct{}{}
					filterKeys.Set(float64(len(pushedFilterKeys)))
				}
			}
		}
	}
	if c.resp != nil {
		c.resp <- true
	}
	publicationTotal.Inc()
	publicationByKindTotal.With(prometheus.Labels{"kind": c.dataType}).Inc()
}

func (b *Bus) onSubAddFilter(c cmdSubAddFilter) {
	sub, ok := b.subs[c.id]
	if !ok {
		// TODO c.resp should be error here
		c.resp <- nil
		return
	}
	sub.filters = append(sub.filters, filter{
		dataType: c.dataType,
		labels:   c.labels,
	})
	b.subs[c.id] = sub
	b.subMap.Del(c.id, ":")
	b.subMap.Add(c.id, sub.keys()...)
	c.resp <- nil
}

func (b *Bus) onSubAddFilters(c cmdSubAddFilters) {
	sub, ok := b.subs[c.id]
	if !ok {
		c.resp <- nil
		return
	}
	sub.filters = append(sub.filters, c.filters...)
	b.subs[c.id] = sub
	b.subMap.Del(c.id, ":")
	b.subMap.Add(c.id, sub.keys()...)
	c.resp <- nil
}

func (b *Bus) onSubDelFilter(c cmdSubDelFilter) {
	sub, ok := b.subs[c.id]
	if !ok {
		c.resp <- nil
		return
	}
	filters := make(filters, 0)
	for _, f := range sub.filters {
		if f.dataType == c.dataType && f.labels.Is(c.labels) {
			continue
		} else {
			filters = append(filters, f)
		}
	}
	sub.filters = filters
	b.subs[c.id] = sub
	b.subMap.Del(c.id, ":")
	b.subMap.Add(c.id, sub.keys()...)
	c.resp <- nil
}

// Stop cancels the bus and waits for its goroutines. A command sent to the
// stopped bus returns by the done context of the bus, its sender never
// waiting for an answer: no receiver is left to take the commands, as one
// taking them without answering would block their senders forever.
func (b *Bus) Stop() {
	if b == nil {
		return
	}
	if b.cancel != nil {
		f := b.cancel
		b.cancel = nil
		f()
		b.Wait()
		b.log.Infof("stopped")
	}
}

// Pub posts a new Publication on the bus.
// The labels are added to existing v labels, so a subscriber can retrieve message
// publication labels from the received message.
func (b *Bus) Pub(v Messager, labels ...Label) {
	op := cmdPubFactory(v, labels...)
	done := make(chan bool)
	op.resp = done

	select {
	case b.cmdC <- *op:
	case <-b.ctx.Done():
		return
	}
	<-done
}

func (b *Bus) AuditStart(q chan plog.LogMessage) error {
	err := b.log.SetAuditQ(q)
	if err != nil {
		b.log.Warnf("failed to set audit q: %v", err)
		return err
	}
	b.log.Debugf("start auditing")
	return nil
}

func (b *Bus) AuditStop(q chan plog.LogMessage) {
	err := b.log.UnsetAuditQ(q)
	if err != nil {
		b.log.Warnf("failed to unset audit q: %v", err)
	}
	b.log.Debugf("stop auditing")
}

func cmdPubFactory(v Messager, labels ...Label) *cmdPub {
	var dataType string

	v.AddLabels(labels...)
	pubLabels := v.GetLabels()

	dataTypeOf := reflect.TypeOf(v)
	if dataTypeOf != nil {
		dataType = dataTypeOf.String()
	}

	return &cmdPub{
		labels:   pubLabels,
		data:     v,
		dataType: dataType,
		pubKeys:  pubKeysForDatatype(dataType, pubLabels.Keys()),
	}
}

// DisableBufferPublication disable the publication buffering.
// It dequeues the publication buffer channel for retransmission.
// publication buffer channel is then closed and the new publications are
// immediately delivered
// pubsub default behavior is unbuffered.
func (b *Bus) DisableBufferPublication() {
	done := make(chan bool)
	op := cmdBufferPublications{
		enabled: false,
		done:    done,
	}
	select {
	case b.cmdC <- op:
	case <-b.ctx.Done():
		return
	}
	<-done
}

// EnableBufferPublication enable the publication buffering.
// The future publication commands are push to a fresh bufferedPublicationEnabled channel
// of cmdPub with cap capacity, instead of being delivered immediately.
//
// pubsub default behavior is unbuffered.
func (b *Bus) EnableBufferPublication(capacity uint32) {
	done := make(chan bool)
	op := cmdBufferPublications{
		enabled:  true,
		capacity: capacity,
		done:     done,
	}
	select {
	case b.cmdC <- op:
	case <-b.ctx.Done():
		return
	}
	<-done
}

type (
	Timeouter interface {
		timeout() time.Duration
	}

	QueueSizer interface {
		queueSize() uint64
	}
)

type (
	WithQueueSize uint64

	Timeout time.Duration
)

// queueSize implements QueueSizer for WithQueueSize
func (t WithQueueSize) queueSize() uint64 {
	return uint64(t)
}

// timeout implements Timeouter for Timeout
func (t Timeout) timeout() time.Duration {
	return time.Duration(t)
}

// Sub function requires a new Subscription "name" on the bus.
//
// The not empty string <name> parameter is used to compute the subscription
// family (the fist field of name), example: with name "daemon.imon foo@node1",
// family is "daemon.imon". Function will panic if name is empty.
//
// Used options: Timeouter, QueueSizer
//
// when Timeouter, it sets the subscriber timeout to pull each message,
// subscriber with exceeded timeout notification are automatically dropped, and SubscriptionError
// message is sent on bus.
// defaults is no timeout
//
// when QueueSizer, it sets the subscriber queue size.
// default value is bus dependent (see SetDefaultSubscriptionQueueSize)
func (b *Bus) Sub(name string, options ...interface{}) *Subscription {
	respC := make(chan *Subscription)
	op := cmdSub{
		name:      name,
		resp:      respC,
		queueSize: b.subQueueSize,
		family:    strings.Fields(name)[0],
	}

	for _, opt := range options {
		switch v := opt.(type) {
		case Timeouter:
			op.timeout = v.timeout()
		case QueueSizer:
			op.queueSize = v.queueSize()
		default:
			panic("invalid option type: " + reflect.TypeOf(opt).String())
		}
	}
	select {
	case b.cmdC <- op:
	case <-b.ctx.Done():
		return nil
	}
	return <-respC
}

// Unsub function remove a subscription
func (b *Bus) unsub(sub *Subscription) error {
	errC := make(chan error)
	op := cmdUnsub{
		id:  sub.id,
		err: errC,
	}
	select {
	case b.cmdC <- op:
	case <-b.ctx.Done():
		return b.ctx.Err()
	}
	defer subscriptionTotal.With(prometheus.Labels{"operation": "stop"}).Inc()
	return <-errC
}

// warnExceededNotification log when notify duration between <-begin and <-end exceeds maxDuration.
// ContextWithBus stores the bus in the context and returns the new context.
func ContextWithBus(ctx context.Context, bus *Bus) context.Context {
	return context.WithValue(ctx, busContextKey, bus)
}

func BusFromContext(ctx context.Context) *Bus {
	if bus, ok := ctx.Value(busContextKey).(*Bus); ok {
		return bus
	}
	panic("unable to retrieve pubsub bus from context")
}

func SubFromContext(ctx context.Context, name string, options ...interface{}) *Subscription {
	if bus, ok := ctx.Value(busContextKey).(*Bus); ok {
		return bus.Sub(name, options...)
	}
	panic("can't create subscriber: context has no pubsub")
}

func PubFromContext(ctx context.Context) *Bus {
	if bus, ok := ctx.Value(busContextKey).(*Bus); ok {
		return bus
	}
	panic("can't create publisher: context has no pubsub")
}

func (cmd cmdSubAddFilter) String() string {
	s := fmt.Sprintf("add subscription %s filter type %s", cmd.id, cmd.dataType)
	if len(cmd.labels) > 0 {
		s += " with " + cmd.labels.String()
	}
	return s
}

func (cmd cmdSub) String() string {
	s := fmt.Sprintf("subscribe '%s'", cmd.name)
	return s
}

func (cmd cmdUnsub) String() string {
	return fmt.Sprintf("unsubscribe key %s", cmd.id)
}

func (t Labels) String() string {
	if len(t) == 0 {
		return ""
	}
	s := "labels"
	for k, v := range t {
		s += fmt.Sprintf(" %s=%s", k, v)
	}
	return s
}

// Drain dequeues exposed channel.
//
// Drain is automatically called during sub.Stop()
func (sub *Subscription) Drain() {
	tC := time.NewTicker(sub.drainChanDuration)
	defer tC.Stop()
	for {
		select {
		case _, ok := <-sub.C:
			if !ok {
				return
			}
		case <-tC.C:
			return
		}
	}
}

// drain forgets the messages waiting for the subscriber, which stopped.
func (sub *Subscription) drain() {
	sub.mu.Lock()
	sub.pending, sub.head = nil, 0
	sub.mu.Unlock()
	sub.pendingCount.Store(0)
}

// keys return [] of sub filterkeys where labels are sorted to match publication
// combination.
//
//	[]string{
//	        "<Type>:",  // a filter of <Type> without labels
//	        "<Type>:{<name>:<value>}{<name>:<value>}....
//	}
func (sub *Subscription) keys() []string {
	if len(sub.filters) == 0 {
		return []string{":"}
	}
	l := make([]string, len(sub.filters))
	for i, f := range sub.filters {
		l[i] = f.key()
	}
	slices.Sort(l)
	return l
}

func (pub cmdPub) String() string {
	var dataStr string
	switch data := pub.data.(type) {
	case stringer:
		dataStr = data.String()
	default:
		dataStr = pub.dataType
	}
	s := fmt.Sprintf("publication %s", dataStr)
	if len(pub.labels) > 0 {
		s += " (" + pub.labels.String() + ")"
	}
	return s
}

func (t filter) key() string {
	return fmtKey(t.dataType, t.labels)
}

func fmtKey(dataType string, labels Labels) string {
	return dataType + ":" + labels.Key()
}

// pubKeysForDatatype return [] of pub filterkeys
//
//	[]string{
//	        "<Type>:",  // a filter of <Type> without labels
//	        "<Type>:{<name>:<value>}{<name>:<value>}....
//	}
func pubKeysForDatatype(dataType string, keys []string) []string {
	l := make([]string, 0)
	if len(keys) == 0 {
		l = append(l, dataType+":", ":")
	} else {
		for _, key := range keys {
			l = append(l, dataType+":"+key, ":"+key)
		}
	}
	return l
}

func (sub *Subscription) String() string {
	s := fmt.Sprintf("subscription '%s'", sub.name)
	//for _, f := range sub.filters {
	//	if f.dataType != "" {
	//		s += " on msg type " + f.dataType
	//	} else {
	//		s += " on msg type *"
	//	}
	//	if len(f.labels) > 0 {
	//		s += " with " + f.labels.String()
	//	}
	//}
	return s
}

func (sub *Subscription) DelFilter(v any, labels ...Label) {
	respC := make(chan error)
	op := cmdSubDelFilter{
		id:     sub.id,
		labels: newLabels(labels...),
		resp:   respC,
	}
	dataType := reflect.TypeOf(v)
	if dataType != nil {
		op.dataType = dataType.String()
	}
	select {
	case sub.bus.cmdC <- op:
	case <-sub.bus.ctx.Done():
		return
	}
	<-respC
	subscriptionFilterTotal.Inc()
	subscriptionFilterByKindTotal.With(prometheus.Labels{"kind": op.dataType}).Inc()
}

func (sub *Subscription) AddFilter(v any, labels ...Label) {
	respC := make(chan error)
	op := cmdSubAddFilter{
		id:     sub.id,
		labels: newLabels(labels...),
		resp:   respC,
	}
	dataType := reflect.TypeOf(v)
	if dataType != nil {
		op.dataType = dataType.String()
	}
	select {
	case sub.bus.cmdC <- op:
	case <-sub.bus.ctx.Done():
		return
	}
	<-respC
	subscriptionFilterTotal.Inc()
	subscriptionFilterByKindTotal.With(prometheus.Labels{"kind": op.dataType}).Inc()
}

// Add appends to the list the filter of the messages of the type of v
// carrying the labels, as Subscription.AddFilter takes it.
func (l *Filters) Add(v any, labels ...Label) {
	f := filter{labels: newLabels(labels...)}
	if dataType := reflect.TypeOf(v); dataType != nil {
		f.dataType = dataType.String()
	}
	*l = append(*l, f)
}

// AddFilters adds the filters of the list to the subscription in one
// operation of the bus, as AddFilter adds one, each taking effect at once.
//
// The bus serves the operations of every component of the daemon one at a
// time: a manager starting with a filter per kind of message waited for the
// bus once per filter, which held up the start of the managers of many
// objects at once behind the busy bus.
func (sub *Subscription) AddFilters(l Filters) {
	if len(l) == 0 {
		return
	}
	respC := make(chan error)
	op := cmdSubAddFilters{
		id:      sub.id,
		filters: append([]filter{}, l...),
		resp:    respC,
	}
	select {
	case sub.bus.cmdC <- op:
	case <-sub.bus.ctx.Done():
		return
	}
	<-respC
	for _, f := range l {
		subscriptionFilterTotal.Inc()
		subscriptionFilterByKindTotal.With(prometheus.Labels{"kind": f.dataType}).Inc()
	}
}

func (sub *Subscription) Start() {
	if len(sub.filters) == 0 {
		// listen all until AddFilter is called
		sub.AddFilter(nil)
	}
	ctx, cancel := context.WithCancel(sub.bus.ctx)
	sub.cancel = cancel
	started := make(chan bool)
	sub.bus.Add(1)
	go func() {
		sub.bus.Done()
		defer sub.cancel()
		defer sub.drain()
		started <- true
		for {
			i, ok := sub.dequeue()
			if !ok {
				select {
				case <-ctx.Done():
					return
				case <-sub.wake:
				}
				continue
			}
			err := sub.push(ctx, i)
			sub.pendingCount.Add(^uint64(0))
			if err != nil {
				if ctx.Err() != nil {
					// sub, or bus is done
					return
				}
				// The subscriber did not take the message within the
				// timeout of the subscription: the bus stops it, and
				// closes C, which tells the subscriber, rather than
				// leaving it waiting for messages that no longer come.
				sub.bus.log.Warnf("%s error: %s. stop subscription", sub, err)
				go sub.publisher.Pub(&SubscriptionError{Name: sub.name, ID: sub.id, ErrS: err.Error()})
				sub.cancel()
				go func() {
					if err := sub.Stop(); err != nil {
						sub.bus.log.Warnf("stop %s: %s", sub, err)
					}
				}()
				sub.mu.Lock()
				sub.closed = true
				close(sub.C)
				sub.mu.Unlock()
				return
			}
		}
	}()
	<-started

	var filters string
	for _, f := range sub.filters {
		if f.dataType != "" {
			filters += f.dataType
		} else {
			filters += "*"
		}
		if len(f.labels) > 0 {
			filters += " with labels (" + f.labels.String() + ")"
		}
		filters += ", "
	}
	sub.bus.log.Tracef("subscription '%s' started with filters [%s]", sub.name, filters)
	subscriptionTotal.With(prometheus.Labels{"operation": "start"}).Inc()
}

// Stop closes the subscription and deueues private and exposed subscription channels
func (sub *Subscription) Stop() error {
	go sub.Drain()
	return sub.bus.unsub(sub)
}

// push hands a message over to the subscriber through C. When C is full,
// the time the forwarder starts to wait is kept in blockedSince, which the
// watch of the bus reads as the time since the subscriber last progressed.
func (sub *Subscription) push(ctx context.Context, i any) error {
	select {
	case sub.C <- i:
		return nil
	default:
	}
	sub.blockedSince.Store(time.Now().UnixNano())
	defer sub.blockedSince.Store(0)
	if sub.timeout == 0 {
		select {
		case sub.C <- i:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	timer := time.NewTimer(sub.timeout)
	defer timer.Stop()
	select {
	case sub.C <- i:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return fmt.Errorf("push exceed timeout %s", sub.timeout)
	}
}

// enqueue sends a message to C when none waits and C has room, or appends
// it to the ones waiting for the subscriber and wakes the forwarder up. The
// bus calls it, and it never waits.
func (sub *Subscription) enqueue(i any) {
	sub.mu.Lock()
	if sub.pendingCount.Load() == 0 && !sub.closed {
		// Nothing waits, nor is in the hands of the forwarder: a
		// message sent to C now keeps its order, as the bus is the only
		// one to enqueue. It saves the wake of the forwarder, most of
		// the cost of a message to a subscriber keeping up.
		select {
		case sub.C <- i:
			sub.mu.Unlock()
			return
		default:
		}
	}
	// counted before the forwarder can take it, which decrements
	sub.pendingCount.Add(1)
	sub.pending = append(sub.pending, i)
	sub.mu.Unlock()
	select {
	case sub.wake <- struct{}{}:
	default:
	}
}

// dequeue takes the first message waiting for the subscriber, false when
// none waits. It is still counted pending until push is done with it. The
// memory of the messages taken is given back as the queue empties, or when
// they are most of it.
func (sub *Subscription) dequeue() (any, bool) {
	sub.mu.Lock()
	defer sub.mu.Unlock()
	if sub.head >= len(sub.pending) {
		return nil, false
	}
	i := sub.pending[sub.head]
	sub.pending[sub.head] = nil
	sub.head++
	switch {
	case sub.head == len(sub.pending):
		sub.pending, sub.head = sub.pending[:0], 0
		if cap(sub.pending) > int(sub.queueSize) {
			// the burst is over: its memory goes
			sub.pending = nil
		}
	case sub.head > 1024 && sub.head > len(sub.pending)/2:
		sub.pending = append(sub.pending[:0:0], sub.pending[sub.head:]...)
		sub.head = 0
	}
	return i, true
}

// lag returns the number of messages published to the subscription and not
// yet taken by its subscriber: the ones waiting, and the ones in C.
func (sub *Subscription) lag() uint64 {
	return sub.pendingCount.Load() + uint64(len(sub.C))
}

func (subM subscriptionMap) Del(id uuid.UUID, keys ...string) {
	for _, key := range keys {
		if m, ok := subM[key]; ok {
			delete(m, id)
			subM[key] = m
		}
	}
}

func (subM subscriptionMap) Add(id uuid.UUID, keys ...string) {
	for _, key := range keys {
		if m, ok := subM[key]; ok {
			m[id] = nil
			subM[key] = m
		} else {
			m = map[uuid.UUID]any{id: nil}
			subM[key] = m
		}
	}
}

func (subM subscriptionMap) String() string {
	s := "subscriptionMap{"
	for key, m := range subM {
		s += "\"" + key + "\": ["
		for u := range m {
			s += u.String() + " "
		}
		s = strings.TrimSuffix(s, " ") + "], "
	}
	s = strings.TrimSuffix(s, ", ") + "}"
	return s
}

func combinations(elements []string) [][]string {
	var result [][]string

	var helper func(start int, current []string)
	helper = func(start int, current []string) {
		if len(current) > 0 {
			combination := make([]string, len(current))
			copy(combination, current)
			result = append(result, combination)
		}
		for i := start; i < len(elements); i++ {
			helper(i+1, append(current, elements[i]))
		}
	}

	helper(0, []string{})
	return result
}
