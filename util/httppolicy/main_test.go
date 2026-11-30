package httppolicy

import (
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// rules returns the rules of a list, one per line.
func rules(t *testing.T, kind listKind, lines ...string) Rules {
	t.Helper()
	keyword := EndpointsKeyword
	if kind == listSources {
		keyword = SourcesKeyword
	}
	l, err := parse(keyword, kind, strings.Join(lines, "\n"))
	require.NoError(t, err)
	return l
}

func TestCheck(t *testing.T) {
	cases := []struct {
		name        string
		inputURL    string
		expectedErr bool
	}{
		{
			name:        "allows_https_github_relay_v3_config_path",
			inputURL:    "https://raw.githubusercontent.com/opensvc/opensvc_templates/refs/heads/main/relay-v3/relay-v3.conf",
			expectedErr: false,
		},
		{
			name:        "allows_https_github_host_only",
			inputURL:    "https://www.github.com",
			expectedErr: false,
		},
		{
			name:        "allows_https_github_host_with_trailing_slash",
			inputURL:    "https://www.github.com/",
			expectedErr: false,
		},
		{
			name:        "rejects_http_scheme",
			inputURL:    "http://raw.githubusercontent.com/opensvc/opensvc_templates/refs/heads/main/relay-v3/relay-v3.conf",
			expectedErr: true,
		},
		{
			name:        "rejects_file_scheme_with_empty_host",
			inputURL:    "file:///tmp/foo",
			expectedErr: true,
		},
		{
			name:        "rejects_disallowed_port_on_allowlisted_host_path",
			inputURL:    "https://github.com:666/opensvc/om3",
			expectedErr: true,
		},
		{
			name:        "allows_exception_url_with_port_and_path",
			inputURL:    "https://github.com:8888/opensvc/om3",
			expectedErr: false,
		},
		{
			name:        "allows_subpath_under_allowlisted_path",
			inputURL:    "https://github.com:8888/opensvc/om3/bar",
			expectedErr: false,
		},
		{
			name:        "allows_normalized_path_within_allowlisted_path",
			inputURL:    "https://github.com:8888/opensvc/om3/../om3/bar",
			expectedErr: false,
		},
		{
			name:        "rejects_normalized_path_outside_allowlisted_path",
			inputURL:    "https://github.com:8888/opensvc/om3/../oc3/bar",
			expectedErr: true,
		},
		{
			name:        "rejects_escaped_dotdot_path_escape",
			inputURL:    "https://github.com:8888/opensvc/om3/%2e%2e/foo",
			expectedErr: true,
		},
		{
			name:        "rejects_path_prefix_without_separator",
			inputURL:    "https://github.com:8888/opensvc/om3foo",
			expectedErr: true,
		},
		{
			name:        "rejects_path_outside_allowlisted_prefix",
			inputURL:    "https://github.com:8888/opensvc/foo/bar",
			expectedErr: true,
		},
		{
			name:        "rejects_file_scheme_with_remote_style_host",
			inputURL:    "file://raw.githubusercontent.com/tmp/foo",
			expectedErr: true,
		},
		{
			name:        "rejects_unknown_scheme",
			inputURL:    "foo://raw.githubusercontent.com",
			expectedErr: true,
		},
		{
			name:        "rejects_disallowed_port_on_allowlisted_raw_github_host",
			inputURL:    "https://raw.githubusercontent.com:8888",
			expectedErr: true,
		},
		{
			name:        "rejects_non_allowlisted_host",
			inputURL:    "https://google.com",
			expectedErr: true,
		},
		{
			name:        "rejects_ipv4_loopback_resolved_from_localhost",
			inputURL:    "https://localhost",
			expectedErr: true,
		},
		{
			name:        "block_cidr",
			inputURL:    "https://127.0.0.3/foo",
			expectedErr: true,
		},
		{
			name:        "block_cidr_v4_mapped_v6",
			inputURL:    "https://[::ffff:127.0.0.3]/foo",
			expectedErr: true,
		},
		{
			name:        "allow_cidr_exception_v4_mapped_v6",
			inputURL:    "https://[::ffff:127.0.0.2]/foo",
			expectedErr: false,
		},
		{
			name:        "allow_cidr_exception",
			inputURL:    "https://127.0.0.2/foo",
			expectedErr: false,
		},
		{
			name:        "rejects_ipv6_loopback",
			inputURL:    "https://[::1]",
			expectedErr: true,
		},
		{
			name:        "rejects_ula_ipv6_cidr",
			inputURL:    "https://[fd7a:115c:a1e0:ab12:4843:cd96:626b:626b]",
			expectedErr: true,
		},
		{
			name:        "allows_ula_ipv6_cidr_exception",
			inputURL:    "https://[fd7a:115c:a1e0:ab12:4843:cd96:626b:430b]",
			expectedErr: false,
		},
		{
			name:        "rejects_private_ipv4_address",
			inputURL:    "https://10.0.0.1",
			expectedErr: true,
		},
		{
			name:        "rejects_unique_local_ipv6_address",
			inputURL:    "https://[fc00::1]",
			expectedErr: true,
		},
		{
			name:        "allows_public_ipv4_address",
			inputURL:    "https://8.8.8.8",
			expectedErr: false,
		},
		{
			name:        "rejects_malformed_url",
			inputURL:    ":/invalid-url",
			expectedErr: true,
		},
		{
			name:        "rejects_unresolvable_host",
			inputURL:    "https://invalid-host-lookup.opensvc.com/foo/bar",
			expectedErr: true,
		},
		{
			name:        "accepts_*.opensvc.com_with_/foo/bar",
			inputURL:    "https://www.opensvc.com/foo/bar",
			expectedErr: false,
		},
		{
			name:        "accepts_*.opensvc.com_with_/foo/bar/baz",
			inputURL:    "https://www.opensvc.com/foo/bar/baz",
			expectedErr: false,
		},
		{
			name:        "accepts_*.opensvc.com_with_/foo/bar/",
			inputURL:    "https://www.opensvc.com/foo/bar/baz/",
			expectedErr: false,
		},
		{
			name:        "rejects_*.opensvc.com_with_/foo",
			inputURL:    "https://www.opensvc.com/foo",
			expectedErr: true,
		},
		{
			name:        "rejects_*.opensvc.com_with_/foo1/bar",
			inputURL:    "https://www.opensvc.com/foo1/bar",
			expectedErr: true,
		},
		{
			name:        "rejects_https_url_with_empty_host",
			inputURL:    "https://",
			expectedErr: true,
		},
		{
			name:        "rejects_empty_url",
			inputURL:    "",
			expectedErr: true,
		},
		{
			name:        "rejects_relative_path",
			inputURL:    "foo/bar",
			expectedErr: true,
		},
		{
			name:        "rejects_dot_relative_path",
			inputURL:    "./bar/foo",
			expectedErr: true,
		},
	}

	t.Run("default rules and some written before them", func(t *testing.T) {
		sources := rules(t, listSources,
			"allow url https://8.8.8.8",
			"allow url https://github.com:8888/opensvc/om3",
			"allow url https://github.com:8888/opensvc/om3/*",
			"allow url https://www.github.com",
			// to verify loopback ranges
			"allow url https://localhost",
			"allow url https://[::1]",
			// wildcard exception
			"allow url https://*.opensvc.com/foo/bar*",
			"allow url https://127.0.0.2/foo",
			"allow url https://127.0.0.3/foo",
			"allow url https://[::ffff:127.0.0.2]/foo",
			"allow url https://[::ffff:127.0.0.3]/foo",
			"allow url https://[fd7a:115c:a1e0:ab12:4843:cd96:626b:626b]", // should be rejected by ula rule
			"allow url https://[fd7a:115c:a1e0:ab12:4843:cd96:626b:430b]", // should be accepted by an endpoint rule
		)
		endpoints := rules(t, listEndpoints,
			"allow address 127.0.0.10/32",
			"allow address 127.0.0.2/32",
			"allow address fd7a:115c:a1e0:ab12:4843:cd96:626b:430b/128",
		)
		v := New(sources, endpoints)
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				ip, port, err := v.Check(tc.inputURL)
				if tc.expectedErr {
					assert.Errorf(t, err, "expected error for %s", tc.inputURL)
				} else {
					t.Logf("url detected ip %s, port %s", ip, port)
					assert.NoError(t, err)
				}
			})
		}
	})

	t.Run("a policy denying any source rejects all urls", func(t *testing.T) {
		v := New(rules(t, listSources, "deny any"), nil)
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, _, err := v.Check(tc.inputURL)
				assert.Errorf(t, err, "Check url for %s", tc.inputURL)
			})
		}
	})
}

