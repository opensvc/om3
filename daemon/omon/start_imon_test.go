package omon

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/util/plog"
)

// The instance monitor not started, its object status having no scope yet,
// returns a cancel function its callers can call: they call it on the error.
func TestStartInstanceMonitorWithNoScopeReturnsACallableCancel(t *testing.T) {
	m := &Manager{log: plog.NewDefaultLogger()}
	cancel, err := m.startInstanceMonitor([]string{"n1"})
	require.Error(t, err)
	require.NotNil(t, cancel)
	assert.NotPanics(t, func() { cancel() })
}
