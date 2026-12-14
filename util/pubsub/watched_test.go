package pubsub

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// watchedNames stops the bus and returns the names of the subscriptions it
// still watched: the bus goroutine alone uses them while it runs.
func watchedNames(bus *Bus) []string {
	bus.Stop()
	l := make([]string, 0, len(bus.watched))
	for _, sub := range bus.watched {
		l = append(l, sub.name)
	}
	return l
}

// A subscription with nothing waiting is not watched: the watch looks at
// the ones a message was published to, until their subscriber took it.
func TestASubscriptionWithNothingWaitingIsNotWatched(t *testing.T) {
	bus, fatal := newWatchedBus(t, 0, 0)
	for i := 0; i < 50; i++ {
		idle := bus.Sub("idle")
		idle.AddFilter(&msgS{})
		idle.Start()
	}
	busy := subscribe(t, bus, "busy")
	for i := 0; i < 10; i++ {
		bus.Pub(&msgT{v: i})
	}
	assert.Equal(t, sequence(10), receive(t, busy, 10, 5*time.Second))
	// a few watches
	time.Sleep(100 * time.Millisecond)
	assert.Empty(t, watchedNames(bus))
	assert.Empty(t, fatal)
}

// A subscription whose subscriber takes no message is watched as long as
// its messages wait.
func TestASubscriptionWithMessagesWaitingStaysWatched(t *testing.T) {
	bus, _ := newWatchedBus(t, 0, 0)
	subscribe(t, bus, "stuck", WithQueueSize(1))
	taking := subscribe(t, bus, "taking")
	for i := 0; i < 5; i++ {
		bus.Pub(&msgT{v: i})
	}
	receive(t, taking, 5, 5*time.Second)
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, []string{"stuck"}, watchedNames(bus))
}

// A message left in the channel of a subscription, its subscriber not
// reading yet, is a message waiting, as the ones queued behind it.
func TestAMessageInTheChannelIsWatched(t *testing.T) {
	bus, _ := newWatchedBus(t, 0, 0)
	subscribe(t, bus, "later", WithQueueSize(4))
	bus.Pub(&msgT{v: 0})
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, []string{"later"}, watchedNames(bus))
}

// A watched subscription that unsubscribes is no longer watched, nor
// counted in the messages waiting.
func TestAnUnsubscribedSubscriptionIsNoLongerWatched(t *testing.T) {
	bus, fatal := newWatchedBus(t, 0, 100)
	stuck := subscribe(t, bus, "stuck", WithQueueSize(1))
	for i := 0; i < 50; i++ {
		bus.Pub(&msgT{v: i})
	}
	time.Sleep(50 * time.Millisecond)
	require.NoError(t, stuck.Stop())
	time.Sleep(50 * time.Millisecond)
	assert.Empty(t, watchedNames(bus))
	assert.Empty(t, fatal)
}

// The watch still sees a subscription lag after it was found with nothing
// waiting: the next message published to it has it watched again.
func TestASubscriptionIsWatchedAgainAtTheNextMessage(t *testing.T) {
	bus, fatal := newWatchedBus(t, 0, 100)
	sub := subscribe(t, bus, "sub", WithQueueSize(1))
	bus.Pub(&msgT{v: 0})
	receive(t, sub, 1, 5*time.Second)
	time.Sleep(50 * time.Millisecond)
	for i := 0; i < 150; i++ {
		bus.Pub(&msgT{v: i})
	}
	select {
	case err := <-fatal:
		assert.Contains(t, err.Error(), "over the maximum of 100")
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the messages waiting are not seen")
	}
}
