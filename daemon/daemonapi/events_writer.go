package daemonapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/opensvc/om3/v3/core/event"
	"github.com/opensvc/om3/v3/core/event/sseevent"
	"github.com/opensvc/om3/v3/util/plog"
)

// eventsWriteTimeout bounds each write of an events stream: a client that
// takes nothing of a write within it is not reading the stream anymore, and
// the write fails. Without it the handler waited for the TCP timeout of the
// connection, minutes, its subscription already stopped by the bus.
var eventsWriteTimeout = 10 * time.Second

// eventsWriter writes the events of a stream and flushes them, each write
// within eventsWriteTimeout.
type eventsWriter struct {
	rc  *http.ResponseController
	sse *sseevent.Writer
	w   http.ResponseWriter

	// frame is the event being written, as the stream carries it, and
	// enc encodes into it. A message was marshalled to a buffer of its
	// own, copied to the event, and copied again, twice, to its frame.
	frame bytes.Buffer
	enc   *json.Encoder
}

// maxKeptFrame is the size of the frame buffer past which it is not kept
// for the next event: the node data of a replay must not stay allocated for
// the life of the stream.
const maxKeptFrame = 256 << 10

// Encode makes the frame of the bus message i, as the event id, and returns
// its kind and its data, as event.ToEvent does. The frame is the one Write
// of the event writes: "event: <kind>\nid: <id>\ndata: <data>\n\n". The data
// is valid until the next Encode, and ok is false for what is not an event.
func (t *eventsWriter) Encode(i any, id uint64) (kind string, data []byte, ok bool) {
	o, isKinder := i.(event.Kinder)
	if !isKinder {
		return "", nil, false
	}
	kind = o.Kind()
	if t.frame.Cap() > maxKeptFrame {
		t.frame = bytes.Buffer{}
		t.enc = nil
	}
	if t.enc == nil {
		t.enc = json.NewEncoder(&t.frame)
	}
	t.frame.Reset()
	t.frame.WriteString("event: ")
	t.frame.WriteString(kind)
	t.frame.WriteString("\nid: ")
	t.frame.Write(strconv.AppendUint(t.frame.AvailableBuffer(), id, 10))
	if b, isByter := i.(event.Byter); isByter {
		if data = b.Bytes(); len(data) > 0 {
			t.frame.WriteString("\ndata: ")
			t.frame.Write(bytes.ReplaceAll(data, []byte{'\n'}, []byte("\ndata: ")))
		}
		t.frame.WriteString("\n\n")
		return kind, data, true
	}
	head := t.frame.Len()
	t.frame.WriteString("\ndata: ")
	start := t.frame.Len()
	// The encoder writes what json.Marshal returns, which holds no
	// newline, then a newline, and nothing on error.
	if err := t.enc.Encode(i); err != nil {
		t.frame.Truncate(head)
		t.frame.WriteString("\n\n")
		return kind, nil, true
	}
	t.frame.WriteByte('\n')
	return kind, t.frame.Bytes()[start : t.frame.Len()-2], true
}

// WriteEncoded writes and flushes the frame Encode made.
func (t *eventsWriter) WriteEncoded() error {
	return t.within(func() error {
		if _, err := t.w.Write(t.frame.Bytes()); err != nil {
			return err
		}
		return t.rc.Flush()
	})
}

func newEventsWriter(w http.ResponseWriter) *eventsWriter {
	return &eventsWriter{
		rc:  http.NewResponseController(w),
		sse: sseevent.NewWriter(w),
		w:   w,
	}
}

// within runs fn under the write deadline, cleared after it: an HTTP/2
// stream is reset when its deadline passes, even with no write pending, so
// an idle stream must not keep one.
func (t *eventsWriter) within(fn func() error) error {
	if err := t.rc.SetWriteDeadline(time.Now().Add(eventsWriteTimeout)); err == nil {
		defer func() { _ = t.rc.SetWriteDeadline(time.Time{}) }()
	} else if !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	return fn()
}

// Flush sends what is written, as the response headers.
func (t *eventsWriter) Flush() error {
	return t.within(t.rc.Flush)
}

// Write writes and flushes ev.
func (t *eventsWriter) Write(ev *event.Event) error {
	return t.within(func() error {
		if _, err := t.sse.Write(ev); err != nil {
			return err
		}
		return t.rc.Flush()
	})
}

// isWriteTimeout tells whether err is the write deadline of the stream.
func isWriteTimeout(err error) bool {
	return errors.Is(err, os.ErrDeadlineExceeded)
}

// logEventWrite logs a failed write of an events stream: the client gone,
// or not reading within eventsWriteTimeout.
func logEventWrite(log *plog.Logger, err error) {
	if isWriteTimeout(err) {
		log.Infof("end the stream: its client took nothing of a write within %s", eventsWriteTimeout)
		return
	}
	log.Tracef("event write: %s", err)
}
