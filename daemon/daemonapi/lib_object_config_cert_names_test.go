package daemonapi

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A write giving system/sec/cert alt_names not naming every cluster node is
// refused, the other names going to a sec of listener.tls_secs. alt_names
// left as they were do not refuse a write of another keyword.
func TestCertAltNamesRefusal(t *testing.T) {
	nodes := []string{"n1", "n2"}
	for _, c := range []struct {
		current, body string
		refused       bool
	}{
		{"", "[DEFAULT]\n", false},
		{"", "[DEFAULT]\nalt_names = {clusternodes}\n", false},
		{"", "[DEFAULT]\nalt_names = {clusternodes} vip.example.com\n", false},
		{"", "[DEFAULT]\nalt_names = n1 N2 vip.example.com\n", false},
		{"", "[DEFAULT]\nalt_names = vip.example.com\n", true},
		{"", "[DEFAULT]\nalt_names = n1 vip.example.com\n", true},
		// {clusternodes} within a word joins a node to the text around,
		// and a comma does not split the names.
		{"", "[DEFAULT]\nalt_names = x{clusternodes}y\n", true},
		{"", "[DEFAULT]\nalt_names = foo{clusternodes}\n", true},
		{"", "[DEFAULT]\nalt_names = {clusternodes},vip.example.com\n", true},
		{"", "[DEFAULT]\nalt_names = n1,n2\n", true},
		{"[DEFAULT]\nalt_names = vip.example.com\n", "[DEFAULT]\nalt_names = vip.example.com\ncn = c1\n", false},
		{"[DEFAULT]\nalt_names = {clusternodes}\n", "[DEFAULT]\nalt_names = vip.example.com\n", true},
	} {
		s := certAltNamesRefusal([]byte(c.current), []byte(c.body), nodes)
		assert.Equal(t, c.refused, s != "", "%q -> %q: %s", c.current, c.body, s)
		if c.refused {
			assert.Contains(t, s, "listener.tls_secs")
		}
	}
}
