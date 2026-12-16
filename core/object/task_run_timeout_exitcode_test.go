package object_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/testhelper"
)

// A host task whose run times out failed, whatever its command exits with
// on the SIGTERM of the timeout: a command that handles it and exits 0 did
// not end its work, and the run is recorded as one that was killed, as the
// run of a container task that timed out is.
func TestAHostTaskThatTimesOutFailedWhateverItsCommandExitsWith(t *testing.T) {
	// The command is a script, run as it is: a command line the shell has
	// to read is run by a /bin/sh that SIGTERM ends.
	cases := map[string]string{
		"exits 0 on SIGTERM":  "trap 'exit 0' TERM\n/bin/sleep 30 &\nwait\n",
		"exits 3 on SIGTERM":  "trap 'exit 3' TERM\n/bin/sleep 30 &\nwait\n",
		"is ended by SIGTERM": "exec /bin/sleep 30\n",
	}
	i := 0
	for name, script := range cases {
		i++
		t.Run(name, func(t *testing.T) {
			cmd := filepath.Join(t.TempDir(), "run.sh")
			require.NoError(t, os.WriteFile(cmd, []byte("#!/bin/sh\n"+script), 0755))
			testhelper.Setup(t)
			p, err := naming.ParsePath(fmt.Sprintf("timeout/svc/exitcode%d", i))
			require.NoError(t, err)
			o, err := object.NewSvc(p, object.WithConfigData([]byte(`
[task#1]
type = host
command = `+cmd+`
timeout = 1s
check = last_run
`)))
			require.NoError(t, err)
			began := time.Now()
			err = o.Run(context.Background())
			assert.Less(t, time.Since(began), 5*time.Second, "the run ended at its timeout")
			assert.Error(t, err, "the run timed out")
			r := o.ResourceByID("task#1")
			require.NotNil(t, r)
			info := r.(resource.StatusInfoer).StatusInfo(context.Background())
			exitCode, ok := info["last_run_exitcode"]
			require.True(t, ok, "the run is recorded")
			assert.Equal(t, 128+int(syscall.SIGKILL), exitCode, "as a run that was killed")
		})
	}
}
