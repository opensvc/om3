package command

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A command writing megabytes with no newline does not have them all kept:
// the line is handed over cut at maxLineSize, the rest of it dropped, and
// the lines after it are read as any other, the reason of the failure too.
func TestALineWithNoNewlineIsNotKeptWhole(t *testing.T) {
	const size = 4 * 1024 * 1024
	script := fmt.Sprintf(`head -c %d /dev/zero | tr '\0' a >&2; printf '\nError: x\n' >&2; exit 1`, size)
	var lines []string
	cmd := New(
		WithName("/bin/sh"),
		WithArgs([]string{"-c", script}),
		WithErrorReason(),
		WithOnStderrLine(func(s string) { lines = append(lines, s) }),
	)
	require.Error(t, cmd.Run())
	assert.Equal(t, "x", cmd.ErrorReason())
	require.Len(t, lines, 2)
	assert.Equal(t, strings.Repeat("a", maxLineSize), lines[0], "the long line is cut")
	assert.Equal(t, "Error: x", lines[1])
	assert.LessOrEqual(t, cap(cmd.stderrWriter.partial), 2*maxLineSize, "what is kept of a line is bounded")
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
			w := &lineWriter{onLine: func(s string) { lines = append(lines, s) }, collect: &collected}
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
