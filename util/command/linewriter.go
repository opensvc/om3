package command

import (
	"bytes"
	"io"
	"sync"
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
}

// ReadFrom copies r into the writer until its end, and tells it ended.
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
