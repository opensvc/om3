package resdiskzpool

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestJournal(t *testing.T) {
	_ = New()
}

// A node that never imported the pool, nor cached its devices, lists them
// from the scan of the importable pools before reserving them. An imported
// pool, or one whose devices are cached, is not scanned.
func TestTheDevicesOfAPoolNeverImportedAreScanned(t *testing.T) {
	var written []string
	write := func(l []string) error { written = l; return nil }
	scanned := false
	scan := func() ([]string, error) { scanned = true; return []string{"/dev/sdb", "/dev/sdc"}, nil }
	no := func() (bool, error) { return false, nil }
	yes := func() (bool, error) { return true, nil }

	require.NoError(t, seedSubDevs(no, func() bool { return false }, scan, write, "tank"))
	assert.Equal(t, []string{"/dev/sdb", "/dev/sdc"}, written)

	written, scanned = nil, false
	require.NoError(t, seedSubDevs(yes, func() bool { return false }, scan, write, "tank"))
	assert.False(t, scanned, "imported: the status lists them")
	require.NoError(t, seedSubDevs(no, func() bool { return true }, scan, write, "tank"))
	assert.False(t, scanned, "cached")

	require.NoError(t, seedSubDevs(no, func() bool { return false }, func() ([]string, error) { return nil, nil }, write, "tank"))
	assert.Nil(t, written, "nothing found, nothing cached: the reservation refuses the start")
	err := seedSubDevs(no, func() bool { return false }, func() ([]string, error) { return nil, errors.New("two pools") }, write, "tank")
	assert.ErrorContains(t, err, "scan the devices of the importable pool tank before reserving them: two pools")
}
