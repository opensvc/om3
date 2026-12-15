package hbdedup

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The first link to receive a frame decodes it, and a link receiving it
// meanwhile waits for the first one rather than decode it too: it is told
// the frame was delivered, and by which node.
func TestALinkWaitsForTheOneDecoding(t *testing.T) {
	c := NewCache(DefaultWindow)
	c.SetWait(5 * time.Second)
	key := NewKey([]byte("an encrypted frame"))

	_, seen, claim := c.Begin(context.Background(), key)
	require.False(t, seen)
	require.NotNil(t, claim, "the first link decodes")

	type result struct {
		nodename string
		seen     bool
		claim    *Claim
	}
	second := make(chan result)
	go func() {
		nodename, seen, claim := c.Begin(context.Background(), key)
		second <- result{nodename, seen, claim}
	}()
	select {
	case <-second:
		require.FailNow(t, "the second link did not wait for the first")
	case <-time.After(50 * time.Millisecond):
	}

	c.Delivered(key, "node2")
	claim.End()
	select {
	case r := <-second:
		assert.True(t, r.seen)
		assert.Equal(t, "node2", r.nodename)
		assert.Nil(t, r.claim, "the second link has nothing to decode")
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the second link was not told of the delivery")
	}
}

// A link that fails to deliver the frame it decodes ends its claim: a link
// waiting for it decodes the frame then, so the message is not lost.
func TestALinkWaitingDecodesWhenTheFirstFails(t *testing.T) {
	c := NewCache(DefaultWindow)
	c.SetWait(5 * time.Second)
	key := NewKey([]byte("an encrypted frame"))
	_, _, first := c.Begin(context.Background(), key)
	require.NotNil(t, first)

	second := make(chan *Claim)
	go func() {
		_, seen, claim := c.Begin(context.Background(), key)
		assert.False(t, seen)
		second <- claim
	}()
	time.Sleep(20 * time.Millisecond)
	first.End()
	select {
	case claim := <-second:
		require.NotNil(t, claim, "the second link decodes, and the next ones wait for it")
		_, seen, third := c.Begin(context.Background(), NewKey([]byte("another frame")))
		assert.False(t, seen)
		third.End()
		c.Delivered(key, "node2")
		claim.End()
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the second link was not told the first one failed")
	}
	nodename, seen := c.Seen(key)
	assert.True(t, seen)
	assert.Equal(t, "node2", nodename)
}

// A link does not wait for long: the one decoding may be held by a daemon
// not reading its messages. Past the wait, the link decodes its copy, as
// every link did before, and whoever delivers first tells the others.
func TestALinkDoesNotWaitPastTheWait(t *testing.T) {
	c := NewCache(DefaultWindow)
	c.SetWait(20 * time.Millisecond)
	key := NewKey([]byte("an encrypted frame"))
	_, _, held := c.Begin(context.Background(), key)
	require.NotNil(t, held)

	begin := time.Now()
	_, seen, claim := c.Begin(context.Background(), key)
	assert.False(t, seen, "the frame is to decode")
	assert.Nil(t, claim, "with no claim: the link held still has it")
	assert.GreaterOrEqual(t, time.Since(begin), 20*time.Millisecond)

	// the second link delivers, then the first one is released
	c.Delivered(key, "node2")
	_, seen, _ = c.Begin(context.Background(), key)
	assert.True(t, seen)
	c.Delivered(key, "node2")
	held.End()
	held.End()
}

// A link stopped while it waits is not held.
func TestALinkWaitingIsReleasedByItsContext(t *testing.T) {
	c := NewCache(DefaultWindow)
	c.SetWait(time.Minute)
	key := NewKey([]byte("an encrypted frame"))
	_, _, held := c.Begin(context.Background(), key)
	defer held.End()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_, seen, claim := c.Begin(ctx, key)
		assert.False(t, seen)
		assert.Nil(t, claim)
		close(done)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the link is held")
	}
}

// A nil cache has every frame decoded, and its claims end.
func TestNilCacheBegins(t *testing.T) {
	var c *Cache
	_, seen, claim := c.Begin(context.Background(), NewKey([]byte("frame")))
	assert.False(t, seen)
	assert.Nil(t, claim)
	claim.End()
}

// The frames ended leave nothing behind.
func TestClaimsEndedAreForgotten(t *testing.T) {
	c := NewCache(DefaultWindow)
	for i := 0; i < 100; i++ {
		key := NewKey([]byte(fmt.Sprintf("frame %d", i)))
		_, _, claim := c.Begin(context.Background(), key)
		if i%2 == 0 {
			c.Delivered(key, "node2")
		}
		claim.End()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	assert.Empty(t, c.decoding)
}

// Four links receiving the same frames at the same time decode each once.
func TestLinksReceivingTogetherDecodeOnce(t *testing.T) {
	c := NewCache(DefaultWindow)
	c.SetWait(10 * time.Second)
	const links, frames = 4, 300
	var decoded, alive atomic.Int64
	var wg sync.WaitGroup
	for l := 0; l < links; l++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; n < frames; n++ {
				key := NewKey([]byte(fmt.Sprintf("frame %d", n)))
				func() {
					nodename, seen, claim := c.Begin(context.Background(), key)
					defer claim.End()
					if seen {
						assert.Equal(t, "node2", nodename)
						alive.Add(1)
						return
					}
					decoded.Add(1)
					alive.Add(1)
					c.Delivered(key, "node2")
				}()
			}
		}()
	}
	wg.Wait()
	assert.Equal(t, int64(frames), decoded.Load(), "each frame is decoded once")
	assert.Equal(t, int64(links*frames), alive.Load(), "every link reports its peer alive for every frame")
}
