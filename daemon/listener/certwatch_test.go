package listener

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/keyop"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/key"
	"github.com/opensvc/om3/v3/util/plog"
)

func certNamesOf(t *testing.T) []string {
	t.Helper()
	sec, err := object.NewSec(certPath, object.WithVolatile(true))
	require.NoError(t, err)
	b, err := sec.DecodeKey("certificate")
	require.NoError(t, err)
	cert, err := certFromPEMForTest(b)
	require.NoError(t, err)
	return cert.DNSNames
}

// A system/sec/cert bootstrapped before alt_names named the cluster nodes, as
// the one of dev1, has its certificate valid for 127.0.0.1 only: the speaker
// sets alt_names = {clusternodes} and renews it for the cluster nodes.
func TestRenewCertNamesTheClusterNodes(t *testing.T) {
	env := testhelper.Setup(t)
	env.InstallFile("../../testdata/nodes_info.json", "var/nodes_info.json")
	env.InstallFile("../../testdata/cluster.conf", "etc/cluster.conf")
	_, err := object.SetClusterConfig()
	require.NoError(t, err)

	ca, err := object.NewSec(caPath, object.WithVolatile(false))
	require.NoError(t, err)
	require.NoError(t, ca.GenCert())
	sec, err := object.NewSec(certPath, object.WithConfigData([]byte("[DEFAULT]\nca = "+caPath.String()+"\n")))
	require.NoError(t, err)
	require.NoError(t, sec.GenCert())
	assert.Empty(t, certNamesOf(t), "no name, as on dev1")

	lsnr := &T{log: plog.NewDefaultLogger()}
	lsnr.renewCert(context.Background())

	b, err := os.ReadFile(certPath.ConfigFile())
	require.NoError(t, err)
	assert.Contains(t, string(b), "alt_names = "+certAltNames, "the reference is set, not its value")
	assert.Equal(t, []string{"node1"}, certNamesOf(t))
}

func certFromPEMForTest(b []byte) (*x509.Certificate, error) {
	block, _ := pem.Decode(b)
	if block == nil {
		return nil, fmt.Errorf("no pem block")
	}
	return x509.ParseCertificate(block.Bytes)
}

// The alt_names the bootstrap set before {clusternodes}, the hostname of the
// node bootstrapping system/sec/cert, is set to {clusternodes}: alt_names
// naming anything else is the operator's choice, and is kept.
func TestIsLegacyCertAltNames(t *testing.T) {
	nodes := []string{"node1", "node2"}
	for s, legacy := range map[string]bool{
		"node1":           true,
		"Node2":           true,
		"":                false,
		"node3":           false,
		"node1 node2":     false,
		"node1,10.0.0.1":  false,
		"{clusternodes}":  false,
		"www.example.com": false,
		"{nodename}":      false,
	} {
		assert.Equal(t, legacy, isLegacyCertAltNames(s, nodes), "%q", s)
	}
}

// A system/sec/cert bootstrapped with alt_names = <hostname>, as om3 did
// before {clusternodes}, is renewed for the cluster nodes.
func TestRenewCertReplacesTheLegacyAltNames(t *testing.T) {
	env := testhelper.Setup(t)
	env.InstallFile("../../testdata/nodes_info.json", "var/nodes_info.json")
	env.InstallFile("../../testdata/cluster.conf", "etc/cluster.conf")
	_, err := object.SetClusterConfig()
	require.NoError(t, err)

	ca, err := object.NewSec(caPath, object.WithVolatile(false))
	require.NoError(t, err)
	require.NoError(t, ca.GenCert())
	sec, err := object.NewSec(certPath, object.WithConfigData([]byte("[DEFAULT]\nca = "+caPath.String()+"\nalt_names = node1\n")))
	require.NoError(t, err)
	require.NoError(t, sec.GenCert())

	lsnr := &T{log: plog.NewDefaultLogger()}
	lsnr.renewCert(context.Background())

	b, err := os.ReadFile(certPath.ConfigFile())
	require.NoError(t, err)
	assert.Contains(t, string(b), "alt_names = "+certAltNames)
}

