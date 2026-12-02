package netif

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The addresses the host holds come first, each part keeping its order.
func TestLocalFirst(t *testing.T) {
	prev := IsLocalAddr
	IsLocalAddr = func(s string) bool { return s == "10.29.0.12" }
	defer func() { IsLocalAddr = prev }()
	assert.Equal(t, []string{"10.29.0.12", "10.29.0.11", "10.29.0.13"}, LocalFirst([]string{"10.29.0.11", "10.29.0.12", "10.29.0.13"}))
	assert.Equal(t, []string{"10.29.0.11", "10.29.0.13"}, LocalFirst([]string{"10.29.0.11", "10.29.0.13"}))
}

// The loopback is an address of the host, a documentation address is not.
func TestIsLocalAddr(t *testing.T) {
	assert.True(t, IsLocalAddr("127.0.0.1"))
	assert.False(t, IsLocalAddr("192.0.2.53"))
	assert.False(t, IsLocalAddr("not an address"))
}
