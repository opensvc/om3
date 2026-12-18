package resappforking

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/actionrollback"
	"github.com/opensvc/om3/v3/drivers/resapp"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/executable"
)

// A process the start script left in the background, with no redirection of
// its outputs, writes to them once the start returned: the pipes have no
// reader left, its writes fail, and it runs on.
func TestStartLeavesAProcessWritingToItsOutputsRunning(t *testing.T) {
	testhelper.SetExecutable(t, "../..")
	defer executable.Unset()
	td, cleanup := prepareConfig(t)
	defer cleanup()
	sleepFor := fmt.Sprintf("1000.%d%d", os.Getpid(), time.Now().UnixNano()%100000)
	pattern := "^/usr/bin/sleep " + strings.ReplaceAll(sleepFor, ".", "\\.") + "$"
	t.Cleanup(func() { _ = exec.Command("pkill", "-KILL", "-f", pattern).Run() })
	path := filepath.Join(td, "start.sh")
	// The daemon writes on both outputs a second after the start, then
	// runs on as the sleep.
	script := fmt.Sprintf("#!/bin/sh\necho starting\n(sleep 1; echo late; echo late >&2; exec /usr/bin/sleep %s) &\nexit 0\n", sleepFor)
	require.NoError(t, os.WriteFile(path, []byte(script), 0o755))
	app := WithLoggerAndPgApp(T{resapp.T{StartCmd: path}})
	ctx := actionrollback.NewContext(context.Background())
	begin := time.Now()
	require.NoError(t, app.Start(ctx))
	assert.Less(t, time.Since(begin), time.Second)
	time.Sleep(2 * time.Second)
	assert.NoError(t, exec.Command("pgrep", "-f", pattern).Run(), "the process that wrote to its outputs after the start runs on")
}
