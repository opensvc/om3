package logreader

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/opensvc/om3/v3/core/event"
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
