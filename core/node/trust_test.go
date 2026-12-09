package node

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// The mac of a trust holds the node saying it and every field, keyed by the
// cluster secret: a change of any of them, or another secret, fails it.
func TestTrustMAC(t *testing.T) {
	trust := Trust{
		State:           TrustNew,
		CAFingerprint:   "ca1",
		CertFingerprint: "cert1",
		CANotBefore:     time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC),
	}
	signed := trust.Signed("n1", "secret")
	assert.True(t, signed.Verify("n1", "secret"))
	// the not before read back in another location is the same instant
	local := signed
	local.CANotBefore = signed.CANotBefore.Local()
	assert.True(t, local.Verify("n1", "secret"))

	assert.False(t, signed.Verify("n2", "secret"), "another node")
	assert.False(t, signed.Verify("n1", "another"), "another secret")
	assert.False(t, signed.Verify("n1", ""), "no secret")
	assert.False(t, trust.Verify("n1", "secret"), "unsigned")
	for name, change := range map[string]func(*Trust){
		"state":      func(v *Trust) { v.State = TrustEstablished },
		"ca":         func(v *Trust) { v.CAFingerprint = "ca2" },
		"cert":       func(v *Trust) { v.CertFingerprint = "cert2" },
		"not before": func(v *Trust) { v.CANotBefore = v.CANotBefore.Add(time.Second) },
	} {
		v := signed
		change(&v)
		assert.False(t, v.Verify("n1", "secret"), name)
	}

	// the fields are length prefixed: moving bytes from one to the next
	// changes the mac
	a := Trust{CAFingerprint: "ab", CertFingerprint: "c"}.Signed("n1", "secret")
	b := Trust{CAFingerprint: "a", CertFingerprint: "bc"}
	b.MAC = a.MAC
	assert.False(t, b.Verify("n1", "secret"))
}
