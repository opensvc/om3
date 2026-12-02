package naming

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsValid(t *testing.T) {
	tests := []struct {
		s string
		v bool
	}{
		{
			s: "ca-dev.wuc",
			v: true,
		},
		{
			s: "ca&dev.wuc",
			v: false,
		},
		{
			s: "1ca-dev.wuc",
			v: true,
		},
	}
	for _, test := range tests {
		t.Logf("%s", test.s)
		v := IsValidFQDN(test.s)
		assert.Equalf(t, test.v, v, "%s", test.s)
	}
}

// An fqdn is <name>.<namespace>.<kind>.<zone>, the zone of as many labels as
// it has, a final dot accepted, and is written back the same.
func TestParseFQDN(t *testing.T) {
	for s, want := range map[string]FQDN{
		"web.ns1.svc.c1":                     {Path: Path{Name: "web", Namespace: "ns1", Kind: KindSvc}, Cluster: "c1"},
		"web.ns1.svc.prod1.dc1.example.com.": {Path: Path{Name: "web", Namespace: "ns1", Kind: KindSvc}, Cluster: "prod1.dc1.example.com"},
		"data.root.vol.c1":                   {Path: Path{Name: "data", Namespace: "root", Kind: KindVol}, Cluster: "c1"},
		"web.ns1.svc.dev-2":                  {Path: Path{Name: "web", Namespace: "ns1", Kind: KindSvc}, Cluster: "dev-2"},
	} {
		got, err := ParseFQDN(s)
		if assert.NoError(t, err, s) {
			assert.Equal(t, want, *got, s)
			assert.Equal(t, strings.TrimSuffix(s, "."), got.String(), s)
		}
	}
	for _, s := range []string{"web.ns1.svc", "web..svc.c1", "web.ns1.svc.", "", "web.ns1.svc.c1..", "web.ns1.svc.c1/evil", "web.ns1.svc.c 1"} {
		_, err := ParseFQDN(s)
		assert.Error(t, err, s)
	}
}