// The first rule matching decides: a range opened can be given a hole, and
// an endpoint rule is for the uses it names, all of them when it names none.
func TestEndpointRulesAreReadInOrder(t *testing.T) {
	v := New(nil, rules(t, listEndpoints,
		"deny address 10.0.5.10",
		"allow address 10.0.5.0/24 for fetch",
		"allow address 10.20.0.0/24 for iscsi nvmet",
		"deny address 8.8.8.8",
	))
	check := func(use, addr string) error {
		_, err := v.CheckAddresses(use, []net.IP{net.ParseIP(addr)})
		return err
	}
	assert.NoError(t, check(UseFetch, "10.0.5.11"))
	assert.ErrorContains(t, check(UseFetch, "10.0.5.10"), `"deny address 10.0.5.10", node.endpoint_rules line 1`)
	assert.ErrorContains(t, check(UseISCSI, "10.0.5.11"), "a rule ending every", "the opening is for fetches")
	assert.NoError(t, check(UseISCSI, "10.20.0.3"))
	assert.NoError(t, check(UseNVMeT, "10.20.0.3"))
	assert.Error(t, check(UseFetch, "10.20.0.3"))
	assert.Error(t, check(UseFetch, "8.8.8.8"), "a rule written before the defaults wins")
	assert.NoError(t, check(UseFetch, "9.9.9.9"))
	assert.Error(t, check(UseFetch, "::ffff:10.0.5.10"), "an ipv4 address mapped in ipv6 is the ipv4 address")
	_, err := v.CheckAddresses(UseFetch, []net.IP{net.ParseIP("10.0.5.11"), net.ParseIP("10.0.5.10")})
	assert.Error(t, err, "every address of a host has to be allowed")
}

