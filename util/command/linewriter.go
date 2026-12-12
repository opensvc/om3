package command

import (
	"bytes"
	"sync"
)

// maxLineSize is the longest line a lineWriter hands over. What a command
// writes past it before a newline is dropped from the line, so that a command
// writing no newline is not a command whose output is all kept in memory.
const maxLineSize = 64 * 1024

// lineWriter turns the bytes a command writes into the lines its reader was
// promised, and keeps them if asked to.
//
// It is an io.Writer rather than a goroutine reading a pipe, because that is
// what lets os/exec own the copying: exec.Cmd creates the pipe, copies from it
// in a goroutine of its own, and waits for that goroutine in Wait, bounded by
// WaitDelay. A pipe this package reads itself is a pipe nothing bounds, and a
// command leaving an orphan holding the write end is then waited for for ever.
//
// A line is handed over cut at maxLineSize, as soon as it is that long. What
// is kept in collect is never cut: it is the output the caller asked for.
type lineWriter struct {
	mu      sync.Mutex
	partial []byte
	// skip is set once the line being written was handed over cut, until
	// its newline: the bytes in between are not kept.
	skip    bool
	onLine  func(string)
	collect *[]byte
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
			if room := maxLineSize - len(t.partial); len(b) > room {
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
