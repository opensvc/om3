package command

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A command writing megabytes with no newline, read for the reason it failed
// only, does not have them all kept: the line is cut at maxLineSize, the rest
// of it dropped, and the lines after it are read as any other, the reason of
// the failure too.
func TestALineWithNoNewlineIsNotKeptWhole(t *testing.T) {
	const size = 4 * 1024 * 1024
	script := fmt.Sprintf(`head -c %d /dev/zero | tr '\0' a >&2; printf '\nError: x\n' >&2; exit 1`, size)
	cmd := New(
		WithName("/bin/sh"),
		WithArgs([]string{"-c", script}),
		WithErrorReason(),
	)
	require.Error(t, cmd.Run())
	assert.Equal(t, "x", cmd.ErrorReason())
	assert.LessOrEqual(t, cap(cmd.stderrWriter.partial), 2*maxLineSize, "what is kept of a line is bounded")
}

// A line handler of the caller is given its lines whole, whatever their
// length: a journal entry in json longer than maxLineSize is still one.
func TestALineHandlerIsGivenItsLinesWhole(t *testing.T) {
	const size = 1024 * 1024
	script := fmt.Sprintf(`printf '{"MESSAGE":"'; head -c %d /dev/zero | tr '\0' a; printf '"}\n{"MESSAGE":"b"}\n'`, size)
	var entries []map[string]string
	cmd := New(
		WithName("/bin/sh"),
		WithArgs([]string{"-c", script}),
		WithOnStdoutLine(func(s string) {
			var entry map[string]string
			if assert.NoError(t, json.Unmarshal([]byte(s), &entry)) {
				entries = append(entries, entry)
			}
		}),
	)
	require.NoError(t, cmd.Run())
	require.Len(t, entries, 2)
	assert.Len(t, entries[0]["MESSAGE"], size)
	assert.Equal(t, "b", entries[1]["MESSAGE"])
}

// The reason of a failure is read from a line cut at maxLineSize, the stderr
// handler of the caller still given the line whole.
func TestTheErrorReasonIsCutWhereTheHandlerLineIsNot(t *testing.T) {
	const size = 1024 * 1024
	script := fmt.Sprintf(`printf 'Error: ' >&2; head -c %d /dev/zero | tr '\0' a >&2; exit 1`, size)
	var lines []string
	cmd := New(
		WithName("/bin/sh"),
		WithArgs([]string{"-c", script}),
		WithErrorReason(),
		WithOnStderrLine(func(s string) { lines = append(lines, s) }),
	)
	require.Error(t, cmd.Run())
	require.Len(t, lines, 1)
	assert.Len(t, lines[0], len("Error: ")+size)
	assert.Equal(t, strings.Repeat("a", maxLineSize-len("Error: ")), cmd.ErrorReason())
}

// The output a caller asked buffered is the output of the command, whatever
// the length of its lines.
func TestABufferedOutputIsNotCutAtTheLongestLine(t *testing.T) {
	const size = 4 * 1024 * 1024
	script := fmt.Sprintf(`head -c %d /dev/zero | tr '\0' a; head -c %d /dev/zero | tr '\0' b >&2`, size, size)
	cmd := New(
		WithName("/bin/sh"),
		WithArgs([]string{"-c", script}),
		WithBufferedStdout(),
		WithBufferedStderr(),
	)
	require.NoError(t, cmd.Run())
	assert.Len(t, cmd.Stdout(), size)
	assert.Len(t, cmd.Stderr(), size)
}

func TestLineWriter(t *testing.T) {
	long := strings.Repeat("a", maxLineSize)
	cases := map[string]struct {
		writes []string
		lines  []string
	}{
		"lines":                       {[]string{"a\nb\n"}, []string{"a", "b"}},
		"a line in several writes":    {[]string{"a", "b", "\nc\n"}, []string{"ab", "c"}},
		"empty lines":                 {[]string{"\n\na\n"}, []string{"", "", "a"}},
		"no last newline":             {[]string{"a\nb"}, []string{"a", "b"}},
		"the longest line":            {[]string{long + "\nb\n"}, []string{long, "b"}},
		"a longer line":               {[]string{long + "zz\nb\n"}, []string{long, "b"}},
		"a longer line, in writes":    {[]string{long[:10], long[10:], "zz", "zz\n", "b\n"}, []string{long, "b"}},
		"a longer line, no newline":   {[]string{long, "zz"}, []string{long}},
		"a longer line, then nothing": {[]string{long + "zz\n"}, []string{long}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			var lines []string
			var collected []byte
			w := &lineWriter{max: maxLineSize, onLine: func(s string) { lines = append(lines, s) }, collect: &collected}
			for _, s := range c.writes {
				n, err := w.Write([]byte(s))
				require.NoError(t, err)
				require.Equal(t, len(s), n)
			}
			require.NoError(t, w.Close())
			assert.Equal(t, c.lines, lines)
			assert.Equal(t, strings.Join(c.writes, ""), string(collected), "what is collected is not cut")
		})
	}
}

// With no max, a line is handed over whole, whatever its length.
func TestLineWriterWithNoMax(t *testing.T) {
	long := strings.Repeat("a", 3*maxLineSize)
	var lines []string
	w := &lineWriter{onLine: func(s string) { lines = append(lines, s) }}
	for _, s := range []string{long[:maxLineSize], long[maxLineSize:], "\nb\n", long} {
		_, err := w.Write([]byte(s))
		require.NoError(t, err)
	}
	require.NoError(t, w.Close())
	assert.Equal(t, []string{long, "b", long}, lines)
}
