package omon

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/object"
)

// What a volume holds is the most an instance measured, none when no
// instance measured it, and nothing for an object that is no volume.
func TestUpdateVolUsed(t *testing.T) {
	m := &Manager{
		status:     object.Status{VolStatus: &object.VolStatus{Pool: "default", Size: 100}},
		instStatus: map[string]instance.Status{"n1": {}, "n2": {}},
	}
	m.updateVolUsed()
	assert.Nil(t, m.status.Used, "not measured")

	m.instStatus["n1"] = instance.Status{Usage: &instance.VolumeUsage{Used: 30, Size: 100}}
	m.instStatus["n2"] = instance.Status{Usage: &instance.VolumeUsage{Used: 40, Size: 100}}
	m.updateVolUsed()
	require.NotNil(t, m.status.Used)
	assert.Equal(t, int64(40), *m.status.Used)

	other := &Manager{instStatus: m.instStatus}
	other.updateVolUsed()
	assert.Nil(t, other.status.VolStatus)
}
