package object

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
)

// The removal of a section is a change asked of the configuration, not the
// delete of the object: it is refused on an object being deleted or purged,
// as the unset of a keyword is.
func TestASectionDeleteOfAnObjectBeingDeletedIsRefused(t *testing.T) {
	for _, expect := range []instance.MonitorGlobalExpect{instance.MonitorGlobalExpectDeleted, instance.MonitorGlobalExpectPurged} {
		t.Run(expect.String(), func(t *testing.T) {
			p := configDeletedEnv(t)
			before := readConfig(t, p)
			require.Contains(t, before, "[data]")
			asked := daemonSays(t, expect)

			o, err := NewConfigurer(p)
			require.NoError(t, err)
			err = o.DeleteSection(context.Background(), "data")
			require.ErrorIs(t, err, ErrBeingDeleted)
			assert.Equal(t, 1, *asked)
			assert.Equal(t, before, readConfig(t, p))
		})
	}
}

// The delete of the instance is not a write of the configuration: it is not
// refused during the delete or the purge it is part of, run by hand too.
func TestTheInstanceDeleteOfAnObjectBeingDeletedIsNotRefused(t *testing.T) {
	p := configDeletedEnv(t)
	asked := daemonSays(t, instance.MonitorGlobalExpectPurged)
	o, err := NewConfigurer(p)
	require.NoError(t, err)
	require.NoError(t, o.Delete(context.Background()))
	assert.NoFileExists(t, p.ConfigFile())
	assert.Zero(t, *asked)
}