// A source rule written before the defaults overrides them: what the
// opensvc organization publishes can be refused.
func TestSourceRulesOverrideTheDefaults(t *testing.T) {
	u := "https://raw.githubusercontent.com/opensvc/opensvc_templates/refs/heads/main/relay-v3/relay-v3.conf"
	_, _, err := New(nil, nil).Check(u)
	assert.NoError(t, err)
	_, _, err = New(rules(t, listSources, "deny url https://raw.githubusercontent.com/*"), nil).Check(u)
	assert.ErrorContains(t, err, "node.source_rules line 1")
}

func TestParseRules(t *testing.T) {
	l, err := ParseEndpoints("k", "allow address 10.0.0.0/8 for iscsi ceph deny address 10.0.0.1\n\nallow any")
	require.NoError(t, err)
	require.Len(t, l, 3)
	assert.Equal(t, []string{UseISCSI, UseCeph}, l[0].For)
	assert.Equal(t, "allow address 10.0.0.0/8 for iscsi ceph", l[0].Text)
	assert.Equal(t, 1, l[1].Line)
	assert.Equal(t, 2, l[2].Line, "empty lines are not counted")
	assert.Equal(t, "10.0.0.1/32", l[1].Prefix.String())

	l, err = ParseSources("k", "allow url https://a.example/* noredirect deny any")
	require.NoError(t, err)
	assert.Len(t, l, 2)
	assert.True(t, l[0].NoRedirect)
	assert.False(t, l[1].NoRedirect)

	for value, msg := range map[string]string{
		"allow url https://a/*":          "an endpoint rule names address",
		"allow address 10.0.0.0/33":      "is no address and no range",
		"allow address":                  "expected an address or a range",
		"allow address 10.0.0.1 for":     "expected a use after for",
		"allow address 10.0.0.1 for foo": "foo is no use",
		"allow any 10.0.0.1":             "unexpected 10.0.0.1",
		"permit any":                     "a rule starts with allow or deny",
		"allow any\nallow address x":     "k line 2",
	} {
		_, err := ParseEndpoints("k", value)
		assert.ErrorContains(t, err, msg, value)
	}
	for value, msg := range map[string]string{
		"allow address 10.0.0.1":          "a source rule names url",
		"allow url":                       "expected a url pattern",
		"allow url https://a/* for fetch": "unexpected for",
		"deny url https://a/* noredirect": "noredirect qualifies an allow",
		"allow url noredirect":            "expected a url pattern",
	} {
		_, err := ParseSources("k", value)
		assert.ErrorContains(t, err, msg, value)
	}
}

// The default endpoint rules refuse the shared address space, internal at
// some providers, and the metadata service of the clouds.
func TestDefaultEndpointsRefuseTheInternalRanges(t *testing.T) {
	v := New(nil, nil)
	for _, addr := range []string{"100.64.0.1", "169.254.169.254", "10.1.2.3", "fd00::1"} {
		_, err := v.CheckAddresses(UseFetch, []net.IP{net.ParseIP(addr)})
		assert.Error(t, err, addr)
	}
}

