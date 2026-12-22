package objectselector

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/testhelper"
)

// A command needing an object, given none, says so, rather than an empty
// path not found.
func TestMustExpandOfNoSelectorSaysNoObjectIsSelected(t *testing.T) {
	_, err := New("").MustExpand()
	require.ErrorIs(t, err, ErrNoSelector)
	assert.NotContains(t, err.Error(), ": object not found")
}

// The expansion by the daemon alone says the daemon gave no answer, where
// Expand falls back to the configuration files of the node: a caller telling
// the objects of peers from the unknown ones needs the daemon's word.
func TestDaemonExpandDoesNotFallBackToTheFiles(t *testing.T) {
	testhelper.Setup(t)
	p, err := naming.ParsePath("test/cfg/here")
	require.NoError(t, err)
	cf := p.ConfigFile()
	require.NoError(t, os.MkdirAll(filepath.Dir(cf), 0o755))
	require.NoError(t, os.WriteFile(cf, []byte("[DEFAULT]\n"), 0o600))
	c, err := client.New()
	require.NoError(t, err)

	// The daemon is down.
	paths, err := New(p.String(), WithClient(c)).Expand()
	require.NoError(t, err)
	assert.Equal(t, naming.Paths{p}, paths)
	_, err = New(p.String(), WithClient(c)).DaemonExpand()
	require.Error(t, err)

	// The daemon knows an object of a peer.
	testhelper.ServeDaemonSocket(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"kind":"ObjectPathList","items":["test/cfg/peer"]}`))
	}))
	c, err = client.New()
	require.NoError(t, err)
	sel := New("test/cfg/peer", WithClient(c))
	paths, err = sel.DaemonExpand()
	require.NoError(t, err)
	assert.Equal(t, "test/cfg/peer", paths.String())
}
