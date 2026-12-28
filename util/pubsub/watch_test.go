package pubsub

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newWatchedBus returns a started bus watching its subscriptions every
// 10ms, whose fatal errors go to the channel returned.
func newWatchedBus(t *testing.T, stallTimeout time.Duration, maxPending uint64) (*Bus, chan error) {
	t.Helper()
	bus := NewBus(t.Name())
	bus.SetWatchInterval(10 * time.Millisecond)
	bus.SetStallTimeout(stallTimeout)
	bus.SetMaxPending(maxPending)
	fatal := make(chan error, 10)
	bus.fatal = func(err error) {
		select {
		case fatal <- err:
		default:
		}
	}
	bus.Start(context.Background())
	t.Cleanup(bus.Stop)
	return bus, fatal
}

// subscribe returns a started subscription of the msgT messages.
func subscribe(t *testing.T, bus *Bus, name string, options ...interface{}) *Subscription {
	t.Helper()
	sub := bus.Sub(name, options...)
	sub.AddFilter(&msgT{})
	sub.Start()
	return sub
}

// receive reads n messages of the subscription within timeout, and returns
// their values.
func receive(t *testing.T, sub *Subscription, n int, timeout time.Duration) []int {
	t.Helper()
	l := make([]int, 0, n)
	deadline := time.After(timeout)
	for len(l) < n {
		select {
		case i := <-sub.C:
			l = append(l, i.(*msgT).v.(int))
		case <-deadline:
			require.FailNowf(t, "timeout", "%d messages of %d received", len(l), n)
		}
	}
	return l
}

func sequence(n int) []int {
	l := make([]int, n)
	for i := range l {
		l[i] = i
	}
	return l
}

// A subscriber that takes no message holds neither the publishers, nor the
// other subscribers, nor new subscriptions: the bus used to wait for room in
// its queue, and the whole daemon with it. Its messages wait for it, all of
// them and in their order.
func TestAStuckSubscriberHoldsNeitherTheBusNorTheOthers(t *testing.T) {
	bus, fatal := newWatchedBus(t, 0, 0)
	stuck := subscribe(t, bus, "stuck", WithQueueSize(2))
	other := subscribe(t, bus, "other", WithQueueSize(2))
	received := make(chan []int, 1)
	go func() { received <- receive(t, other, 1000, 10*time.Second) }()

	published := make(chan bool)
	go func() {
		for i := 0; i < 1000; i++ {
			bus.Pub(&msgT{v: i})
		}
		close(published)
	}()
	select {
	case <-published:
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the publications wait for the stuck subscriber")
	}
	assert.Equal(t, sequence(1000), <-received, "the other subscriber gets every message, in order")

	late := bus.Sub("late")
	late.Start()
	assert.NoError(t, late.Stop(), "a subscription is still made")

	assert.Equal(t, uint64(1000), stuck.lag())
	assert.Equal(t, sequence(1000), receive(t, stuck, 1000, 5*time.Second), "the stuck subscriber loses nothing")
	// the last message is counted until the forwarder is back from its send
	assert.Eventually(t, func() bool { return stuck.lag() == 0 }, 5*time.Second, time.Millisecond, "no message is left waiting")
	assert.Empty(t, fatal)
}

// A subscriber taking no message, messages waiting, past the stall timeout
// is fatal: the daemon going on without it is worse off than one restarted.
// A slow subscriber still taking its messages is not stuck, whatever its
// lag, where the bus used to panic on a queue full at two looks 10s apart.
func TestAStuckSubscriberIsFatalPastTheStallTimeout(t *testing.T) {
	bus, fatal := newWatchedBus(t, 200*time.Millisecond, 0)
	slow := subscribe(t, bus, "slow", WithQueueSize(1))
	for i := 0; i < 20; i++ {
		bus.Pub(&msgT{v: i})
	}
	for i := 0; i < 20; i++ {
		time.Sleep(30 * time.Millisecond)
		<-slow.C
	}
	assert.Empty(t, fatal, "a slow subscriber is not stuck")
	require.NoError(t, slow.Stop())

	stuck := subscribe(t, bus, "stuck", WithQueueSize(1))
	for i := 0; i < 3; i++ {
		bus.Pub(&msgT{v: i})
	}
	select {
	case err := <-fatal:
		assert.Contains(t, err.Error(), "subscription stuck has taken no message for")
		assert.Contains(t, err.Error(), "over the stall timeout of 200ms, 3 waiting")
	case <-time.After(5 * time.Second):
		require.FailNow(t, "a stuck subscriber is not fatal")
	}
	_ = stuck
}

// The messages waiting in all the subscriptions are bounded, as the memory
// they hold: past the maximum, the bus ends the daemon, naming the
// subscriptions holding the most.
func TestTooManyMessagesWaitingIsFatal(t *testing.T) {
	bus, fatal := newWatchedBus(t, 0, 100)
	subscribe(t, bus, "stuck", WithQueueSize(1))
	for i := 0; i < 150; i++ {
		bus.Pub(&msgT{v: i})
	}
	select {
	case err := <-fatal:
		// the watch may see the publications still coming
		assert.Regexp(t, `^1[0-9][0-9] messages wait for their subscribers, over the maximum of 100: stuck 1[0-9][0-9]$`, err.Error())
	case <-time.After(5 * time.Second):
		require.FailNow(t, "too many messages waiting is not fatal")
	}
}

