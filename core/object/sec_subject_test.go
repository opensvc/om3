package object

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/keyop"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/testhelper"
)

func setupSubjectTest(t *testing.T) {
	t.Helper()
	env := testhelper.Setup(t)
	env.InstallFile("../../testdata/nodes_info.json", "var/nodes_info.json")
	env.InstallFile("../../testdata/cluster.conf", "etc/cluster.conf")
	_, err := SetClusterConfig()
	require.NoError(t, err)
}

func certOf(t *testing.T, o Sec) *x509.Certificate {
	t.Helper()
	b, err := o.DecodeKey("certificate")
	require.NoError(t, err)
	cert, err := certFromPEM(b)
	require.NoError(t, err)
	return cert
}

// A keyword not set leaves its attribute out of the subject, rather than
// empty, which X.520 refuses.
func TestSubjectLeavesTheUnsetAttributesOut(t *testing.T) {
	setupSubjectTest(t)
	ca, err := NewSec(naming.Path{Name: "ca", Kind: naming.KindSec, Namespace: "ns1"}, WithConfigData([]byte("[DEFAULT]\ncn = cluster1 CA\no = OpenSVC\nbits = 2048\n")))
	require.NoError(t, err)
	require.NoError(t, ca.GenCert())
	assert.Equal(t, "CN=cluster1 CA,O=OpenSVC", certOf(t, ca).Subject.String())

	web, err := NewSec(naming.Path{Name: "web", Kind: naming.KindSec, Namespace: "ns1"}, WithConfigData([]byte("[DEFAULT]\nca = ns1/sec/ca\ncn = web.example.com\nbits = 2048\n")))
	require.NoError(t, err)
	require.NoError(t, web.GenCert())
	cert := certOf(t, web)
	assert.Equal(t, "CN=web.example.com", cert.Subject.String())
	assert.Equal(t, "CN=cluster1 CA,O=OpenSVC", cert.Issuer.String())
}

// A ca issued before the unset attributes were left out keeps its subject,
// empty attributes included, when renewed with the keywords it was issued
// with: it is the issuer of the certificates it signed. A keyword changed
// since gives the renewal the subject it says.
func TestRenewKeepsALegacySubject(t *testing.T) {
	setupSubjectTest(t)
	o, err := NewSec(naming.Path{Name: "ca", Kind: naming.KindSec, Namespace: "ns1"}, WithConfigData([]byte("[DEFAULT]\nbits = 2048\n")))
	require.NoError(t, err)
	s := o

	// The certificate an older agent issued, with each attribute empty.
	priv, err := s.getPriv()
	require.NoError(t, err)
	tmpl := x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               s.legacySubject(),
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	require.NoError(t, err)
	require.NoError(t, s.setCert(der))
	legacy := certOf(t, o).RawSubject
	require.Equal(t, []string{""}, certOf(t, o).Subject.Country, "the legacy subject holds empty attributes")

	require.NoError(t, o.GenCert())
	cert := certOf(t, o)
	assert.Equal(t, legacy, cert.RawSubject, "the renewal keeps the subject")
	assert.Equal(t, legacy, cert.RawIssuer, "and issues itself with it")

	require.NoError(t, s.config.Set(*keyop.Parse("cn=cluster1 CA")))
	require.NoError(t, o.GenCert())
	assert.Equal(t, "CN=cluster1 CA", certOf(t, o).Subject.String(), "a keyword changed gives the subject it says")
}

