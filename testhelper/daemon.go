package testhelper

import (
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/h2c"

	"github.com/opensvc/om3/v3/core/rawconfig"
)

// ServeDaemonSocket serves handler on the unix socket a client with no
// context dials as the daemon of the node, under the root Setup made, until
// the test ends: a command under test then talks to a daemon the test
// scripts. Without it, the commands of a test find the daemon down.
func ServeDaemonSocket(t *testing.T, handler http.Handler) {
	t.Helper()
	sock := filepath.Join(rawconfig.Paths.Lsnr, "http.sock")
	require.NoError(t, os.MkdirAll(filepath.Dir(sock), 0o755))
	ln, err := net.Listen("unix", sock)
	require.NoError(t, err)
	srv := &http.Server{Handler: h2c.NewHandler(handler, &http2.Server{}), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
}
