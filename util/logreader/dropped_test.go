package logreader

import (
	"bytes"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/opensvc/om3/v3/core/event"
	"github.com/opensvc/om3/v3/core/streamlog"
)

// entriesReader reads the journal entries of the given times, in
// microseconds, then io.EOF.
type entriesReader struct {
	times []int
}

func (r *entriesReader) Read() (*event.Event, error) {
	if len(r.times) == 0 {
		return nil, io.EOF
	}
	us := r.times[0]
	r.times = r.times[1:]
	return &event.Event{Data: []byte(fmt.Sprintf(`{"__REALTIME_TIMESTAMP":"%d","MESSAGE":"m%d"}`, us, us))}, nil
}

func (r *entriesReader) Close() error { return nil }

// A read that ends past the entries the reader keeps shows the last ones,
// and says how many of the oldest it dropped, for the command to warn the
// output misses them rather than looking complete.
func TestCollectAndSortCountsTheDroppedEntries(t *testing.T) {
	var out bytes.Buffer
	streams := []NodeStream{
		{Node: "n1", Reader: &entriesReader{times: []int{1, 3, 5}}, Index: 0},
		{Node: "n2", Reader: &entriesReader{times: []int{2, 4}}, Index: 1},
	}
	dropped := CollectAndSortWithFormat(streams, &out, "json", false, WithMaxEntries(3))
	assert.Equal(t, 2, dropped)
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if assert.Len(t, lines, 3) {
		assert.Contains(t, lines[0], `"m3"`)
		assert.Contains(t, lines[2], `"m5"`)
	}

	out.Reset()
	streams = []NodeStream{{Node: "n1", Reader: &entriesReader{times: []int{1, 2}}, Index: 0}}
	assert.Equal(t, 0, CollectAndSortWithFormat(streams, &out, "json", false, WithMaxEntries(3)))
}

// A follow writes the oldest entry at capacity rather than dropping it: a
// backlog past the entries the reader keeps, as a window followed since an
// hour, is shown in full, its memory bounded.
func TestFollowWritesTheEntriesPastCapacity(t *testing.T) {
	const n = 30000
	times := make([]int, n)
	for i := range times {
		times[i] = i + 1
	}
	var shown atomic.Int64
	var last atomic.Int64
	count := func(e streamlog.Event, node string, streamIndex int, output io.Writer) error {
		shown.Add(1)
		if us, err := strconv.ParseInt(e.M["__REALTIME_TIMESTAMP"].(string), 10, 64); err == nil {
			if us < last.Load() {
				t.Errorf("entry %d after %d", us, last.Load())
			}
			last.Store(us)
		}
		return nil
	}
	lr := New(WithMaxEntries(10000))
	done := make(chan struct{})
	go func() {
		defer close(done)
		lr.Start([]NodeStream{{Node: "n1", Reader: &entriesReader{times: times}}}, io.Discard, count, true)
	}()
	deadline := time.Now().Add(10 * time.Second)
	for shown.Load() < n && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	lr.Stop()
	<-done
	assert.Equal(t, int64(n), shown.Load())
	assert.Equal(t, 0, lr.Dropped())
}
