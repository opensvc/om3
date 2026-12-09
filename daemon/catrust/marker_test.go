package catrust

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/testhelper"
)

func TestMarker(t *testing.T) {
	testhelper.Setup(t)

	m, err := ReadMarker()
	require.NoError(t, err)
	assert.Nil(t, m, "no marker")

	since := time.Date(2026, 12, 9, 2, 7, 0, 0, time.UTC)
	require.NoError(t, WriteMarker(since))
	m, err = ReadMarker()
	require.NoError(t, err)
	require.NotNil(t, m)
	assert.True(t, m.Since.Equal(since))

	// A marker there but unreadable is an error, not "no marker".
	require.NoError(t, os.WriteFile(markerFile(), nil, 0o600))
	_, err = ReadMarker()
	assert.Error(t, err)

	require.NoError(t, RemoveMarker())
	m, err = ReadMarker()
	require.NoError(t, err)
	assert.Nil(t, m)
	assert.NoError(t, RemoveMarker(), "removing no marker")
}
