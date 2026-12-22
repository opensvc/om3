package oxcmd

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/core/xerrors"
	"github.com/opensvc/om3/v3/testhelper"
)

// The validation of an object no node knows says it is not found, and
// names it, as the other commands do, where it said "no instance of ... on
// *".
func TestConfigValidateOfAnObjectNoNodeKnows(t *testing.T) {
	testhelper.Setup(t)
	testhelper.ServeDaemonSocket(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/object":
			_, _ = w.Write([]byte(`{"kind":"ObjectList","items":[]}`))
		case "/api/node/info":
			_, _ = w.Write([]byte(`{"node1":{}}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	cmd := CmdObjectConfigValidate{
		OptsGlobal:   OptsGlobal{OptsGlobal: commoncmd.OptsGlobal{ObjectSelector: "test/cfg/nope", Output: "auto"}},
		NodeSelector: "*",
	}
	err := cmd.Run("")
	require.ErrorIs(t, err, xerrors.ObjectNotFound)
	assert.EqualError(t, err, "test/cfg/nope: object not found")

	cmd.IgnoreNotFound = true
	require.NoError(t, cmd.Run(""))
}
