package resiphost

import (
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A netmask is a prefix length of the family of the address, or a
// contiguous dotted ipv4 mask: no other value is a mask of the address, and
// none falls back to an empty mask, which added the address in /0.
func TestParseMask(t *testing.T) {
	for _, c := range []struct {
		s    string
		bits int
		ones int
	}{
		{"24", 32, 24},
		{"32", 32, 32},
		{"255.255.252.0", 32, 22},
		{"64", 128, 64},
		{"128", 128, 128},
	} {
		m, err := parseMask(c.s, c.bits)
		require.NoError(t, err, c.s)
		ones, bits := m.Size()
		assert.Equal(t, c.ones, ones, c.s)
		assert.Equal(t, c.bits, bits, c.s)
	}
	for _, c := range []struct {
		s    string
		bits int
	}{
		{"0", 32},
		{"33", 32},
		{"-1", 32},
		{"129", 128},
		{"255.0.255.0", 32},
		{"0.0.0.0", 32},
		{"255.255.255", 32},
		{"255.255.255.0", 128},
		{"abc", 32},
	} {
		_, err := parseMask(c.s, c.bits)
		assert.Error(t, err, "%s for %d bits", c.s, c.bits)
	}
	assert.NoError(t, validateNetmask("64"), "a prefix length of an ipv6 address, the family known at the start")
	assert.NoError(t, validateNetmask("255.255.255.0"))
	assert.EqualError(t, validateNetmask("255.0.255.0"), "netmask 255.0.255.0 is no contiguous ipv4 mask")
	assert.Error(t, validateNetmask("0"))
	assert.Error(t, validateNetmask("200"))
}

// The mask guessed from the interface is the one of the interface without
// the label of the dev keyword, and none is an error, not an empty mask.
func TestDefaultMaskOfALabelledDev(t *testing.T) {
	r := &T{Dev: "lo:7"}
	m, err := r.defaultMask(32)
	if assert.NoError(t, err) {
		ones, _ := m.Size()
		assert.Equal(t, 8, ones)
	}
	r = &T{Dev: "nosuchdev0:1"}
	_, err = r.defaultMask(32)
	assert.ErrorContains(t, err, "netmask not set")
}

// The stop removes the address with the prefix length recorded at its
// start, for the address recorded only.
func TestParseAdded(t *testing.T) {
	ip := net.ParseIP("192.0.2.10")
	ones, ok := parseAdded("192.0.2.10/24\n", ip)
	assert.True(t, ok)
	assert.Equal(t, 24, ones)
	_, ok = parseAdded("192.0.2.11/24\n", ip)
	assert.False(t, ok, "the record of another address")
	_, ok = parseAdded("", ip)
	assert.False(t, ok)
	ones, ok = parseAdded("fd01::5/64", net.ParseIP("fd01::5"))
	assert.True(t, ok)
	assert.Equal(t, 64, ones)
}
