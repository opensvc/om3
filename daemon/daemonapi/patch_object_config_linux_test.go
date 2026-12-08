//go:build linux

package daemonapi

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/network"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/daemon/rbac"
)

// installedConfig writes body as the configuration of p on this node, and
// has the daemon know its instance here, so an update of it is served by
// this node rather than proxied.
func installedConfig(t *testing.T, p naming.Path, body string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(p.ConfigFile()), 0o755))
	require.NoError(t, os.WriteFile(p.ConfigFile(), []byte(body), 0o600))
	instance.ConfigData.Set(p, "dev1n1", &instance.Config{Scope: []string{"dev1n1"}})
	instance.MonitorData.Set(p, "dev1n1", &instance.Monitor{})
	t.Cleanup(func() {
		instance.ConfigData.Unset(p, "dev1n1")
		instance.MonitorData.Unset(p, "dev1n1")
	})
}

// patchConfig updates the configuration of p with the sets, as a caller
// holding grants, and returns the answer.
func patchConfig(t *testing.T, p naming.Path, grants rbac.Grants, sets ...string) *httptest.ResponseRecorder {
	t.Helper()
	c, rec := configRequest(http.MethodPatch, "/api/object/path/"+p.String()+"/config", "", grants)
	require.NoError(t, (&DaemonAPI{localhost: "dev1n1"}).PatchObjectConfig(c, p.Namespace, p.Kind, p.Name, api.PatchObjectConfigParams{Set: &sets}))
	return rec
}

// putConfig writes body as the configuration of p, as a caller holding
// grants, and returns the answer.
func putConfig(t *testing.T, p naming.Path, grants rbac.Grants, body string) *httptest.ResponseRecorder {
	t.Helper()
	c, rec := configRequest(http.MethodPut, "/api/object/path/"+p.String()+"/config/file", body, grants)
	require.NoError(t, (&DaemonAPI{localhost: "dev1n1"}).PutObjectConfigFile(c, p.Namespace, p.Kind, p.Name, api.PutObjectConfigFileParams{}))
	return rec
}

// An update giving system/sec/cert alt_names naming no node is the bad
// request the write of the whole file answers, not an internal error: the
// refusal of a check is answered with its own status, whatever its error
// wraps (card 351).
func TestAnUpdateOfTheCertificateNamingNoNodeIsABadRequest(t *testing.T) {
	knownNodes(t)
	cfg := &cluster.Config{Name: "c1", Nodes: []string{"dev1n1", "dev1n2"}}
	cfg.SetSecret("0123456789abcdef0123456789abcdef")
	cluster.ConfigData.Set(cfg)
	installedConfig(t, naming.SecCert, "[DEFAULT]\n")
	root := rbac.Grants{rbac.GrantRoot}

	rec := patchConfig(t, naming.SecCert, root, "alt_names=vip.example.com")
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "listener.tls_secs", "the detail says what to write instead")

	rec = putConfig(t, naming.SecCert, root, "[DEFAULT]\nalt_names = vip.example.com\n")
	assert.Equal(t, http.StatusBadRequest, rec.Code, "the write of the file answers the same: %s", rec.Body.String())

	b, err := os.ReadFile(naming.SecCert.ConfigFile())
	require.NoError(t, err)
	assert.Equal(t, "[DEFAULT]\n", string(b), "nothing written")
}

// An update the keyword policy refuses is forbidden, as the write of the
// whole file is, with every keyword refused in the detail.
func TestAnUpdateOfADeniedKeywordIsForbidden(t *testing.T) {
	knownNodes(t)
	p := naming.Path{Namespace: "test", Kind: naming.KindSvc, Name: "foo"}
	installedConfig(t, p, "[DEFAULT]\nnodes = dev1n1\n\n[container#1]\ntype = oci\nimage = alpine\n")

	rec := patchConfig(t, p, admin, "container#1.privileged=true")
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "container#1.privileged")
}

// The keyword policy refuses a write it could not judge, as one naming a
// network whose lookup fails: the update is forbidden as the write of the
// whole file is, though the error wraps no denial.
func TestAnUpdateThePolicyCouldNotJudgeIsForbidden(t *testing.T) {
	knownNodes(t)
	was := lookupNetwork
	t.Cleanup(func() { lookupNetwork = was })
	lookupNetwork = func(string) (network.Networker, error) {
		return nil, errors.New("no such luck")
	}
	p := naming.Path{Namespace: "test", Kind: naming.KindSvc, Name: "foo"}
	installedConfig(t, p, "[DEFAULT]\nnodes = dev1n1\n\n[ip#1]\ntype = host\n")

	rec := patchConfig(t, p, admin, "ip#1.network=lan1")
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "no such luck")

	rec = putConfig(t, p, admin, "[DEFAULT]\nnodes = dev1n1\n\n[ip#1]\ntype = host\nnetwork = lan1\n")
	assert.Equal(t, http.StatusForbidden, rec.Code, "the write of the file answers the same: %s", rec.Body.String())
}

// An update the validation refuses is a bad request naming the keyword.
func TestAnUpdateTheValidationRefusesIsABadRequest(t *testing.T) {
	knownNodes(t)
	p := naming.Path{Namespace: "test", Kind: naming.KindSvc, Name: "foo"}
	installedConfig(t, p, "[DEFAULT]\nnodes = dev1n1\n")

	rec := patchConfig(t, p, admin, "orchestrate=sometimes")
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "orchestrate")
}

// The refusal of a check is answered with its own status, wrapped or not,
// and whatever its error wraps: a check added later needs no error the
// callers of an update know. The other errors are told by what they wrap.
func TestTheStatusOfAnUpdateErrorIsTheOneOfItsRefusal(t *testing.T) {
	refusal := &configRefusal{status: http.StatusTeapot, err: errors.New("a check of tomorrow")}
	assert.Equal(t, http.StatusTeapot, configUpdateStatus(refusal))
	assert.Equal(t, http.StatusTeapot, configUpdateStatus(fmt.Errorf("cap: %w", refusal)))
	denied := &configRefusal{status: http.StatusConflict, err: fmt.Errorf("%w: held", ErrDenied)}
	assert.Equal(t, http.StatusConflict, configUpdateStatus(denied), "the status of the refusal, not the one of what it wraps")
	assert.ErrorIs(t, denied, ErrDenied, "a caller still tells the refusal by its error")
	assert.Equal(t, http.StatusConflict, configUpdateStatus(fmt.Errorf("%w: another write landed", ErrConfigChanged)))
	assert.Equal(t, http.StatusInternalServerError, configUpdateStatus(errors.New("read the configuration")))
}
