package command

import (
	"bytes"
	"errors"
	"io"
	"os"
	"sync"
	"syscall"
	"time"
)

// maxLineSize is the longest line this package logs or reads the reason of a
// failure from, and the longest a lineWriter with no handler of the caller
// keeps. What a command writes past it before a newline is dropped from the
// line, so that a command writing no newline is not a command whose output is
// all kept in memory.
const maxLineSize = 64 * 1024

// cutLine returns the line cut at maxLineSize.
func cutLine(s string) string {
	if len(s) > maxLineSize {
		return s[:maxLineSize]
	}
	return s
}

// lineWriter turns the bytes a command writes into the lines its reader was
// promised, and keeps them if asked to.
//
// It is an io.Writer rather than a goroutine reading a pipe, because that is
// what lets os/exec own the copying: exec.Cmd creates the pipe, copies from it
// in a goroutine of its own, and waits for that goroutine in Wait, bounded by
// WaitDelay. A pipe this package reads itself is a pipe nothing bounds, and a
// command leaving an orphan holding the write end is then waited for for ever.
//
// With a max, a line is handed over cut at max, as soon as it is that long.
// With none the lines are handed over whole, whatever their length: the
// writer of a caller reading the lines itself, a journal entry in json as any
// other, which a cut would make unreadable. What is kept in collect is never
// cut either: it is the output the caller asked for.
type lineWriter struct {
	mu      sync.Mutex
	partial []byte
	// max is the longest line handed over, 0 for no limit.
	max int
	// skip is set once the line being written was handed over cut, until
	// its newline: the bytes in between are not kept.
	skip    bool
	onLine  func(string)
	collect *[]byte

	// copied, when set, is closed once the copy of the output of the
	// command into the writer ended, see ReadFrom, by copiedOnce.
	copied     chan struct{}
	copiedOnce sync.Once

	// src is the pipe ReadFrom copies, when its read can be ended, and
	// ending is set once the copy was told to end, see endCopy: both
	// with srcMu held.
	srcMu  sync.Mutex
	src    endableReader
	ending bool
}

// endableReader is a pipe whose pending read can be ended, and what it
// holds read with no wait: the *os.File os/exec copies the output of a
// command from.
type endableReader interface {
	SetReadDeadline(time.Time) error
	SyscallConn() (syscall.RawConn, error)
}

// endCopy tells the copy of the output of the command to end with what the
// pipe holds, rather than at its end, which a process holding it open never
// gives: what the command wrote before it exited is in the pipe, and is
// read with no wait. It says false if the copy can not be ended.
func (t *lineWriter) endCopy() bool {
	t.srcMu.Lock()
	defer t.srcMu.Unlock()
	t.ending = true
	if t.src == nil {
		// The copy did not begin: it ends as it does.
		return true
	}
	return t.src.SetReadDeadline(time.Now()) == nil
}

// copyFrom notes the reader the copy begins on, and says if the copy was
// told to end already.
func (t *lineWriter) copyFrom(r io.Reader) bool {
	t.srcMu.Lock()
	defer t.srcMu.Unlock()
	if src, ok := r.(endableReader); ok {
		t.src = src
	}
	return t.ending
}

// copyIsEnding says if the copy was told to end.
func (t *lineWriter) copyIsEnding() bool {
	t.srcMu.Lock()
	defer t.srcMu.Unlock()
	return t.ending
}

// readHeld copies what the pipe holds into the writer, with no wait, and
// returns the bytes read.
func (t *lineWriter) readHeld(r io.Reader, buf []byte) int64 {
	src, ok := r.(endableReader)
	if !ok {
		return 0
	}
	// The deadline that ended the read would end this one too.
	if err := src.SetReadDeadline(time.Time{}); err != nil {
		return 0
	}
	rc, err := src.SyscallConn()
	if err != nil {
		return 0
	}
	var n int64
	for {
		var (
			nr      int
			readErr error
		)
		// The pipe does not block: a read of an empty one fails, and
		// is not tried again.
		err := rc.Read(func(fd uintptr) bool {
			for {
				nr, readErr = syscall.Read(int(fd), buf)
				if readErr != syscall.EINTR {
					return true
				}
			}
		})
		if err != nil || readErr != nil || nr <= 0 {
			return n
		}
		_, _ = t.Write(buf[:nr])
		n += int64(nr)
	}
}

// ReadFrom copies r into the writer until its end, or until the copy is told
// to end, see endCopy, and tells it ended.
//
// os/exec copies the pipe of the command into the writer with io.Copy, in a
// goroutine of its own, and io.Copy hands the copy over to a writer that is
// an io.ReaderFrom: this is that copy, the same, plus the word that it
// ended, which Wait gives only once the command is waited. The wait of a
// process group needs it before, see waitInGroup.
func (t *lineWriter) ReadFrom(r io.Reader) (int64, error) {
	if t.copied != nil {
		defer t.copiedOnce.Do(func() { close(t.copied) })
	}
	var n int64
	buf := make([]byte, 32*1024)
	if t.copyFrom(r) {
		if _, ok := r.(endableReader); ok {
			return t.readHeld(r, buf), nil
		}
	}
	for {
		nr, err := r.Read(buf)
		if nr > 0 {
			_, _ = t.Write(buf[:nr])
			n += int64(nr)
		}
		if err == io.EOF {
			return n, nil
		}
		if err != nil {
			if errors.Is(err, os.ErrDeadlineExceeded) && t.copyIsEnding() {
				return n + t.readHeld(r, buf), nil
			}
			return n, err
		}
	}
}

func (t *lineWriter) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.collect != nil {
		*t.collect = append(*t.collect, p...)
	}
	n := len(p)
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		b := p
		if i >= 0 {
			b = p[:i]
		}
		if !t.skip {
			if room := t.max - len(t.partial); t.max > 0 && len(b) > room {
				t.partial = append(t.partial, b[:room]...)
				t.line(t.partial)
				t.partial = t.partial[:0]
				t.skip = true
			} else {
				t.partial = append(t.partial, b...)
			}
		}
		if i < 0 {
			break
		}
		if !t.skip {
			t.line(t.partial)
			t.partial = t.partial[:0]
		}
		t.skip = false
		p = p[i+1:]
	}
	return n, nil
}

// Close hands over what the command wrote after its last newline, which is a
// line like any other to whoever is reading them.
func (t *lineWriter) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.partial) > 0 {
		t.line(t.partial)
		t.partial = nil
	}
	return nil
}

func (t *lineWriter) line(b []byte) {
	if t.onLine != nil {
		t.onLine(string(b))
	}
}
