package command

import (
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// io.Copy, as os/exec copies the output of a command, hands the copy over
// to the writer, which tells once it ended, and reads the same lines.
func TestTheLineWriterTellsTheEndOfTheCopy(t *testing.T) {
	var lines []string
	w := &lineWriter{
		copied: make(chan struct{}),
		onLine: func(s string) { lines = append(lines, s) },
	}
	// A pipe is no io.WriterTo that would copy by itself: neither is
	// this reader.
	n, err := io.Copy(w, iotest.HalfReader(strings.NewReader("one\ntwo\nthr")))
	require.NoError(t, err)
	assert.Equal(t, int64(11), n)
	select {
	case <-w.copied:
	default:
		assert.Fail(t, "the end of the copy is not told")
	}
	require.NoError(t, w.Close())
	assert.Equal(t, []string{"one", "two", "thr"}, lines)
}

// A copy ended by an error of the reader, as the pipe closed at the end of
// the wait delay, is told ended too, and what was read before is kept.
func TestTheLineWriterTellsTheEndOfACopyThatFailed(t *testing.T) {
	var out []byte
	w := &lineWriter{copied: make(chan struct{}), collect: &out}
	failure := errors.New("closed")
	r := io.MultiReader(strings.NewReader("one\n"), iotest.ErrReader(failure))
	_, err := io.Copy(w, r)
	assert.ErrorIs(t, err, failure)
	select {
	case <-w.copied:
	default:
		assert.Fail(t, "the end of the copy is not told")
	}
	assert.Equal(t, "one\n", string(out))
}