// A self-signed ca issued before the sec recorded its serial numbers, as a
// ca migrated from v2, with the empty attributes of the subject then, is the
// sec's own: its renewal, due within the window, renews it, and keeps its
// subject, which the certificates it signed name as their issuer.
func TestRenewALegacyCAWithNoSerialNumber(t *testing.T) {
	setupSubjectTest(t)
	o, err := NewSec(naming.Path{Name: "ca", Kind: naming.KindSec, Namespace: "ns1"}, WithConfigData([]byte("[DEFAULT]\nbits = 2048\n")))
	require.NoError(t, err)
	priv, err := o.getPriv()
	require.NoError(t, err)
	tmpl := x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               o.legacySubject(),
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	require.NoError(t, err)
	require.NoError(t, o.setCert(der))
	_, err = o.DecodeKey("serial_number")
	require.Error(t, err, "no serial number recorded")
	legacy := certOf(t, o).RawSubject

	b, err := o.DecodeKey("certificate")
	require.NoError(t, err)
	issued, err := o.issuedCertificate(b)
	require.NoError(t, err)
	assert.True(t, issued, "the legacy subject is the sec's own")

	r, err := o.RenewCertificate(context.Background(), CertificateRenewOptions{RenewBefore: 48 * time.Hour})
	require.NoError(t, err)
	assert.True(t, r.Renewed, r.Reason)
	assert.Equal(t, legacy, certOf(t, o).RawSubject, "and keeps its subject")
}

// The email keyword is the emailAddress attribute ending the subject, an
// IA5String, as v2 and openssl issued it, in the certificate and in the
// signing request. A ca issued before keeps its subject without it, the
// issuer of the certificates it signed, and a leaf takes it at its renewal.
func TestSubjectEmailAddress(t *testing.T) {
	setupSubjectTest(t)
	ca, err := NewSec(naming.Path{Name: "ca", Kind: naming.KindSec, Namespace: "ns1"}, WithConfigData([]byte("[DEFAULT]\ncn = cluster1 CA\no = OpenSVC\nbits = 2048\n")))
	require.NoError(t, err)
	require.NoError(t, ca.GenCert())
	web, err := NewSec(naming.Path{Name: "web", Kind: naming.KindSec, Namespace: "ns1"}, WithConfigData([]byte("[DEFAULT]\nca = ns1/sec/ca\ncn = web.example.com\nc = FR\nemail = admin@example.com\nbits = 2048\n")))
	require.NoError(t, err)
	require.NoError(t, web.GenCert())
	cert := certOf(t, web)
	// String() encodes an attribute it does not name from its value
	// parsed, as an UTF8String, and out of order: the raw subject says
	// both.
	assert.True(t, bytes.HasSuffix(cert.RawSubject, append([]byte{0x16, 0x11}, "admin@example.com"...)), "an IA5String, ending the subject: %x", cert.RawSubject)
	names := cert.Subject.Names
	require.NotEmpty(t, names)
	assert.Equal(t, oidEmailAddress, names[len(names)-1].Type)
	assert.Equal(t, "admin@example.com", names[len(names)-1].Value)
	b, err := web.DecodeKey("certificate")
	require.NoError(t, err)
	issued, err := web.issuedCertificate(b)
	require.NoError(t, err)
	assert.True(t, issued)

	csr, err := web.GenCertificateSigningRequest()
	require.NoError(t, err)
	req, err := x509.ParseCertificateRequest(pemBytes(t, csr))
	require.NoError(t, err)
	assert.Equal(t, cert.RawSubject, req.RawSubject, "the request has the subject of the certificate")

	// A ca and a leaf issued before the email was in the subject.
	before := certOf(t, ca).RawSubject
	require.NoError(t, ca.config.Set(*keyop.Parse("email=pki@example.com")))
	require.NoError(t, ca.GenCert())
	assert.Equal(t, before, certOf(t, ca).RawSubject, "a ca keeps its subject")
	leaf, err := NewSec(naming.Path{Name: "leaf", Kind: naming.KindSec, Namespace: "ns1"}, WithConfigData([]byte("[DEFAULT]\nca = ns1/sec/ca\ncn = leaf.example.com\nbits = 2048\n")))
	require.NoError(t, err)
	require.NoError(t, leaf.GenCert())
	assert.Equal(t, before, certOf(t, leaf).RawIssuer, "and the certificates it signs name it as they did")
	require.NoError(t, leaf.config.Set(*keyop.Parse("email=leaf@example.com")))
	require.NoError(t, leaf.GenCert())
	assert.Contains(t, certOf(t, leaf).Subject.String(), "1.2.840.113549.1.9.1=", "a leaf takes the email")
}

func pemBytes(t *testing.T, b []byte) []byte {
	t.Helper()
	block, _ := pem.Decode(b)
	require.NotNil(t, block)
	return block.Bytes
}
