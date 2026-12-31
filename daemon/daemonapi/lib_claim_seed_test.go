package daemonapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/pool"
	"github.com/opensvc/om3/v3/daemon/api"
)

// The grant seeded for a volume is all a peer says it takes of a pool, when it
// is more than this node knows: the claims of the others are then weighed with
// it, until this node reads the same.
func TestSeedPoolGrants(t *testing.T) {
	prev := poolClaimGrants
	t.Cleanup(func() { poolClaimGrants = prev })
	volume := func(poolName string, size int64, charges map[string]int64) *api.PoolVolume {
		item := api.PoolVolume{Path: "ns1/vol/v1", Pool: poolName, Size: size}
		if charges != nil {
			item.Charges = &charges
		}
		return &item
	}
	for name, c := range map[string]struct {
		local, peer *api.PoolVolume

		// expected is what the seeded grants count the volume for, by
		// pool, with nothing known here.
		expected map[string]int64
	}{
		"a volume not known here": {
			peer:     volume("p", 10, map[string]int64{"q": 2}),
			expected: map[string]int64{"p": 10, "q": 2},
		},
		"a volume charged on its own pool": {
			peer:     volume("p", 10, map[string]int64{"p": 5}),
			expected: map[string]int64{"p": 15},
		},
		"a volume charged on its own pool, the size known": {
			local:    volume("p", 10, nil),
			peer:     volume("p", 10, map[string]int64{"p": 5}),
			expected: map[string]int64{"p": 15},
		},
		"a volume charged on its own pool for more than its size": {
			peer:     volume("p", 2, map[string]int64{"p": 3, "q": 1}),
			expected: map[string]int64{"p": 5, "q": 1},
		},
		"a volume known in another pool, larger": {
			local:    volume("q", 10, nil),
			peer:     volume("p", 8, nil),
			expected: map[string]int64{"p": 8},
		},
		"a volume known as the peer does": {
			local: volume("p", 10, map[string]int64{"q": 2}),
			peer:  volume("p", 10, map[string]int64{"q": 2}),
		},
		"a volume known larger": {
			local: volume("p", 12, map[string]int64{"q": 3}),
			peer:  volume("p", 10, map[string]int64{"q": 2}),
		},
	} {
		t.Run(name, func(t *testing.T) {
			poolClaimGrants = pool.NewGrants(time.Minute)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(api.PoolVolumeList{Kind: "PoolVolumeList", Items: api.PoolVolumeItems{*c.peer}})
			}))
			defer srv.Close()
			peer, err := api.NewClientWithResponses(srv.URL)
			require.NoError(t, err)
			local := make(map[string]map[string]int64)
			if c.local != nil {
				local[c.local.Path] = takenOfPools(*c.local)
			}
			ctx, _ := configRequest(http.MethodPost, "/", "", nil)
			now := time.Now()
			n, err := (&DaemonAPI{}).seedPoolGrants(ctx, &client.T{ClientWithResponses: peer}, local, now)
			require.NoError(t, err)
			assert.Equal(t, len(c.expected), n)

			// Another volume may claim up to the limit, and no more.
			const limit = 20
			for _, poolName := range []string{"p", "q"} {
				left := limit - c.expected[poolName]
				ok, why := poolClaimGrants.Probe("ns1", poolName, "ns1/vol/v2", left, limit, nil, now)
				assert.True(t, ok, "%s: %s", poolName, why)
				ok, _ = poolClaimGrants.Probe("ns1", poolName, "ns1/vol/v2", left+1, limit, nil, now)
				assert.False(t, ok, "%s: %d more than the limit leaves", poolName, left+1)
			}
		})
	}
}
