package hbctrl

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// The delay a peer is held stale after is the longest timeout of the
// receiving watchers, the sending ones aside.
func TestStaleAfterIsTheLongestRxTimeout(t *testing.T) {
	reset := func() {
		rxTimeouts.Lock()
		rxTimeouts.m = make(map[string]time.Duration)
		rxTimeouts.Unlock()
	}
	reset()
	t.Cleanup(reset)
	assert.Zero(t, StaleAfter())
	setRxTimeout("hb#1.rx", "node2", 15*time.Second)
	setRxTimeout("hb#2.rx", "node2", 241*time.Second)
	setRxTimeout("hb#2.rx", "node3", 241*time.Second)
	assert.Equal(t, 241*time.Second, StaleAfter())
	delRxTimeout("hb#2.rx", "node2")
	assert.Equal(t, 241*time.Second, StaleAfter(), "hb#2 still watches node3")
	delRxTimeout("hb#2.rx", "node3")
	assert.Equal(t, 15*time.Second, StaleAfter())
}
