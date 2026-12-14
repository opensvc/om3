// Package hbdedup drops the decoding of a heartbeat frame a peer already
// delivered over another heartbeat link.
//
// The sender encrypts a heartbeat message once and hands the very same bytes
// to every configured tx driver, so a cluster running n heartbeats delivers n
// byte identical frames per message. Every rx driver used to decrypt,
// decompress and unmarshal its copy in full, and hb.msgFromRx then dropped
// all but the first on their UpdatedAt. The work was done n times to be kept
// once, and it is the most expensive work the idle daemon does.
//
// A Cache holds the frames already decoded and delivered, so the drivers can
// skip the decoding of the copies instead of the daemon discarding their
// result.
package hbdedup

import (
	"context"
	"sync"
	"time"

	"github.com/cespare/xxhash/v2"
)

type (
	// Key identifies a frame. It is a hash, so two distinct frames sharing
	// one are dropped as duplicates. Distinct frames have to collide on
	// both the xxhash and the length for that, and the loss costs the next
	// heartbeat of the peer, a few seconds later, carrying the state again.
	Key struct {
		hash uint64
		size int
	}

	// Cache remembers the frames delivered during the last two windows.
	//
	// Expiry is generational rather than per entry: the current generation
	// becomes the previous one and a new current one is started once a
	// window has passed, which bounds the memory to the frames of two
	// windows without walking the entries.
	Cache struct {
		mu sync.Mutex

		current  map[Key]string
		previous map[Key]string

		window    time.Duration
		rotatedAt time.Time

		// decoding are the frames a link is decoding: the links of a
		// node receive a frame within the time of its decoding, most
		// often, so each found it not delivered yet, and decoded it.
		decoding map[Key]*Claim

		// wait is how long a link waits for the link decoding a frame.
		wait time.Duration
	}

	// Claim is the decoding of a frame by a link, which the other links
	// receiving the frame meanwhile wait for.
	Claim struct {
		cache *Cache
		key   Key

		// done is closed when the decoding ends, delivered or not.
		done chan struct{}

		// ended tells done is closed. Guarded by the mutex of the cache.
		ended bool
	}

	contextKey int
)

const (
	cacheKey contextKey = 0

	// DefaultWindow is how long a frame is remembered, at least. It has to
	// cover the spread between the first and the last link delivering a
	// message, which is a network delay, not a heartbeat interval.
	DefaultWindow = 30 * time.Second

	// DefaultWait is how long a link waits for another one decoding the
	// frame it received, before it decodes the frame itself. A decoding
	// takes less than a millisecond. The link decoding may wait much
	// longer to hand the message over to a daemon not reading: the links
	// waiting for it then decode their copy, as they did before they
	// waited, rather than report their peer alive that late.
	DefaultWait = 100 * time.Millisecond
)

// NewCache returns a Cache remembering a frame for at least window.
func NewCache(window time.Duration) *Cache {
	if window <= 0 {
		window = DefaultWindow
	}
	return &Cache{
		current:   make(map[Key]string),
		window:    window,
		rotatedAt: time.Now(),
		decoding:  make(map[Key]*Claim),
		wait:      DefaultWait,
	}
}

// SetWait sets how long a link waits for another one decoding the frame it
// received. It is called before the cache is used.
func (t *Cache) SetWait(d time.Duration) {
	t.wait = d
}

// NewKey returns the Key of frame.
func NewKey(frame []byte) Key {
	return Key{hash: xxhash.Sum64(frame), size: len(frame)}
}

