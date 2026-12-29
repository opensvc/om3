package daemonapi

import (
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"

	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/drbd"
)

// A node says what its drbd configuration gives the other nodes, not itself.
func TestDRBDPeerUses(t *testing.T) {
	digest := drbd.Digest{Hosts: map[string]drbd.HostUse{
		"n3": {Minors: []int{8}, Ports: []int{7295}},
		"n1": {Minors: []int{1}, Ports: []int{7289}},
		"n2": {Minors: []int{2, 5}},
	}}
	assert.Equal(t, []api.DRBDNodeUse{
		{Node: "n2", Minors: []int{2, 5}, Ports: []int{}},
		{Node: "n3", Minors: []int{8}, Ports: []int{7295}},
	}, drbdPeerUses(digest, "n1"))
	assert.Equal(t, []api.DRBDNodeUse{}, drbdPeerUses(drbd.Digest{}, "n1"))
}

// An allocation is found until it expires, while others are added.
func TestPendingDRBDAllocationsGet(t *testing.T) {
	m := newPendingDRBDAllocationsMap()
	valid := api.DRBDAllocation{ID: uuid.New(), Minor: 1, ExpiredAt: time.Now().Add(time.Hour)}
	expired := api.DRBDAllocation{ID: uuid.New(), Minor: 2, ExpiredAt: time.Now().Add(-time.Second)}
	m.add(valid)
	m.add(expired)

	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 100 {
				m.Lock()
				m.add(api.DRBDAllocation{ID: uuid.New(), ExpiredAt: time.Now().Add(time.Hour)})
				m.Unlock()
			}
		})
	}
	for range 100 {
		a, ok := m.get(valid.ID)
		assert.True(t, ok)
		assert.Equal(t, 1, a.Minor)
	}
	wg.Wait()
	_, ok := m.get(expired.ID)
	assert.False(t, ok, "expired")
	_, ok = m.get(uuid.New())
	assert.False(t, ok, "unknown")
}
