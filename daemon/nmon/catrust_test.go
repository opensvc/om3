package nmon

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/plog"
)

// A ca marker there but unreadable, which the listener takes as a ca new,
// is an issue at once: there is no time to wait an hour from.
func TestCATrustIssueOfAnUnreadableMarker(t *testing.T) {
	testhelper.Setup(t)
	m := &Manager{localhost: "node1", log: plog.NewDefaultLogger()}
	assert.Empty(t, m.caTrustIssue(time.Now()), "no marker")

	p := filepath.Join(rawconfig.NodeVarDir(), "ca_bootstrapped")
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte("garbage"), 0o600))
	assert.Contains(t, m.caTrustIssue(time.Now()), "says its ca new")
}
