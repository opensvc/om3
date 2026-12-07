package daemonenv

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/opensvc/om3/v3/core/rawconfig"
)

// The user socket of an agent run under a root path, as the daemon of a
// test, is under that root: the run directory is not, and a test daemon
// started as root on a node removed the user socket of the daemon of the
// node as it started, and again as it stopped.
func TestTheUserSocketOfAnAgentUnderARootPathIsUnderIt(t *testing.T) {
	root := t.TempDir()
	defer rawconfig.ReloadForTest(root)()
	p := HTTPUserUnixFile()
	assert.True(t, strings.HasPrefix(p, root+string(filepath.Separator)), "%s is not under %s", p, root)
	assert.NotEqual(t, filepath.Dir(HTTPUnixFile()), filepath.Dir(p), "the user socket has a directory of its own")
}

// The user socket of an agent installed in the system directories is in
// the directory beside the run directory, /run/opensvc-ux.
func TestTheUserSocketOfAnAgentIsBesideTheRunDirectory(t *testing.T) {
	defer rawconfig.ReloadForTest("")()
	assert.Equal(t, filepath.Join(rawconfig.Paths.Run+"-ux", HTTPUnixFileBasename), HTTPUserUnixFile())
}
