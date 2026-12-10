package listener

import (
	"crypto/tls"
	"crypto/x509"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/daemon/catrust"
	"github.com/opensvc/om3/v3/testhelper"
)

// The ca fetched from a peer is installed only when its keys decrypt with
// the cluster secret of this node, its certificate is the one the peer
// says, of a ca, and its private key the one of its certificate.
func TestCheckCA(t *testing.T) {
	env := testhelper.Setup(t)
	env.InstallFile("../../testdata/nodes_info.json", "var/nodes_info.json")
	env.InstallFile("../../testdata/cluster.conf", "etc/cluster.conf")
	_, err := object.SetClusterConfig()
	require.NoError(t, err)

	ca, err := object.NewSec(caPath, object.WithVolatile(false))
	require.NoError(t, err)
	require.NoError(t, ca.GenCert())
	chain, err := ca.DecodeKey("certificate_chain")
	require.NoError(t, err)
	caCert, err := catrust.FirstCertificate(chain)
	require.NoError(t, err)
	fingerprint := catrust.Fingerprint(caCert)

	// The fetched file is a copy, as the one of a peer.
	fetched := filepath.Join(t.TempDir(), "ca.conf")
	b, err := os.ReadFile(caPath.ConfigFile())
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(fetched, b, 0o600))

	assert.NoError(t, checkCA(fetched, fingerprint))
	assert.ErrorContains(t, checkCA(fetched, "another"), "not the one the node says")

	// A certificate that is not one of a ca is refused, its fingerprint
	// the one said.
	cert, err := object.NewSec(certPath, object.WithConfigData([]byte("[DEFAULT]\nca = "+caPath.String()+"\n")))
	require.NoError(t, err)
	require.NoError(t, cert.GenCert())
	certChain, err := cert.DecodeKey("certificate_chain")
	require.NoError(t, err)
	leaf, err := catrust.FirstCertificate(certChain)
	require.NoError(t, err)
	b, err = os.ReadFile(certPath.ConfigFile())
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(fetched, b, 0o600))
	assert.ErrorContains(t, checkCA(fetched, catrust.Fingerprint(leaf)), "not one of a ca")

	// Keys this node can not decrypt are refused.
	require.NoError(t, os.WriteFile(fetched, []byte("[DEFAULT]\n[data]\ncertificate_chain = garbage\nprivate_key = garbage\n"), 0o600))
	assert.Error(t, checkCA(fetched, fingerprint))
}

// The server is accepted presenting the certificate its hb messages say
// alone.
func TestPinCertificate(t *testing.T) {
	cert := &x509.Certificate{Raw: []byte("the certificate of n1")}
	verify := pinCertificate(catrust.Fingerprint(cert))
	assert.NoError(t, verify(tls.ConnectionState{PeerCertificates: []*x509.Certificate{cert}}))
	assert.Error(t, verify(tls.ConnectionState{PeerCertificates: []*x509.Certificate{{Raw: []byte("another")}}}))
	assert.Error(t, verify(tls.ConnectionState{}))
}

// A certificate not signed by the ca installed, as the one of a node that
// installed the ca it adopted but stopped before issuing it again, is seen,
// and issued again.
func TestCertSignedByCA(t *testing.T) {
	env := testhelper.Setup(t)
	env.InstallFile("../../testdata/nodes_info.json", "var/nodes_info.json")
	env.InstallFile("../../testdata/cluster.conf", "etc/cluster.conf")
	_, err := object.SetClusterConfig()
	require.NoError(t, err)

	ca, err := object.NewSec(caPath, object.WithVolatile(false))
	require.NoError(t, err)
	require.NoError(t, ca.GenCert())
	cert, err := object.NewSec(certPath, object.WithConfigData([]byte("[DEFAULT]\nca = "+caPath.String()+"\n")))
	require.NoError(t, err)
	require.NoError(t, cert.GenCert())
	assert.NoError(t, certSignedByCA())

	// another ca installed, as adopted: GenCert keeps the private key of
	// a sec, a new sec makes another
	require.NoError(t, os.Remove(caPath.ConfigFile()))
	ca, err = object.NewSec(caPath, object.WithVolatile(false))
	require.NoError(t, err)
	require.NoError(t, ca.GenCert())
	assert.ErrorContains(t, certSignedByCA(), "not signed by")

	require.NoError(t, reissueCert())
	assert.NoError(t, certSignedByCA())
}

// A certificate of system/sec/cert not meant to be signed by system/sec/ca,
// as one self-signed or imported, is kept, not issued again.
func TestCertOfAnotherCAIsKept(t *testing.T) {
	env := testhelper.Setup(t)
	env.InstallFile("../../testdata/nodes_info.json", "var/nodes_info.json")
	env.InstallFile("../../testdata/cluster.conf", "etc/cluster.conf")
	_, err := object.SetClusterConfig()
	require.NoError(t, err)

	ca, err := object.NewSec(caPath, object.WithVolatile(false))
	require.NoError(t, err)
	require.NoError(t, ca.GenCert())
	cert, err := object.NewSec(certPath, object.WithVolatile(false))
	require.NoError(t, err)
	require.NoError(t, cert.GenCert(), "self-signed, no ca keyword")
	before, err := os.ReadFile(certPath.ConfigFile())
	require.NoError(t, err)

	assert.ErrorIs(t, certSignedByCA(), errCertOfAnotherCA)
	assert.ErrorIs(t, reissueCert(), errCertOfAnotherCA)
	after, err := os.ReadFile(certPath.ConfigFile())
	require.NoError(t, err)
	assert.Equal(t, before, after, "kept")
}

// An attempt failed is retried after a second, then twice the delay at each
// failure up to the check interval, whatever the ticker: the first retry of
// an adoption refused by a peer just started comes a second later, not on
// the second tick. A success starts the delays again, two attempts a
// second apart at least, and the failures are counted again from it.
func TestCAAttemptPacer(t *testing.T) {
	var p caAttemptPacer
	now := time.Now()
	require.True(t, p.due(now), "the first attempt")
	var delays []time.Duration
	for range 6 {
		delays = append(delays, p.failed(now))
	}
	require.Equal(t, 6, p.failures)
	require.Equal(t, []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 10 * time.Second, 10 * time.Second}, delays)
	require.False(t, p.due(now.Add(9*time.Second)))
	require.True(t, p.due(now.Add(10*time.Second)))

	p.succeeded(now)
	require.False(t, p.due(now.Add(500*time.Millisecond)), "two attempts a second apart at least")
	require.True(t, p.due(now.Add(time.Second)))
	require.Zero(t, p.failures)
	require.Equal(t, time.Second, p.failed(now), "the delays start again")
	require.Equal(t, 1, p.failures, "a first failure, said as an information")
}
