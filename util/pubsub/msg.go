package pubsub

import "github.com/google/uuid"

type (
	// SubscriptionError is an emitted publication made when a subscriber notification
	// exceeds its timeout: the bus stops the subscription, and closes its
	// channel.
	SubscriptionError struct {
		Msg
		ID   uuid.UUID `json:"id"`
		Name string    `json:"name"`
		ErrS string    `json:"error"`
	}

	// SubscriptionQueueThreshold is an emitted publication made when the
	// lag of a subscription, the messages published to it and not yet
	// taken by its subscriber, crosses its queue size or a doubling of it,
	// and when it is caught up, below half its queue size.
	SubscriptionQueueThreshold struct {
		Msg
		ID   uuid.UUID
		Name string `json:"name"`

		// Count is the lag of the subscription, in messages.
		Count uint64 `json:"count"`

		// From is the lag threshold crossed before, zero when none.
		From uint64 `json:"from"`

		// To is the lag threshold crossed, zero when caught up.
		To uint64 `json:"to"`

		// Limit is the queue size of the subscription, the first lag
		// threshold: no limit, the bus never waits for a subscriber.
		Limit uint64 `json:"limit"`
	}
)

func (m SubscriptionError) Kind() string {
	return "SubscriptionError"
}

func (m SubscriptionQueueThreshold) Kind() string {
	return "SubscriptionQueueThreshold"
}
