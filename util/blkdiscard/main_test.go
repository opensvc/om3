package blkdiscard

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReadWhatIsWritten(t *testing.T) {
	for _, l := range [][]Extent{{}, {{Offset: 0, Length: 65536}, {Offset: 1 << 42, Length: 1 << 33}}} {
		var b bytes.Buffer
		require.NoError(t, Write(&b, l))
		got, err := Read(&b)
		require.NoError(t, err)
		require.Equal(t, l, got)
	}
}

// A connection lost cuts the list, at a number too.
func TestReadRefusesAListCut(t *testing.T) {
	var b bytes.Buffer
	require.NoError(t, Write(&b, []Extent{{Offset: 0, Length: 65536}, {Offset: 131072, Length: 65536}}))
	s := b.String()
	for i := 0; i < len(s)-len(lastLine)-1; i++ {
		_, err := Read(strings.NewReader(s[:i]))
		require.Error(t, err, "%q", s[:i])
	}
	_, err := Read(strings.NewReader("0 65536\n"))
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	for _, s := range []string{"-1 1", "0 0", "0 -1", "0", "a 1", "0 1 2", ""} {
		_, err := Read(strings.NewReader(s + "\nend\n"))
		require.Error(t, err, "%q", s)
	}
}

func TestDiscardRefusesAFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	require.NoError(t, os.WriteFile(p, []byte("data"), 0600))
	require.Error(t, Discard(context.Background(), p, []Extent{{Offset: 0, Length: 4}}))
	b, err := os.ReadFile(p)
	require.NoError(t, err)
	require.Equal(t, "data", string(b))
}
