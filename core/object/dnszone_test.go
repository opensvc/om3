package object_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/key"
)

// The {dnszone} reference gives cluster.dns_zone, while {fqdn} and {domain}
// keep the cluster name, as they name paths and devices a change of zone
// must not rename.
func TestTheDNSZoneReference(t *testing.T) {
	env := testhelper.Setup(t)
	conf := "[cluster]\nname = cluster1\ndns_zone = prod1.example.com.\n"
	require.NoError(t, os.WriteFile(filepath.Join(env.Root, "etc", "cluster.conf"), []byte(conf), 0o600))
	p, err := naming.ParsePath("ns1/svc/web")
	require.NoError(t, err)
	o, err := object.NewSvc(p, object.WithVolatile(true), object.WithConfigData(map[string]map[string]string{
		"env": {"zone": "{dnszone}", "fqdn": "{fqdn}", "domain": "{domain}"},
	}))
	require.NoError(t, err)
	assert.Equal(t, "prod1.example.com", o.Config().GetString(key.Parse("env.zone")))
	assert.Equal(t, "web.ns1.svc.cluster1", o.Config().GetString(key.Parse("env.fqdn")))
	assert.Equal(t, "ns1.svc.cluster1", o.Config().GetString(key.Parse("env.domain")))
}

// The {dnsuid} reference gives listener.dns_uid, the uid the nameserver of
// the node runs as, its default when unset.
func TestTheDNSUIDReference(t *testing.T) {
	env := testhelper.Setup(t)
	p, err := naming.ParsePath("system/svc/dns")
	require.NoError(t, err)
	newSvc := func() object.Svc {
		o, err := object.NewSvc(p, object.WithVolatile(true), object.WithConfigData(map[string]map[string]string{
			"env": {"uid": "{dnsuid}"},
		}))
		require.NoError(t, err)
		return o
	}
	conf := "[cluster]\nname = cluster1\n"
	require.NoError(t, os.WriteFile(filepath.Join(env.Root, "etc", "cluster.conf"), []byte(conf), 0o600))
	assert.Equal(t, "64953", newSvc().Config().GetString(key.Parse("env.uid")))

	conf += "[listener]\ndns_uid = 953\n"
	require.NoError(t, os.WriteFile(filepath.Join(env.Root, "etc", "cluster.conf"), []byte(conf), 0o600))
	assert.Equal(t, "953", newSvc().Config().GetString(key.Parse("env.uid")))
}

// The {dnsaddr} and {dnsport} references give listener.dns_addr and
// listener.dns_port, where the daemon serves the zones to the nameserver of
// the node, and {dnsnotifyport} listener.dns_notify_port, the port that
// nameserver listens on, their defaults when unset.
func TestTheDNSAddrAndPortReferences(t *testing.T) {
	env := testhelper.Setup(t)
	p, err := naming.ParsePath("system/svc/dns")
	require.NoError(t, err)
	primary := func() string {
		o, err := object.NewSvc(p, object.WithVolatile(true), object.WithConfigData(map[string]map[string]string{
			"env": {"primary": "{dnsaddr}@{dnsport}", "port": "{dnsnotifyport}"},
		}))
		require.NoError(t, err)
		return o.Config().GetString(key.Parse("env.primary")) + " " + o.Config().GetString(key.Parse("env.port"))
	}
	conf := "[cluster]\nname = cluster1\n"
	require.NoError(t, os.WriteFile(filepath.Join(env.Root, "etc", "cluster.conf"), []byte(conf), 0o600))
	assert.Equal(t, "127.0.0.1@335 53", primary())

	conf += "[listener]\ndns_addr = ::1\ndns_port = 5353\ndns_notify_port = 1053\n"
	require.NoError(t, os.WriteFile(filepath.Join(env.Root, "etc", "cluster.conf"), []byte(conf), 0o600))
	assert.Equal(t, "::1@5353 1053", primary())

	// 0 is the port the daemon uses for it.
	conf = "[cluster]\nname = cluster1\n[listener]\ndns_port = 0\ndns_notify_port = 0\n"
	require.NoError(t, os.WriteFile(filepath.Join(env.Root, "etc", "cluster.conf"), []byte(conf), 0o600))
	assert.Equal(t, "127.0.0.1@335 53", primary())
}
