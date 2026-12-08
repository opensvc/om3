package rescontainerkvm

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/capabilities"
)

// A probe asking libvirtd that does not answer by the deadline keeps the
// capability as the previous scan found it, present or absent, where it
// held the scan, and the daemon start, as long as libvirtd hung. A probe
// answering in time is believed.
func TestProbeLibvirtKeepsTheCapabilityOfThePreviousScanWhenLibvirtdDoesNotAnswer(t *testing.T) {
	testhelper.Setup(t)
	capabilities.Register(func(context.Context) ([]string, error) { return []string{"test.kept"}, nil })
	require.NoError(t, capabilities.Scan(t.Context()))

	hung := func(ctx context.Context) bool {
		<-ctx.Done()
		return false
	}
	expired := func() context.Context {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
		t.Cleanup(cancel)
		return ctx
	}
	assert.True(t, probeLibvirt(expired(), "test.kept", hung), "found by the previous scan")
	assert.False(t, probeLibvirt(expired(), "test.absent", hung), "not found by the previous scan")

	answers := func(v bool) func(context.Context) bool {
		return func(context.Context) bool { return v }
	}
	assert.False(t, probeLibvirt(t.Context(), "test.kept", answers(false)), "libvirtd says no more")
	assert.True(t, probeLibvirt(t.Context(), "test.absent", answers(true)), "libvirtd says so now")
}
