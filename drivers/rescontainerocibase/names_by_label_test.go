package rescontainerocibase

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The containers of a label are listed running or not, and the running ones
// are those the engine says running or paused, as inspect says of both.
func TestTheContainersOfALabelAreListed(t *testing.T) {
	// The engine is a script printing its arguments, one per line: they
	// come back as the names.
	bin := filepath.Join(t.TempDir(), "engine")
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\"\n"), 0755))
	e := &Executor{bin: bin}

	args, err := e.NamesByLabel(context.Background(), "com.opensvc.id=x")
	require.NoError(t, err)
	assert.Equal(t, []string{"container", "ls", "--all", "--filter", "label=com.opensvc.id=x", "--format", "{{.Names}}"}, args)

	args, err = e.RunningNamesByLabel(context.Background(), "com.opensvc.id=x")
	require.NoError(t, err)
	assert.Equal(t, []string{
		"container", "ls", "--all",
		"--filter", "label=com.opensvc.id=x",
		"--filter", "status=running",
		"--filter", "status=paused",
		"--format", "{{.Names}}",
	}, args)
}
