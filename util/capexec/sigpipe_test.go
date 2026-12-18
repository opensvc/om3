package capexec

import (
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestMain runs ignoreSIGPIPE then the command of the arguments, as Exec
// does, when the test program is run as that helper, the value of the
// helper variable telling whether IgnoreSIGPIPE is set.
func TestMain(m *testing.M) {
	v, ok := os.LookupEnv("OPENSVC_TEST_IGNORE_SIGPIPE_HELPER")
	if !ok {
		os.Exit(m.Run())
	}
	_ = os.Unsetenv("OPENSVC_TEST_IGNORE_SIGPIPE_HELPER")
	ignore := v == "ignore"
	T{IgnoreSIGPIPE: &ignore}.ignoreSIGPIPE()
	_ = syscall.Exec(os.Args[1], os.Args[1:], os.Environ())
	os.Exit(99)
}

// A command run with IgnoreSIGPIPE set has SIGPIPE ignored; one run
// without has the signal as it was.
func TestIgnoreSIGPIPE(t *testing.T) {
	if _, err := os.Stat("/proc/self/status"); err != nil {
		t.Skip("no /proc/self/status")
	}
	self, err := os.Executable()
	require.NoError(t, err)
	// SigIgn of /proc/self/status, the SIGPIPE bit being 0x1000.
	run := func(helper string) bool {
		cmd := exec.Command(self, "/bin/sh", "-c", "grep SigIgn /proc/self/status")
		cmd.Env = append(os.Environ(), "OPENSVC_TEST_IGNORE_SIGPIPE_HELPER="+helper)
		b, err := cmd.CombinedOutput()
		require.NoError(t, err, string(b))
		fields := strings.Fields(string(b))
		require.Len(t, fields, 2, string(b))
		mask := fields[1]
		return strings.ContainsAny(mask[len(mask)-4:len(mask)-3], "13579bdf")
	}
	assert.True(t, run("ignore"), "SIGPIPE is ignored in the command")
	assert.False(t, run("keep"), "SIGPIPE is not ignored with IgnoreSIGPIPE unset")
}

// The flag is passed to om exec when set, and only then.
func TestIgnoreSIGPIPEArgv(t *testing.T) {
	yes, no := true, false
	assert.Equal(t, []string{"--ignore-sigpipe"}, T{IgnoreSIGPIPE: &yes}.Argv())
	assert.Empty(t, T{IgnoreSIGPIPE: &no}.Argv())
}
