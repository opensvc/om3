package daemonapi

import (
	"errors"
	"net/http"
	"os"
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
}

func newEventsWriter(w http.ResponseWriter) *eventsWriter {
	return &eventsWriter{
		rc:  http.NewResponseController(w),
		sse: sseevent.NewWriter(w),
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
