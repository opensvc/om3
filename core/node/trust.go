package node

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"time"
)

type (
	// TrustState is where a node is in sharing the cluster ca with its
	// peers.
	TrustState string

	// Trust is what a node says of its cluster ca in its hb messages, so
	// that the nodes of a cluster upgraded from a v2 with no ca, each of
	// which bootstrapped its own, agree on one.
	//
	// The hb messages are encrypted with the hb secret, not
	// authenticated: a trust is signed with the cluster secret, see MAC.
	Trust struct {
		State TrustState `json:"state"`

		// CAFingerprint is the hex sha256 of the der of the certificate
		// of system/sec/ca.
		CAFingerprint string `json:"ca_fingerprint,omitempty"`

		// CertFingerprint is the hex sha256 of the der of the leaf
		// certificate of system/sec/cert, the one the listener presents
		// and the node presents as a client.
		CertFingerprint string `json:"cert_fingerprint,omitempty"`

		// CANotBefore is the not before of the certificate of
		// system/sec/ca: among the nodes of new cas, the one of the
		// earliest wins.
		CANotBefore time.Time `json:"ca_not_before,omitzero"`

		// MAC is the hex hmac-sha256, keyed by the cluster secret, of the
		// node saying the trust and of the fields above: the hb messages
		// are encrypted with the hb secret, not authenticated, and a node
		// holding the hb secret alone, as after its rotation, does not
		// hold the cluster secret. A trust whose mac is not the one the
		// cluster secret of the reader makes is ignored.
		MAC string `json:"mac,omitempty"`
	}
)

const (
	// TrustPending is the state of a node whose listener has not yet
	// installed the ca: what it will say is not known yet.
	TrustPending TrustState = "pending"

	// TrustNew is the state of a node that bootstrapped its ca, on a
	// cluster of more than one node, and has not yet seen every cluster
	// node announce the same ca.
	TrustNew TrustState = "new"

	// TrustEstablished is the state of a node whose ca is the cluster ca:
	// migrated from v2, fetched at join, or agreed on by every node.
	TrustEstablished TrustState = "established"
)

// mac returns the hmac-sha256, keyed by secret, of the trust nodename says,
// each field prefixed by its length, so that no two trusts read the same.
func (t Trust) mac(nodename, secret string) []byte {
	h := hmac.New(sha256.New, []byte(secret))
	write := func(s string) {
		_ = binary.Write(h, binary.BigEndian, uint32(len(s)))
		_, _ = h.Write([]byte(s))
	}
	write("om3 node trust")
	write(nodename)
	write(string(t.State))
	write(t.CAFingerprint)
	write(t.CertFingerprint)
	var notBefore string
	if !t.CANotBefore.IsZero() {
		notBefore = t.CANotBefore.UTC().Format(time.RFC3339Nano)
	}
	write(notBefore)
	return h.Sum(nil)
}

// Signed returns the trust nodename says, with its mac keyed by the cluster
// secret.
func (t Trust) Signed(nodename, secret string) Trust {
	t.MAC = hex.EncodeToString(t.mac(nodename, secret))
	return t
}

// Verify tells the mac of the trust nodename says is the one the cluster
// secret makes.
func (t Trust) Verify(nodename, secret string) bool {
	if secret == "" {
		return false
	}
	got, err := hex.DecodeString(t.MAC)
	if err != nil {
		return false
	}
	return hmac.Equal(got, t.mac(nodename, secret))
}

func (t *Trust) DeepCopy() *Trust {
	if t == nil {
		return nil
	}
	n := *t
	return &n
}

// IsDefinitive tells a state that no longer changes by itself: the one of
// a node whose listener installed its ca.
func (t TrustState) IsDefinitive() bool {
	return t == TrustNew || t == TrustEstablished
}
