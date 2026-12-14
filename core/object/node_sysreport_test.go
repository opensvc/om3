package object

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/testhelper"
)

// A sysreport is posted to the oc3 feeder as a multipart form: the archive
// in the file part, each deleted file in a deleted part, and the full flag.
func TestSendSysreport(t *testing.T) {
	var (
		gotFile    string
		gotDeleted []string
		gotFull    string
		gotPath    string
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if f, _, err := r.FormFile("file"); err == nil {
			b, _ := io.ReadAll(f)
			gotFile = string(b)
		}
		gotDeleted = r.MultipartForm.Value["deleted"]
		gotFull = r.FormValue("full")
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()

	testhelper.Setup(t)
	conf := "[node]\nuuid = 00000000-0000-0000-0000-000000000001\n[collector]\nfeeder = " + server.URL + "\n"
	require.NoError(t, os.WriteFile(rawconfig.NodeConfigFile(), []byte(conf), 0600))
	n, err := NewNode()
	require.NoError(t, err)

	archive := filepath.Join(t.TempDir(), "sysreport.1.tar")
	require.NoError(t, os.WriteFile(archive, []byte("tar content"), 0600))
	require.NoError(t, n.SendSysreport(archive, []string{"/etc/a", "/etc/b"}, true))
	assert.Equal(t, "/api/node/sysreport", gotPath)
	assert.Equal(t, "tar content", gotFile)
	assert.Equal(t, []string{"/etc/a", "/etc/b"}, gotDeleted)
	assert.Equal(t, "true", gotFull)

	// A report of deletions only has no file part.
	gotFile = ""
	require.NoError(t, n.SendSysreport("", []string{"/etc/c"}, false))
	assert.Equal(t, "", gotFile)
	assert.Equal(t, []string{"/etc/c"}, gotDeleted)
	assert.Equal(t, "false", gotFull)
}

// The configuration files of the agent are sent to the collector with their
// secrets hidden, as config show --redact-secrets hides them: the node and
// cluster keywords declared secret, the keys of the data section of a sec,
// and nothing of a service, whose keywords name the secs holding its
// secrets, wherever the agent keeps them: in the namespaces directory, and,
// for the root namespace, in a directory of etc named after a kind. The
// other files are sent as they are, as the .conf files of sysreport.conf.d
// or of another directory of etc.
func TestRedactSysreportFile(t *testing.T) {
	testhelper.Setup(t)
	etc := rawconfig.Paths.Etc
	for _, c := range []struct {
		name, path, conf string
		hidden, kept     []string
	}{
		{
			name:   "cluster",
			path:   filepath.Join(etc, "cluster.conf"),
			conf:   "[cluster]\nname = c1\nsecret = 0123456789abcdef\n",
			hidden: []string{"0123456789abcdef"},
			kept:   []string{"name = c1"},
		},
		{
			name:   "node",
			path:   filepath.Join(etc, "node.conf"),
			conf:   "[node]\nuuid = 00000000-0000-0000-0000-000000000001\nenv = PRD\n",
			hidden: []string{"00000000-0000-0000-0000-000000000001"},
			kept:   []string{"env = PRD"},
		},
		{
			name:   "sec",
			path:   filepath.Join(etc, "namespaces", "test", "sec", "s1.conf"),
			conf:   "[DEFAULT]\nid = 00000000-0000-0000-0000-000000000002\n\n[data]\npassword = crypt:QUJD\n",
			hidden: []string{"crypt:QUJD"},
			kept:   []string{"id = 00000000-0000-0000-0000-000000000002"},
		},
		{
			name: "svc",
			path: filepath.Join(etc, "namespaces", "test", "svc", "s1.conf"),
			conf: "[DEFAULT]\nnodes = n1\n\n[env]\nfoo = bar\n",
			kept: []string{"foo = bar", "nodes = n1"},
		},
		{
			name: "not a configuration",
			path: filepath.Join(etc, "sysreport.conf.d", "custom"),
			conf: "secret = abc\n",
			kept: []string{"secret = abc"},
		},
		{
			name: "a .conf of sysreport.conf.d",
			path: filepath.Join(etc, "sysreport.conf.d", "custom.conf"),
			conf: "FILE /etc/hosts\nsecret = abc\n",
			kept: []string{"FILE /etc/hosts\nsecret = abc\n"},
		},
		{
			name:   "a sec of the root namespace",
			path:   filepath.Join(etc, "sec", "s1.conf"),
			conf:   "[DEFAULT]\nid = 00000000-0000-0000-0000-000000000003\n\n[data]\npassword = crypt:QUJD\n",
			hidden: []string{"crypt:QUJD"},
			kept:   []string{"id = 00000000-0000-0000-0000-000000000003"},
		},
		{
			name:   "a usr of the root namespace",
			path:   filepath.Join(etc, "usr", "u1.conf"),
			conf:   "[DEFAULT]\nid = 00000000-0000-0000-0000-000000000004\n\n[data]\npassword = crypt:QUJD\n",
			hidden: []string{"crypt:QUJD"},
			kept:   []string{"id = 00000000-0000-0000-0000-000000000004"},
		},
		{
			name: "a .conf deeper in a kind directory",
			path: filepath.Join(etc, "sec", "x", "y.conf"),
			conf: "[data]\npassword = abc\n",
			kept: []string{"[data]\npassword = abc\n"},
		},
		{
			name: "a .conf of another directory",
			path: filepath.Join(etc, "other", "x.conf"),
			conf: "[cluster]\nsecret = abc\n",
			kept: []string{"[cluster]\nsecret = abc\n"},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			b, err := redactSysreportFile(c.path, []byte(c.conf))
			require.NoError(t, err)
			for _, s := range c.hidden {
				assert.NotContains(t, string(b), s)
			}
			for _, s := range c.kept {
				assert.Contains(t, string(b), s)
			}
		})
	}
}
