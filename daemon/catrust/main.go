// Package catrust makes the nodes of a cluster agree on one cluster ca when
// each bootstrapped its own, as the nodes of a v2 cluster with no ca do on
// their upgrade: their peers refuse each other's certificate and node token
// until they share one.
//
// A node bootstrapping its ca on a cluster of more than one node writes a
// marker, and says its trust new in its hb messages, with the fingerprint
// and the not before of its ca. Among the nodes of new cas, the ca of the
// earliest not before wins, then the one of the lowest node name: the
// others adopt it, fetched from a node holding it. A node removes its
// marker, and says its trust established, once every cluster node says the
// same ca.
package catrust

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"os"
)

// Fingerprint returns the hex sha256 of the der of a certificate.
func Fingerprint(c *x509.Certificate) string {
	sum := sha256.Sum256(c.Raw)
	return hex.EncodeToString(sum[:])
}

// FirstCertificate returns the first certificate of a pem chain.
func FirstCertificate(b []byte) (*x509.Certificate, error) {
	for {
		var block *pem.Block
		block, b = pem.Decode(b)
		if block == nil {
			return nil, fmt.Errorf("no certificate in the pem data")
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		return x509.ParseCertificate(block.Bytes)
	}
}

// FirstCertificateOfFile returns the first certificate of the pem chain of
// the file p.
func FirstCertificateOfFile(p string) (*x509.Certificate, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	c, err := FirstCertificate(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	return c, nil
}
