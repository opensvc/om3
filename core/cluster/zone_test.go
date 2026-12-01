package cluster

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The cluster zone is cluster.dns_zone, without its final dot, else the
// cluster name.
func TestZone(t *testing.T) {
	assert.Equal(t, "c1", (&Config{Name: "c1"}).Zone())
	assert.Equal(t, "prod1.example.com", (&Config{Name: "c1", DNSZone: "prod1.example.com."}).Zone())
}
