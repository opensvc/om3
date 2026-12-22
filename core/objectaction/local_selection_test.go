package objectaction

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/env"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/xerrors"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/funcopt"
)

// setupSelection makes a node holding test/cfg/here, whose daemon, when
// served, knows test/cfg/peer too, an object with no instance on the node.
func setupSelection(t *testing.T, daemon bool) {
	t.Helper()
	testhelper.Setup(t)
	p, err := naming.ParsePath("test/cfg/here")
	require.NoError(t, err)
	cf := p.ConfigFile()
	require.NoError(t, os.MkdirAll(filepath.Dir(cf), 0o755))
	require.NoError(t, os.WriteFile(cf, []byte("[DEFAULT]\n"), 0o600))
	if !daemon {
		return
	}
	testhelper.ServeDaemonSocket(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("path") {
		case "test/cfg/peer":
			_, _ = w.Write([]byte(`{"kind":"ObjectPathList","items":["test/cfg/peer"]}`))
		case "test/cfg/here":
			_, _ = w.Write([]byte(`{"kind":"ObjectPathList","items":["test/cfg/here"]}`))
		case "test/cfg/*":
			_, _ = w.Write([]byte(`{"kind":"ObjectPathList","items":["test/cfg/here","test/cfg/peer"]}`))
		default:
			_, _ = w.Write([]byte(`{"kind":"ObjectPathList","items":[]}`))
		}
	}))
}

func peerFunc(context.Context, *client.T, naming.Path) (any, error) {
	return nil, nil
}

// A local action with no function for the objects of peers is for the
// objects of this node: it says of the others that they have no instance
// here, and of the ones no node knows that they are not found.
func TestLocalSelectionWithNoPeerFunc(t *testing.T) {
	setupSelection(t, true)

	local, peers, _, err := New(WithObjectSelector("test/cfg/*")).localSelection()
	require.NoError(t, err)
	assert.Equal(t, "test/cfg/here", local.String())
	assert.Empty(t, peers)

	_, _, _, err = New(WithObjectSelector("test/cfg/peer")).localSelection()
	require.ErrorIs(t, err, xerrors.InstanceNotFound)
	assert.Equal(t, "test/cfg/peer: no instance on this node", err.Error())

	_, _, _, err = New(WithObjectSelector("test/cfg/nope")).localSelection()
	require.ErrorIs(t, err, xerrors.ObjectNotFound)
	assert.Equal(t, "test/cfg/nope: object not found", err.Error())
}

// A local action with a function for the objects of peers is given them,
// apart from the objects of this node.
func TestLocalSelectionWithAPeerFunc(t *testing.T) {
	setupSelection(t, true)

	local, peers, c, err := New(WithObjectSelector("test/cfg/*"), WithPeerFunc(peerFunc)).localSelection()
	require.NoError(t, err)
	assert.Equal(t, "test/cfg/here", local.String())
	assert.Equal(t, "test/cfg/peer", peers.String())
	assert.NotNil(t, c)

	local, peers, _, err = New(WithObjectSelector("test/cfg/peer"), WithPeerFunc(peerFunc)).localSelection()
	require.NoError(t, err)
	assert.Empty(t, local)
	assert.Equal(t, "test/cfg/peer", peers.String())

	_, _, _, err = New(WithObjectSelector("test/cfg/nope"), WithPeerFunc(peerFunc)).localSelection()
	require.ErrorIs(t, err, xerrors.ObjectNotFound)
}

// With the daemon down, a local action is for the objects of this node, as
// their files say them.
func TestLocalSelectionWithTheDaemonDown(t *testing.T) {
	setupSelection(t, false)

	local, peers, _, err := New(WithObjectSelector("test/cfg/*"), WithPeerFunc(peerFunc)).localSelection()
	require.NoError(t, err)
	assert.Equal(t, "test/cfg/here", local.String())
	assert.Empty(t, peers)

	_, _, _, err = New(WithObjectSelector("test/cfg/peer"), WithPeerFunc(peerFunc)).localSelection()
	require.ErrorIs(t, err, xerrors.ObjectNotFound)
	assert.Equal(t, "test/cfg/peer: object not found", err.Error())
}

// A daemon that answers with an error has not said which objects the other
// nodes hold. An action that also does on these objects fails: it must not
// do on the objects of this node alone and report a success, nor take the
// failure for a selection matching nothing, which --ignore-not-found hides.
func TestLocalSelectionWithADaemonThatFails(t *testing.T) {
	setupSelection(t, false)
	testhelper.ServeDaemonSocket(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))

	for _, selector := range []string{"test/cfg/*", "test/cfg/peer", "test/cfg/here,test/cfg/peer"} {
		_, _, _, err := New(WithObjectSelector(selector), WithPeerFunc(peerFunc)).localSelection()
		require.Error(t, err, selector)
		assert.NotErrorIs(t, err, xerrors.ObjectNotFound, selector)
		assert.NotErrorIs(t, err, xerrors.InstanceNotFound, selector)
		assert.Contains(t, err.Error(), "500", selector)
	}

	// The path of an object of this node selects no object of a peer,
	// and an action for the objects of this node alone needs no answer.
	local, peers, _, err := New(WithObjectSelector("test/cfg/here"), WithPeerFunc(peerFunc)).localSelection()
	require.NoError(t, err)
	assert.Equal(t, "test/cfg/here", local.String())
	assert.Empty(t, peers)

	local, peers, _, err = New(WithObjectSelector("test/cfg/*")).localSelection()
	require.NoError(t, err)
	assert.Equal(t, "test/cfg/here", local.String())
	assert.Empty(t, peers)

	// It finds no object here, and says the daemon did not tell the rest.
	_, _, _, err = New(WithObjectSelector("test/cfg/peer")).localSelection()
	require.ErrorIs(t, err, xerrors.ObjectNotFound)
	assert.Contains(t, err.Error(), "500")
}

// An action the daemon runs does not ask the daemon: it is for the objects
// of this node, and one that is gone is not found.
func TestLocalSelectionOfADaemonAction(t *testing.T) {
	setupSelection(t, false)
	asked := false
	testhelper.ServeDaemonSocket(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = true
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Setenv(env.ActionOriginVar, string(env.ActionOriginDaemonAPI))

	local, peers, _, err := New(WithObjectSelector("test/cfg/*"), WithPeerFunc(peerFunc)).localSelection()
	require.NoError(t, err)
	assert.Equal(t, "test/cfg/here", local.String())
	assert.Empty(t, peers)

	for _, opts := range [][]funcopt.O{{}, {WithPeerFunc(peerFunc)}} {
		opts = append(opts, WithObjectSelector("test/cfg/nope"))
		_, _, _, err = New(opts...).localSelection()
		require.ErrorIs(t, err, xerrors.ObjectNotFound)
		assert.Equal(t, "test/cfg/nope: object not found", err.Error())
	}
	assert.False(t, asked, "the daemon was asked")
}
