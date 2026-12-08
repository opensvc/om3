package daemon

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recordingComponent struct {
	name    string
	stopped *[]string
	err     error
}

func (c recordingComponent) Start(context.Context) error { return nil }

func (c recordingComponent) Stop() error {
	*c.stopped = append(*c.stopped, c.name)
	return c.err
}

// The heartbeats stop before the other components, once, so the peers get
// none of what the components publish as they stop, as the deletion of the
// node monitor, which took the state a stop announced from the peers (card
// 307). The others stop in the reverse order of their start, and their
// errors are returned.
func TestStopComponentsStopsTheHeartbeatsFirst(t *testing.T) {
	d := New()
	var stopped []string
	errNmon := errors.New("nmon stop failed")
	for _, c := range []recordingComponent{
		{name: "ccfg", stopped: &stopped},
		{name: "hb", stopped: &stopped},
		{name: "nmon", stopped: &stopped, err: errNmon},
		{name: "discover", stopped: &stopped},
	} {
		require.NoError(t, d.startComponent(t.Context(), c))
		if c.name == "hb" {
			d.stopHeartbeats = d.stopFuncs[len(d.stopFuncs)-1]
		}
	}

	err := d.stopComponents()

	assert.Equal(t, []string{"hb", "discover", "nmon", "ccfg"}, stopped)
	assert.ErrorIs(t, err, errNmon)
	d.wg.Wait()
}
