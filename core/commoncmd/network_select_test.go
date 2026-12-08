package commoncmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
)

// The rows of a listing of what the nodes made of the networks are the ones
// of the networks the selector selects among the networks of the cluster: a
// network with no row lists nothing, and a network the cluster has not is
// not found.
func TestSelectRowsOfKind(t *testing.T) {
	type row struct{ network, node string }
	rows := []row{{"backend1", "n1"}, {"backend1", "n2"}, {"backend2", "n1"}}
	names := []string{"backend1", "backend2", "backend3"}
	name := func(r row) string { return r.network }
	sel := func(selector string) []row {
		t.Helper()
		l, err := SelectRowsOfKind(rows, name, names, naming.KindNetwork, selector)
		require.NoError(t, err)
		return l
	}
	assert.Equal(t, rows, sel(""), "all with no selector")
	assert.Equal(t, rows[:2], sel("system/network/backend1"), "the path form")
	assert.Equal(t, rows[:2], sel("backend1"), "a bare name is of the system namespace")
	assert.Empty(t, sel("system/network/backend3"), "a network with no row lists nothing")
	_, err := SelectRowsOfKind(rows, name, names, naming.KindNetwork, "system/network/missing")
	assert.ErrorContains(t, err, "not found", "a network the cluster has not")
	_, err = SelectRowsOfKind(rows, name, names, naming.KindNetwork, "test//net1")
	assert.ErrorContains(t, err, "not found", "a network is of the system namespace only")
}