// fakeOwners knows the nodes and the objects of each namespace by address.
type fakeOwners struct {
	nodes   []string
	objects map[string][]string
}

func (t fakeOwners) IsNode(addr netip.Addr) (bool, error) {
	return slices.Contains(t.nodes, addr.String()), nil
}

func (t fakeOwners) IsObjectOf(addr netip.Addr, namespace string) (bool, error) {
	for ns, l := range t.objects {
		if (namespace == "" || ns == namespace) && slices.Contains(l, addr.String()) {
			return true, nil
		}
	}
	return false, nil
}

// failingOwners can tell nothing, as a daemon that does not answer.
type failingOwners struct{}

func (failingOwners) IsNode(netip.Addr) (bool, error) {
	return false, errors.New("the daemon does not answer")
}

func (failingOwners) IsObjectOf(netip.Addr, string) (bool, error) {
	return false, errors.New("the daemon does not answer")
}

// An endpoint a namespace chose may be any address the cluster does not
// know of, a server of another cluster in a private range included, one of
// the objects of its namespace or of a namespace its share names, but no
// node, no object of another namespace, no loopback nor link-local address.
// The rules of the namespace are read first, then the ones of the node.
func TestNamespaceEndpoints(t *testing.T) {
	owners := fakeOwners{
		nodes:   []string{"10.0.0.1", "fd00::1"},
		objects: map[string][]string{"ns1": {"10.1.0.5"}, "ns2": {"10.1.0.6"}, "ns3": {"10.1.0.7"}},
	}
	v := New(nil, rules(t, listEndpoints, "deny address 192.168.50.0/24"))
	req := Requester{Namespace: "ns1", Share: []string{"ns2", "*"}, Owners: owners}
	check := func(addr string, req Requester) error {
		_, err := v.CheckNamespaceEndpoint(UseSFTP, []net.IP{net.ParseIP(addr)}, req)
		return err
	}
	assert.NoError(t, check("10.200.0.9", req), "a private address the cluster does not know of")
	assert.NoError(t, check("8.8.8.8", req))
	assert.NoError(t, check("10.1.0.5", req), "an object of the namespace")
	assert.NoError(t, check("10.1.0.6", req), "an object of a namespace the share names")
	assert.ErrorContains(t, check("10.1.0.7", req), `"deny objects"`, "an object of another namespace, * not counted")
	assert.ErrorContains(t, check("10.0.0.1", req), `"deny cluster"`)
	assert.ErrorContains(t, check("fd00::1", req), `"deny cluster"`)
	assert.ErrorContains(t, check("127.0.0.1", req), "127.0.0.0/8")
	assert.ErrorContains(t, check("169.254.169.254", req), "169.254.0.0/16")
	assert.ErrorContains(t, check("192.168.50.3", req), "node.endpoint_rules line 1", "a rule of the node")

	confined := req
	confined.Rules = rules(t, listEndpoints, "allow address 192.168.50.0/24", "deny any")
	assert.NoError(t, check("192.168.50.3", confined), "the rules of the namespace are read first")
	assert.Error(t, check("8.8.8.8", confined))

	_, err := v.CheckNamespaceEndpoint(UseSFTP, []net.IP{net.ParseIP("10.200.0.9")}, Requester{Namespace: "ns1"})
	assert.ErrorContains(t, err, "not known here", "the live nouns refuse what they can not resolve")

	// A rule deciding before any live noun needs no owner: an endpoint
	// a written rule allows is reached when the owners can not be told.
	down := Requester{Namespace: "ns1", Owners: failingOwners{}}
	allowed := New(nil, rules(t, listEndpoints, "allow address 10.200.0.0/16 for sftp"))
	_, err = allowed.CheckNamespaceEndpoint(UseSFTP, []net.IP{net.ParseIP("10.200.0.9")}, down)
	assert.NoError(t, err)
	_, err = allowed.CheckNamespaceEndpoint(UseSFTP, []net.IP{net.ParseIP("10.201.0.9")}, down)
	assert.ErrorContains(t, err, "the daemon does not answer")

	l, err := ParseEndpoints("k", "deny cluster allow namespace . allow namespace ns2 allow share deny objects")
	require.NoError(t, err)
	assert.Len(t, l, 5)
	_, err = ParseEndpoints("k", "allow namespace")
	assert.ErrorContains(t, err, "expected a namespace")
	_, err = ParseSources("k", "deny cluster")
	assert.ErrorContains(t, err, "a source rule names url")
}
