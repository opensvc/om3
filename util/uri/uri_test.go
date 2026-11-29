package uri

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// What the cluster configures is written before the default rules, which
// refuse the rest as they did; rules that do not parse refuse everything.
func TestPolicyRules(t *testing.T) {
	saved := PolicyRules
	defer func() { PolicyRules = saved }()

	const local = "http://127.0.0.1/a.img"
	for name, tc := range map[string]struct {
		sources, endpoints string
		allowed            bool
	}{
		"nothing":          {"", "", false},
		"the url alone":    {"allow url http://127.0.0.1/*", "", false},
		"the range alone":  {"", "allow address 127.0.0.0/8", false},
		"another url":      {"allow url https://images.example.com/*", "allow address 127.0.0.0/8", false},
		"the url in range": {"allow url http://127.0.0.1/*", "allow address 127.0.0.0/8", true},
		"another use":      {"allow url http://127.0.0.1/*", "allow address 127.0.0.0/8 for iscsi", false},
		"unreadable":       {"allow url http://127.0.0.1/*", "allow address 127.0.0.0/33", false},
	} {
		PolicyRules = func() (string, string) { return tc.sources, tc.endpoints }
		_, err := SafeHttpClient(local)
		assert.Equal(t, tc.allowed, err == nil, "%s: %v", name, err)
	}

	PolicyRules = nil
	_, err := SafeHttpClient(local)
	assert.Error(t, err, "a client with no cluster keeps the default rules")
}

// "random" generates a password, as /dev/urandom still does, deprecated: the
// command warns to write random instead.
func TestReadAllFromRandom(t *testing.T) {
	for _, from := range []string{FromRandom, "/dev/urandom"} {
		m, err := ReadAllFrom(from)
		assert.NoError(t, err, from)
		assert.Len(t, m, 1, from)
		assert.Len(t, m[""], 32, from)
	}
	replacement, ok := DeprecatedFrom("/dev/urandom")
	assert.True(t, ok)
	assert.Equal(t, FromRandom, replacement)
	_, ok = DeprecatedFrom(FromRandom)
	assert.False(t, ok)
}
