package om

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNodeDiscard(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	require.NoError(t, os.WriteFile(p, []byte("data"), 0600))
	run := func(stdin string) error {
		cmd := newCmdNodeDiscard()
		require.True(t, cmd.Hidden)
		cmd.SetArgs([]string{p})
		cmd.SetIn(strings.NewReader(stdin))
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetErr(&bytes.Buffer{})
		return cmd.Execute()
	}
	require.NoError(t, run("end\n"))
	require.ErrorIs(t, run("0 4\n"), io.ErrUnexpectedEOF)
	require.Error(t, run("0 4\nend\n"), "no block device")
}