// Seen returns the nodename the frame was delivered for, and true, when
// another link already delivered it.
//
// A caller getting true still has to report its link alive: a link delivering
// nothing but duplicates is a working link, and dropping its liveness report
// would have it declared stale.
func (t *Cache) Seen(k Key) (string, bool) {
	if t == nil {
		return "", false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.seen(k)
}

// seen is Seen for a caller holding the mutex.
func (t *Cache) seen(k Key) (string, bool) {
	if nodename, ok := t.current[k]; ok {
		return nodename, true
	}
	nodename, ok := t.previous[k]
	return nodename, ok
}

// Begin tells a link what to do with a frame it received:
//
//   - another link delivered it: Begin returns its nodename and true, as
//     Seen does, and the link reports its peer alive;
//   - another link is decoding it: Begin waits for that link, for the wait
//     of the cache at most, then answers as Seen does. The frame not
//     delivered then, by a link that failed or is still at it, the link
//     decodes it;
//   - no link has it: the link decodes it.
//
// The link that decodes ends the Claim returned when it is done with the
// frame, delivered or not, which the links waiting are told. The Claim is
// nil when the link has none to end, and End takes a nil Claim.
//
// Seen alone let every link receiving a frame before the first one
// delivered it decode it: on a cluster with a unicast and a multicast
// heartbeat, a third of the decodings were of a frame being decoded.
func (t *Cache) Begin(ctx context.Context, k Key) (string, bool, *Claim) {
	if t == nil {
		return "", false, nil
	}
	t.mu.Lock()
	if nodename, ok := t.seen(k); ok {
		t.mu.Unlock()
		return nodename, true, nil
	}
	other, ok := t.decoding[k]
	if !ok {
		c := t.claim(k)
		t.mu.Unlock()
		return "", false, c
	}
	t.mu.Unlock()

	timer := time.NewTimer(t.wait)
	defer timer.Stop()
	select {
	case <-other.done:
	case <-timer.C:
	case <-ctx.Done():
		return "", false, nil
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	if nodename, ok := t.seen(k); ok {
		return nodename, true, nil
	}
	if _, ok := t.decoding[k]; ok {
		// still decoded by the link waited for, or by another one
		// that waited too: this one decodes its copy with no claim
		return "", false, nil
	}
	return "", false, t.claim(k)
}

// claim records the caller as the link decoding k. The caller holds the
// mutex.
func (t *Cache) claim(k Key) *Claim {
	c := &Claim{cache: t, key: k, done: make(chan struct{})}
	t.decoding[k] = c
	return c
}

// end tells the links waiting for c that it is done. The caller holds the
// mutex.
func (t *Cache) end(c *Claim) {
	if t.decoding[c.key] == c {
		delete(t.decoding, c.key)
	}
	if !c.ended {
		c.ended = true
		close(c.done)
	}
}

// End tells the links waiting for the frame that this one is done with it.
// It is called on every path out of the decoding, after Delivered when the
// message was handed over, and may be called more than once.
func (c *Claim) End() {
	if c == nil {
		return
	}
	c.cache.mu.Lock()
	defer c.cache.mu.Unlock()
	c.cache.end(c)
}

// Delivered records a frame as decoded and handed over. nodename is the
// Nodename of the message it carried, which is the sender: the receivers
// checking a frame came from the node they expect, like the disk one
// verifying no peer wrote in another's slot, compare against it.
//
// It must be called after the message reached the daemon, never before: a
// frame recorded by a link that then fails to deliver it would be skipped by
// the links still to come, and the message lost. Recording it late only costs
// the decoding of a copy arriving in the meantime.
func (t *Cache) Delivered(k Key, nodename string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if now := time.Now(); now.Sub(t.rotatedAt) >= t.window {
		t.previous = t.current
		t.current = make(map[Key]string, len(t.previous))
		t.rotatedAt = now
	}
	t.current[k] = nodename
	if c, ok := t.decoding[k]; ok {
		// the links waiting for the frame are told now, whoever
		// delivered it
		t.end(c)
	}
}

// Len returns the number of frames remembered, for the tests.
func (t *Cache) Len() int {
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.current) + len(t.previous)
}

func ContextWithCache(ctx context.Context, c *Cache) context.Context {
	return context.WithValue(ctx, cacheKey, c)
}

// CacheFromContext returns the context Cache, or nil when the context carries
// none. A nil *Cache is usable: it remembers nothing, so every frame is
// decoded, which is the behaviour that predates this package.
func CacheFromContext(ctx context.Context) *Cache {
	c, _ := ctx.Value(cacheKey).(*Cache)
	return c
}
