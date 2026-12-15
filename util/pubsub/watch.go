package pubsub

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// watch looks at the subscriptions that may have messages waiting, on the
// bus goroutine, at each watchInterval: the ones a message was published to
// since the last watch, and the ones the last watch kept, for their
// messages waiting or for a warning to take back. For each:
//
//   - its lag, the messages published to it and not yet taken by its
//     subscriber, warned of from its queue size, then at each doubling, and
//     said again when it is caught up, with a SubscriptionQueueThreshold;
//   - its progress: a subscriber taking no message, messages waiting, is
//     warned of from stallWarn, then at each doubling, and the bus panics
//     past stallTimeout for a subscription with no timeout, its subscriber
//     stuck. A slow subscriber still taking messages is not stuck;
//   - the messages waiting in all the subscriptions, from which the bus
//     panics past maxPending, a bound of the memory they hold.
//
// The bus never waits for a subscriber: a stuck one, or one slower than its
// messages, holds neither the publishers nor the other subscribers.
func (b *Bus) watch(now time.Time) {
	var total uint64
	byFamily := make(map[string]uint64)
	stalledByFamily := make(map[string]time.Duration)
	kept := b.watched[:0]
	for _, sub := range b.watched {
		if b.subs[sub.id] != sub {
			// unsubscribed since
			sub.watched = false
			continue
		}
		lag := sub.lag()
		total += lag
		if lag > 0 {
			byFamily[sub.family] += lag
		}
		b.watchLag(sub, lag)
		stalled := sub.stalled(now)
		if stalled > stalledByFamily[sub.family] {
			stalledByFamily[sub.family] = stalled
		}
		b.watchStall(sub, stalled, lag)
		if lag == 0 && stalled == 0 && sub.lagThreshold == 0 && sub.stallWarned == 0 {
			// Nothing waits, and nothing was warned of: it has nothing
			// to watch until the next message published to it.
			sub.watched = false
			continue
		}
		kept = append(kept, sub)
	}
	clear(b.watched[len(kept):])
	b.watched = kept
	pendingTotal.Set(float64(total))
	pendingByFamily.Reset()
	for family, n := range byFamily {
		if n > 0 {
			pendingByFamily.With(prometheus.Labels{"family": family}).Set(float64(n))
		}
	}
	stalledSecondsByFamily.Reset()
	for family, d := range stalledByFamily {
		if d > 0 {
			stalledSecondsByFamily.With(prometheus.Labels{"family": family}).Set(d.Seconds())
		}
	}
	if b.maxPending > 0 && total > b.maxPending {
		err := fmt.Errorf("%d messages wait for their subscribers, over the maximum of %d: %s", total, b.maxPending, b.topLaggers(3))
		b.log.Errorf("panic: %s", err)
		b.fatal(err)
	}
}

// stalled returns how long the subscriber has taken no message while the
// forwarder waits for room in C, zero when it does not wait.
func (sub *Subscription) stalled(now time.Time) time.Duration {
	since := sub.blockedSince.Load()
	if since == 0 {
		return 0
	}
	return now.Sub(time.Unix(0, since))
}

// watchLag warns of a subscription whose lag crossed its queue size, or a
// doubling of the threshold last crossed, and tells when it is caught up,
// below half its queue size.
func (b *Bus) watchLag(sub *Subscription, lag uint64) {
	if sub.queueSize == 0 {
		return
	}
	previous := sub.lagThreshold
	switch {
	case lag >= sub.queueSize && (previous == 0 || lag >= 2*previous):
		next := sub.queueSize
		for next*2 <= lag {
			next *= 2
		}
		sub.lagThreshold = next
		b.log.Warnf("subscription %s lags by %d messages, past %d", sub.name, lag, next)
		subscriptionQueueThresholdTotal.With(prometheus.Labels{"family": sub.family, "change": "increase", "block": sub.block, "level": "warn"}).Inc()
		go sub.publisher.Pub(&SubscriptionQueueThreshold{Name: sub.name, ID: sub.id, Count: lag, From: previous, To: next, Limit: sub.queueSize}, Label{"counter", ""}, Label{"level", "warn"})
	case previous > 0 && lag < sub.queueSize/2:
		sub.lagThreshold = 0
		b.log.Infof("subscription %s caught up, %d messages waiting, was past %d", sub.name, lag, previous)
		subscriptionQueueThresholdTotal.With(prometheus.Labels{"family": sub.family, "change": "decrease", "block": sub.block, "level": "info"}).Inc()
		go sub.publisher.Pub(&SubscriptionQueueThreshold{Name: sub.name, ID: sub.id, Count: lag, From: previous, To: 0, Limit: sub.queueSize}, Label{"counter", ""}, Label{"level", "info"})
	}
}

// watchStall warns of a subscriber taking no message, messages waiting,
// from stallWarn then at each doubling, and panics past stallTimeout for a
// subscription with no timeout: one with a timeout is stopped by its
// forwarder within it.
func (b *Bus) watchStall(sub *Subscription, stalled time.Duration, lag uint64) {
	if stalled == 0 {
		if sub.stallWarned > 0 {
			b.log.Infof("subscription %s takes its messages again", sub.name)
			sub.stallWarned = 0
		}
		return
	}
	if sub.timeout == 0 && b.stallTimeout > 0 && stalled >= b.stallTimeout {
		err := fmt.Errorf("subscription %s has taken no message for %s, over the stall timeout of %s, %d waiting", sub.name, stalled.Round(time.Millisecond), b.stallTimeout, lag)
		b.log.Errorf("panic: %s", err)
		b.fatal(err)
		return
	}
	if stalled < stallWarn || (sub.stallWarned > 0 && stalled < 2*sub.stallWarned) {
		return
	}
	sub.stallWarned = stalled
	if sub.timeout == 0 && b.stallTimeout > 0 {
		b.log.Warnf("subscription %s has taken no message for %s, %d waiting: the bus panics past %s", sub.name, stalled.Round(time.Millisecond), lag, b.stallTimeout)
	} else {
		b.log.Warnf("subscription %s has taken no message for %s, %d waiting", sub.name, stalled.Round(time.Millisecond), lag)
	}
}

// topLaggers names the n subscriptions with the most messages waiting.
func (b *Bus) topLaggers(n int) string {
	l := make([]*Subscription, 0, len(b.subs))
	for _, sub := range b.subs {
		l = append(l, sub)
	}
	slices.SortFunc(l, func(a, b *Subscription) int {
		la, lb := a.lag(), b.lag()
		switch {
		case la > lb:
			return -1
		case la < lb:
			return 1
		}
		return strings.Compare(a.name, b.name)
	})
	if len(l) > n {
		l = l[:n]
	}
	s := make([]string, len(l))
	for i, sub := range l {
		s[i] = fmt.Sprintf("%s %d", sub.name, sub.lag())
	}
	return strings.Join(s, ", ")
}
