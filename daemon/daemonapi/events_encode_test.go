package daemonapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/event"
	"github.com/opensvc/om3/v3/core/event/sseevent"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/pubsub"
)

// flushRecorder is a response writer that flushes, and keeps what is
// written when keep is set.
type flushRecorder struct {
	bytes.Buffer
	keep bool
}

func (t *flushRecorder) Header() http.Header { return http.Header{} }
func (t *flushRecorder) WriteHeader(int)     {}
func (t *flushRecorder) Flush()              {}
func (t *flushRecorder) Write(b []byte) (int, error) {
	if t.keep {
		return t.Buffer.Write(b)
	}
	return len(b), nil
}

func capturedEvents(tb testing.TB) []any {
	dir := filepath.Join("testdata", "events")
	var is msgbus.InstanceStatusUpdated
	b, err := os.ReadFile(filepath.Join(dir, "InstanceStatusUpdated.json"))
	require.NoError(tb, err)
	require.NoError(tb, json.Unmarshal(b, &is))
	var os_ msgbus.ObjectStatusUpdated
	b, err = os.ReadFile(filepath.Join(dir, "ObjectStatusUpdated.json"))
	require.NoError(tb, err)
	require.NoError(tb, json.Unmarshal(b, &os_))
	return []any{&is, &os_}
}

// unmarshalable is an event whose data does not marshal.
type unmarshalable struct {
	pubsub.Msg
	C chan int `json:"c"`
}

func (unmarshalable) Kind() string { return "Unmarshalable" }

// rawEvent is an event that gives its data itself.
type rawEvent struct {
	pubsub.Msg
	data []byte
}

func (rawEvent) Kind() string    { return "Raw" }
func (t rawEvent) Bytes() []byte { return t.data }

// The frame of an event is the one the event writer of the sse package
// writes of event.ToEvent, byte for byte.
func TestTheEncodedFrameIsTheOneOfTheEventWriter(t *testing.T) {
	msgs := append(capturedEvents(t),
		&msgbus.WatchDog{Bus: "daemon"},
		&msgbus.ClientSubscribed{Time: time.Unix(2, 0), Name: "line1\nline2 <&>"},
		&unmarshalable{},
		&rawEvent{data: []byte("{\n\"a\": 1\n}")},
		&rawEvent{},
		// a large one, then small ones again
		&msgbus.ClientSubscribed{Time: time.Unix(3, 0), Name: string(bytes.Repeat([]byte("x"), 2*maxKeptFrame))},
		&msgbus.WatchDog{Bus: "daemon"},
		&msgbus.ClientSubscribed{Time: time.Unix(1, 0), Name: "x"},
	)
	want := &flushRecorder{keep: true}
	got := &flushRecorder{keep: true}
	sse := sseevent.NewWriter(want)
	w := newEventsWriter(got)
	for id, msg := range msgs {
		ev := event.ToEvent(msg, uint64(id))
		require.NotNil(t, ev)
		_, err := sse.Write(ev)
		require.NoError(t, err)

		kind, data, ok := w.Encode(msg, uint64(id))
		require.True(t, ok)
		assert.Equal(t, ev.Kind, kind)
		assert.Equal(t, string(ev.Data), string(data), "the data the data filters read")
		require.NoError(t, w.WriteEncoded())
		require.Equal(t, want.String(), got.String(), "event %d %s", id, kind)
	}
	// what is no event has no frame
	_, _, ok := w.Encode("not an event", 0)
	assert.False(t, ok)

	// and the reader of the sse package reads the events back
	r := sseevent.NewReadCloser(nopCloser{bytes.NewReader(got.Bytes())})
	for id, msg := range msgs {
		ev, err := r.Read()
		require.NoError(t, err)
		assert.Equal(t, uint64(id), ev.ID)
		assert.Equal(t, msg.(event.Kinder).Kind(), ev.Kind)
	}
}

type nopCloser struct{ *bytes.Reader }

func (nopCloser) Close() error { return nil }

func BenchmarkEventWriteToEvent(b *testing.B) {
	msgs := capturedEvents(b)
	w := newEventsWriter(&flushRecorder{})
	b.ReportAllocs()
	b.ResetTimer()
	var id uint64
	for b.Loop() {
		for _, msg := range msgs {
			id++
			if err := w.Write(event.ToEvent(msg, id)); err != nil {
				b.Fatal(err)
			}
		}
	}
}

func BenchmarkEventWriteEncoded(b *testing.B) {
	msgs := capturedEvents(b)
	w := newEventsWriter(&flushRecorder{})
	b.ReportAllocs()
	b.ResetTimer()
	var id uint64
	for b.Loop() {
		for _, msg := range msgs {
			id++
			if _, _, ok := w.Encode(msg, id); !ok {
				b.Fatal("not an event")
			}
			if err := w.WriteEncoded(); err != nil {
				b.Fatal(err)
			}
		}
	}
}