// A sec of listener.tls_secs the cluster ca issues, as the listener
// certificate of a v2 cluster, issued naming none of its alt_names, is
// renewed for them. An acme one is left to om <sec> certificate renew.
func TestRenewTLSSecIssuesTheNamesOfAListedSec(t *testing.T) {
	env := testhelper.Setup(t)
	env.InstallFile("../../testdata/nodes_info.json", "var/nodes_info.json")
	env.InstallFile("../../testdata/cluster.conf", "etc/cluster.conf")
	_, err := object.SetClusterConfig()
	require.NoError(t, err)

	ca, err := object.NewSec(caPath, object.WithVolatile(false))
	require.NoError(t, err)
	require.NoError(t, ca.GenCert())
	vip := naming.Path{Namespace: naming.NsSys, Kind: naming.KindSec, Name: "cert-c1"}
	sec, err := object.NewSec(vip, object.WithConfigData([]byte("[DEFAULT]\nca = "+caPath.String()+"\nalt_names = node1\n")))
	require.NoError(t, err)
	require.NoError(t, sec.GenCert())
	require.NoError(t, sec.Config().Set(*keyop.New(key.New("DEFAULT", "alt_names"), keyop.Set, "vip.example.com", 0)))

	lsnr := &T{log: plog.NewDefaultLogger()}
	lsnr.renewTLSSec(context.Background(), vip)
	sec, err = object.NewSec(vip, object.WithVolatile(true))
	require.NoError(t, err)
	b, err := sec.DecodeKey("certificate")
	require.NoError(t, err)
	block, _ := pem.Decode(b)
	require.NotNil(t, block)
	cert, err := x509.ParseCertificate(block.Bytes)
	require.NoError(t, err)
	assert.Contains(t, cert.DNSNames, "vip.example.com")

	acme := naming.Path{Namespace: naming.NsSys, Kind: naming.KindSec, Name: "public"}
	sec, err = object.NewSec(acme, object.WithConfigData([]byte("[DEFAULT]\nalt_names = vip.example.com\n[acme]\ndirectory = letsencrypt-staging\n")))
	require.NoError(t, err)
	require.NoError(t, sec.Config().Commit())
	lsnr.renewTLSSec(context.Background(), acme)
	sec, err = object.NewSec(acme, object.WithVolatile(true))
	require.NoError(t, err)
	assert.False(t, sec.HasKey("certificate"), "an acme sec is not renewed here")
}

// A listed sec signed by a ca of another namespace keeps its certificate,
// which only an admin of the namespace of the ca renews: its own admin sets
// its ca and its alt_names, and the speaker would sign them with the
// cluster ca. One signed by a ca of its namespace, or self-signed, is
// renewed.
func TestRenewTLSSecLeavesTheCAOfAnotherNamespace(t *testing.T) {
	env := testhelper.Setup(t)
	env.InstallFile("../../testdata/nodes_info.json", "var/nodes_info.json")
	env.InstallFile("../../testdata/cluster.conf", "etc/cluster.conf")
	_, err := object.SetClusterConfig()
	require.NoError(t, err)

	ca, err := object.NewSec(caPath, object.WithVolatile(false))
	require.NoError(t, err)
	require.NoError(t, ca.GenCert())
	ownCA := naming.Path{Namespace: "foo", Kind: naming.KindSec, Name: "myca"}
	sec, err := object.NewSec(ownCA, object.WithVolatile(false))
	require.NoError(t, err)
	require.NoError(t, sec.GenCert())

	names := func(p naming.Path) []string {
		sec, err := object.NewSec(p, object.WithVolatile(true))
		require.NoError(t, err)
		b, err := sec.DecodeKey("certificate")
		require.NoError(t, err)
		block, _ := pem.Decode(b)
		require.NotNil(t, block)
		cert, err := x509.ParseCertificate(block.Bytes)
		require.NoError(t, err)
		return cert.DNSNames
	}
	lsnr := &T{log: plog.NewDefaultLogger()}
	for _, tc := range []struct {
		name, ca string
		renewed  bool
	}{
		{"web", caPath.String(), false},
		{"own", ownCA.String(), true},
		{"self", "", true},
	} {
		p := naming.Path{Namespace: "foo", Kind: naming.KindSec, Name: tc.name}
		conf := "[DEFAULT]\nalt_names = web.example.com\n"
		if tc.ca != "" {
			conf += "ca = " + tc.ca + "\n"
		}
		sec, err := object.NewSec(p, object.WithConfigData([]byte(conf)))
		require.NoError(t, err)
		require.NoError(t, sec.GenCert())
		require.NoError(t, sec.Config().Set(*keyop.New(key.New("DEFAULT", "alt_names"), keyop.Set, "node1", 0)))
		lsnr.renewTLSSec(context.Background(), p)
		if tc.renewed {
			assert.Equal(t, []string{"node1"}, names(p), tc.name)
		} else {
			assert.Equal(t, []string{"web.example.com"}, names(p), tc.name)
		}
	}
}
