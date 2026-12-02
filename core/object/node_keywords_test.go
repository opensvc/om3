package object

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/util/key"
)

// The node and cluster stores are not the core objects store, so a keyword
// declared there has to be declared here too. These are the ones the agent
// writes itself, or accepts in any section.
func TestNodeAndClusterKeywordLookup(t *testing.T) {
	cases := map[string]struct {
		store keywords.Store
		kind  naming.Kind
		key   key.T
	}{
		"the uuid the agent writes in node.conf": {
			store: NodeKeywordStore,
			kind:  naming.KindInvalid,
			key:   key.Parse("id"),
		},
		"the uuid the agent writes in cluster.conf": {
			store: ccfgKeywordStore,
			kind:  naming.KindCcfg,
			key:   key.Parse("id"),
		},
		"a node.conf DEFAULT comment": {
			store: NodeKeywordStore,
			kind:  naming.KindInvalid,
			key:   key.Parse("comment"),
		},
		"a node.conf section comment": {
			store: NodeKeywordStore,
			kind:  naming.KindInvalid,
			key:   key.Parse("node.comment"),
		},
		"a cluster.conf DEFAULT comment": {
			store: ccfgKeywordStore,
			kind:  naming.KindCcfg,
			key:   key.Parse("comment"),
		},
		"a cluster.conf driver section comment": {
			store: ccfgKeywordStore,
			kind:  naming.KindCcfg,
			key:   key.Parse("hb#1.comment"),
		},
		"the name listener.openid_issuer had before the rename": {
			store: ccfgKeywordStore,
			kind:  naming.KindCcfg,
			key:   key.Parse("listener.openid_authority"),
		},
	}
	for title, c := range cases {
		t.Run(title, func(t *testing.T) {
			require.NotNil(t, keywordLookup(c.store, c.key, c.kind, ""))
		})
	}
}

// A dns port above 65535 is refused, a negative listener.dns_port, serving
// the zones on no port, is not.
func TestValidDNSPort(t *testing.T) {
	for _, v := range []string{"53", "953", "65535", "0", "-1"} {
		require.NoError(t, validDNSPort(v), v)
	}
	for _, v := range []string{"65536", "100000", "x"} {
		require.Error(t, validDNSPort(v), v)
	}
}

// The dns settings of the cluster are refused when the zones could not be
// served with them: a link-local or zoned address of the primary, a zone
// no record could be made under, a contact the SOA can not name.
func TestTheDNSSettingsAreValidated(t *testing.T) {
	for _, v := range []string{"0", "953", "64953", "4294967294"} {
		require.NoError(t, validDNSUID(v), v)
	}
	for _, v := range []string{"-1", "4294967295", "4294967296", "4294967297", "x", ""} {
		require.Error(t, validDNSUID(v), v)
	}
	for _, v := range []string{"1h", "65s", "90", "136y"} {
		require.NoError(t, validDNSExpire(v), v)
	}
	for _, v := range []string{"30", "500ms", "64s", "137y"} {
		require.Error(t, validDNSExpire(v), v)
	}
	for _, v := range []string{"127.0.0.1", "::1", "10.0.0.1", "fd00::1", "localhost"} {
		require.NoError(t, validDNSAddr(v), v)
	}
	for _, v := range []string{"fe80::1", "fe80::1%eth0", "::1%lo"} {
		require.Error(t, validDNSAddr(v), v)
	}
	for _, v := range []string{"cluster1", "prod1.example.com", "prod1.example.com.", "Prod1.Example.com"} {
		require.NoError(t, validDNSZone(v), v)
	}
	for _, v := range []string{"bad/zone", "bad zone", "a..b", "Ünï.com"} {
		require.Error(t, validDNSZone(v), v)
	}
	// 242 characters leave room for hostmaster., 243 do not
	label := strings.Repeat("a", 59)
	longest := strings.Join([]string{label, label, label, label}, ".") + ".bb"
	require.Len(t, longest, 242)
	require.NoError(t, validDNSZone(longest))
	require.Error(t, validDNSZone(longest+"b"))
	for _, v := range []string{"dns-admin@example.com", "first.last+dns@example.com", "hostmaster.example.com"} {
		require.NoError(t, validDNSContact(v), v)
	}
	for _, v := range []string{"John Doe <a@b.c>", "a b@example.com", "x@", "@example.com", "bad@@example.com", "a;b@example.com"} {
		require.Error(t, validDNSContact(v), v)
	}
}
