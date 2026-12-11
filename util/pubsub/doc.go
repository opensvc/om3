// Package pubsub is the publish and subscribe bus of the daemon: a message
// published with labels goes to the subscriptions whose filters match its
// kind and labels.
//
// # Delivery
//
// A subscription gets every message it filters, in the order of their
// publication. The bus never waits for a subscriber: the messages a
// subscriber has not taken yet wait in its subscription, so a slow or stuck
// one holds neither the publishers nor the other subscribers.
//
// The queue size of a subscription is the capacity of its channel C, and
// the lag from which the bus warns of it, then at each doubling, with a
// SubscriptionQueueThreshold: no limit. What bounds a lagging subscriber is
// the watch of the bus, see SetStallTimeout and SetMaxPending.
//
// A subscription with a timeout is stopped by the bus when its subscriber
// does not take a message within it, with a SubscriptionError: its channel
// C is closed then.
package pubsub
