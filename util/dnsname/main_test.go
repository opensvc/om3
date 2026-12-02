package dnsname

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCheckName(t *testing.T) {
	for _, s := range []string{
		"web.ns1.svc.cluster1.",
		"web.ns1.svc.cluster1",
		"0.web.ns1.svc.dev2n1.node.cluster1.",
		"_80._tcp.web.ns1.svc.cluster1.",
		"7.0.100.10.in-addr.arpa.",
		"Web-1.NS1.svc.cluster1.",
	} {
		assert.NoError(t, CheckName(s), s)
	}
	for _, s := range []string{
		"",
		".",
		"a..b.",
		"victim.ns2.svc.cluster1. 60 IN A 6.6.6.6 ;.web.ns1.svc.cluster1.",
		"$INCLUDE /etc/shadow.web.ns1.svc.cluster1.",
		"a\tb.cluster1.",
		"a\nb.cluster1.",
		"a;b.cluster1.",
		"a(b.cluster1.",
		"a\"b.cluster1.",
		"a\\b.cluster1.",
		"a@b.cluster1.",
		"*.ns1.svc.cluster1.",
		strings.Repeat("a", 64) + ".cluster1.",
		strings.Repeat("a.", 127) + "cluster1.",
	} {
		assert.Error(t, CheckName(s), "%q", s)
	}
}

func TestCheckHostnameAndSuffix(t *testing.T) {
	assert.NoError(t, CheckHostname("nginx1"))
	assert.NoError(t, CheckHostname("db.backend"))
	assert.Error(t, CheckHostname("db."))
	assert.Error(t, CheckHostname("victim.ns2.svc.cluster1 "))

	for _, s := range []string{"", "-backend2", ".backend2", "_b", ".a.b"} {
		assert.NoError(t, CheckSuffix(s), "%q", s)
	}
	for _, s := range []string{". 60 IN A 6.6.6.6 ;", "..b", ".b.", " b", "-b;", ".b\n"} {
		assert.Error(t, CheckSuffix(s), "%q", s)
	}
}
