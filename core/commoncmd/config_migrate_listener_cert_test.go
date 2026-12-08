package commoncmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/xconfig"
)

// The listener certificate of a v2 cluster is listed in listener.tls_secs,
// after the secs listed already, its ca the one of v3. A run again changes
// nothing, and a ca of another authority is left.
func TestListenerCertV2Sets(t *testing.T) {
	cert := naming.Path{Namespace: naming.NsSys, Kind: naming.KindSec, Name: "cert-c1"}
	parse := func(s string) *xconfig.T {
		cfg, err := xconfig.NewObject("", []byte(s))
		require.NoError(t, err)
		return cfg
	}
	clusterSets, certSets := listenerCertV2Sets(parse("[cluster]\nname = c1\n[listener]\ntls_secs = public\n"), parse("[DEFAULT]\nca = ca-c1\nalt_names = vip.example.com\n"), cert, "c1")
	assert.Equal(t, []string{"listener.tls_secs=public system/sec/cert-c1"}, clusterSets)
	assert.Equal(t, []string{"ca=system/sec/ca"}, certSets)

	clusterSets, certSets = listenerCertV2Sets(parse("[cluster]\nname = c1\n[listener]\ntls_secs = cert-c1\n"), parse("[DEFAULT]\nca = system/sec/ca\n"), cert, "c1")
	assert.Empty(t, clusterSets, "listed by its name")
	assert.Empty(t, certSets)

	_, certSets = listenerCertV2Sets(parse("[cluster]\nname = c1\n"), parse("[DEFAULT]\nca = system/sec/corp-ca\n"), cert, "c1")
	assert.Empty(t, certSets, "another authority")
}

// A cluster with no listener certificate of v2 has nothing to migrate, but a
// certificate the api fails to read is an error, not a certificate missing.
func TestMigrateListenerCertV2ReadError(t *testing.T) {
	code := http.StatusNotFound
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]any{"title": http.StatusText(code), "detail": "x", "status": code})
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()
	c, err := client.New(client.WithURL(srv.URL), client.WithBearer("x"), client.WithInsecureSkipVerify(true))
	require.NoError(t, err)
	clusterPath := naming.Path{Namespace: naming.NsSys, Kind: naming.KindCcfg, Name: "cluster"}
	cmd := &CmdObjectConfigMigrate{}

	changed, err := cmd.migrateListenerCertV2(c, clusterPath, []byte("[cluster]\nname = c1\n"))
	assert.NoError(t, err, "no certificate")
	assert.False(t, changed, "no certificate")

	code = http.StatusInternalServerError
	_, err = cmd.migrateListenerCertV2(c, clusterPath, []byte("[cluster]\nname = c1\n"))
	assert.Error(t, err, "a certificate not read")
}