// The lag of a subscription is warned of from its queue size, a warning
// threshold and no limit, then at each doubling, and told again when the
// subscriber caught up.
func TestTheLagIsWarnedAndCaughtUp(t *testing.T) {
	bus, fatal := newWatchedBus(t, 0, 0)
	alert := bus.Sub("alert")
	alert.AddFilter(&SubscriptionQueueThreshold{})
	alert.Start()
	lagging := subscribe(t, bus, "lagging", WithQueueSize(4))
	// threshold returns the next lag threshold of the lagging
	// subscription told with To, the ones before it checked to rise.
	threshold := func(to uint64) *SubscriptionQueueThreshold {
		for {
			select {
			case i := <-alert.C:
				e := i.(*SubscriptionQueueThreshold)
				if e.Name != "lagging" {
					continue
				}
				assert.Equal(t, uint64(4), e.Limit, "the queue size")
				if e.To == to {
					return e
				}
				// the watch may see the publications still coming
				require.True(t, e.To < to && e.To > e.From, "a lag threshold rises before %d: %+v", to, e)
			case <-time.After(5 * time.Second):
				require.FailNowf(t, "timeout", "no lag threshold %d told", to)
			}
		}
	}

	for i := 0; i < 10; i++ {
		bus.Pub(&msgT{v: i})
	}
	e := threshold(8)
	assert.GreaterOrEqual(t, e.Count, uint64(8), "the doubling of the queue size passed")

	assert.Equal(t, sequence(10), receive(t, lagging, 10, 5*time.Second))
	e = threshold(0)
	assert.Equal(t, uint64(8), e.From, "caught up")
	assert.Empty(t, fatal)
}

// A subscription with a timeout whose subscriber did not take a message
// within it is stopped by the bus, which closes C: the subscriber is told,
// where it used to wait for messages that no longer came.
func TestASubscriptionStoppedByTheBusClosesItsChannel(t *testing.T) {
	bus, _ := newWatchedBus(t, 0, 0)
	sub := subscribe(t, bus, "client", Timeout(50*time.Millisecond), WithQueueSize(1))
	for i := 0; i < 3; i++ {
		bus.Pub(&msgT{v: i})
	}
	time.Sleep(200 * time.Millisecond)
	deadline := time.After(5 * time.Second)
	for {
		select {
		case _, ok := <-sub.C:
			if !ok {
				assert.ErrorIs(t, sub.Stop(), ErrSubscriptionIDNotFound{id: sub.id}, "stopped by the bus")
				return
			}
		case <-deadline:
			require.FailNow(t, "the channel of the subscription stopped by the bus is not closed")
		}
	}
}

// The messages keep their order when a subscriber goes from keeping up, the
// bus sending to C, to lagging, the forwarder sending what waits, and back.
func TestTheOrderIsKeptAcrossDirectAndQueuedDeliveries(t *testing.T) {
	bus, _ := newWatchedBus(t, 0, 0)
	sub := subscribe(t, bus, "client", WithQueueSize(4))
	const n = 2000
	got := make(chan []int, 1)
	go func() {
		l := make([]int, 0, n)
		for len(l) < n {
			i := <-sub.C
			l = append(l, i.(*msgT).v.(int))
			if len(l)%100 == 0 {
				// lags behind a burst
				time.Sleep(5 * time.Millisecond)
			}
		}
		got <- l
	}()
	for i := 0; i < n; i++ {
		bus.Pub(&msgT{v: i})
		if i%250 == 0 {
			// lets it catch up, C empty again
			time.Sleep(20 * time.Millisecond)
		}
	}
	select {
	case l := <-got:
		require.Equal(t, sequence(n), l)
	case <-time.After(10 * time.Second):
		require.FailNow(t, "the messages were not all received")
	}
}

// Publishing on while the bus stops a subscription, and closes its channel,
// does not send to the closed channel.
func TestPublishingWhileTheBusStopsASubscriptionIsSafe(t *testing.T) {
	bus, _ := newWatchedBus(t, 0, 0)
	for k := 0; k < 20; k++ {
		sub := subscribe(t, bus, "client", Timeout(time.Millisecond), WithQueueSize(1))
		// Nothing is read while publishing: C full, the bus stops the
		// subscription 1ms after, as the publications go on.
		for i := 0; i < 200; i++ {
			bus.Pub(&msgT{v: i})
		}
		time.Sleep(20 * time.Millisecond)
		deadline := time.After(5 * time.Second)
	drain:
		for {
			select {
			case _, ok := <-sub.C:
				if !ok {
					break drain
				}
			case <-deadline:
				require.FailNow(t, "the channel of the subscription is not closed")
			}
		}
	}
}
