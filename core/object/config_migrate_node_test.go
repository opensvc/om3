package object

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/xconfig"
)

func clusterMigrationOf(t *testing.T, config string) Migration {
	t.Helper()
	o, err := newCcfg(naming.Cluster, WithConfigData([]byte(config)), WithVolatile(true))
	require.NoError(t, err)
	return MigrateNodeConfig(o.Config())
}

func deleted(m Migration, section string) bool {
	for _, s := range m.Deletes {
		if s == section {
			return true
		}
	}
	return false
}

func refusedAbout(m Migration, s string) bool {
	for _, refusal := range m.Refusals {
		if strings.Contains(refusal, s) {
			return true
		}
	}
	return false
}

// A keyword written under a former name is written under its name, scope
// included, and the former name is dropped.
func TestNodeMigrationRenamesAliases(t *testing.T) {
	m := clusterMigrationOf(t, `
[node]
min_avail_mem_pct = 10
min_avail_swap_pct@n2 = 5

[listener]
tls_port = 1215
rate_limiter_rate = 30
rate_limiter_burst@n2 = 200
rate_limiter_expires = 2m

[arbitrator#1]
name = arb1.example.com

[stonith#n2]
cmd = /bin/true
`)
	for from, to := range map[string]string{
		"node.min_avail_mem_pct":         "node.min_avail_mem",
		"node.min_avail_swap_pct@n2":     "node.min_avail_swap@n2",
		"listener.tls_port":              "listener.port",
		"listener.rate_limiter_rate":     "listener.throttle_rate",
		"listener.rate_limiter_burst@n2": "listener.throttle_burst@n2",
		"listener.rate_limiter_expires":  "listener.throttle_expires",
		"arbitrator#1.name":              "arbitrator#1.uri",
		"stonith#n2.cmd":                 "stonith#n2.command",
	} {
		_, ok := setOf(m, to)
		assert.True(t, ok, "%s is set", to)
		assert.True(t, unset(m, from), "%s is dropped", from)
	}
	v, _ := setOf(m, "arbitrator#1.uri")
	assert.Equal(t, "arb1.example.com", v)
}

// A former name set beside the name is dropped when the two say the same,
// and kept, with the reason, when they do not.
func TestNodeMigrationAliasBesideItsName(t *testing.T) {
	m := clusterMigrationOf(t, `
[listener]
tls_port = 1215
port = 1215
tls_addr = 10.0.0.1
addr = 10.0.0.2
`)
	assert.True(t, unset(m, "listener.tls_port"))
	assert.False(t, unset(m, "listener.tls_addr"))
	assert.True(t, refusedAbout(m, "listener.tls_addr"))
	assert.Empty(t, m.Sets)
}

// The secret of a pure array names the secret its private_key names.
func TestNodeMigrationPureArraySecret(t *testing.T) {
	m := clusterMigrationOf(t, `
[array#pure1]
type = pure
secret = system/sec/pure1
`)
	v, ok := setOf(m, "array#pure1.private_key")
	require.True(t, ok)
	assert.Equal(t, "system/sec/pure1", v)
	assert.True(t, unset(m, "array#pure1.secret"))
}

// The lists added to the SSRF policy become the rules read before the
// default ones, a range for the downloads it opened.
func TestNodeMigrationSSRFLists(t *testing.T) {
	m := clusterMigrationOf(t, `
[node]
allowed_urls = https://cloud-images.ubuntu.com/* https://images.example.com/*
allowed_cidrs = 10.0.5.0/24 fd00::/8
`)
	v, ok := setOf(m, "node.source_rules")
	require.True(t, ok)
	assert.Equal(t, "allow url https://cloud-images.ubuntu.com/* allow url https://images.example.com/*", v)
	v, ok = setOf(m, "node.endpoint_rules")
	require.True(t, ok)
	assert.Equal(t, "allow address 10.0.5.0/24 for fetch allow address fd00::/8 for fetch", v)
	assert.True(t, unset(m, "node.allowed_urls"))
	assert.True(t, unset(m, "node.allowed_cidrs"))

	m = clusterMigrationOf(t, `
[node]
allowed_cidrs = 10.0.5.0/33
allowed_urls = https://a.example/*
source_rules = deny any
`)
	assert.True(t, refusedAbout(m, "node.allowed_cidrs is kept: its entries are no rules"))
	assert.True(t, refusedAbout(m, "node.allowed_urls is kept: node.source_rules is set too"))
	_, ok = setOf(m, "node.source_rules")
	assert.False(t, ok)
}

// The subnet size of a routed_bridge network is written as a prefix length,
// on the address family of its network, the default included.
func TestNodeMigrationIPsPerNode(t *testing.T) {
	m := clusterMigrationOf(t, `
[network#v4]
type = routed_bridge
network = 10.100.0.0/16
ips_per_node = 250

[network#v6]
type = routed_bridge
network = fd00::/48
ips_per_node = 18446744073709551615

[network#default]
type = routed_bridge
network = 10.200.0.0/16

[network#both]
type = routed_bridge
network = 10.201.0.0/16
ips_per_node = 64
mask_per_node = 24

[network#bridge]
type = bridge
network = 10.202.0.0/16
`)
	for k, want := range map[string]string{
		"network#v4.mask_per_node":      "24",
		"network#v6.mask_per_node":      "64",
		"network#default.mask_per_node": "22",
	} {
		v, ok := setOf(m, k)
		assert.True(t, ok, "%s is set", k)
		assert.Equal(t, want, v, k)
	}
	assert.True(t, unset(m, "network#v4.ips_per_node"))
	assert.False(t, unset(m, "network#default.ips_per_node"), "nothing to drop")
	assert.True(t, unset(m, "network#both.ips_per_node"), "the driver reads mask_per_node first")
	_, ok := setOf(m, "network#both.mask_per_node")
	assert.False(t, ok)
	_, ok = setOf(m, "network#bridge.mask_per_node")
	assert.False(t, ok, "not a routed_bridge")
}

// A network whose address family can not be told is reported.
func TestNodeMigrationIPsPerNodeWithoutNetwork(t *testing.T) {
	m := clusterMigrationOf(t, `
[network#x]
type = routed_bridge
ips_per_node = 250
`)
	assert.Empty(t, m.Sets)
	assert.True(t, refusedAbout(m, "network#x"))
}

// The well-known url of the openid configuration is written as the issuer
// it is the configuration of.
func TestNodeMigrationOpenIDWellKnown(t *testing.T) {
	m := clusterMigrationOf(t, `
[listener]
openid_well_known = https://auth.example.com/realms/r1/.well-known/openid-configuration
`)
	v, ok := setOf(m, "listener.openid_issuer")
	require.True(t, ok)
	assert.Equal(t, "https://auth.example.com/realms/r1", v)
	assert.True(t, unset(m, "listener.openid_well_known"))

	assert.True(t, refusedAbout(m, "openid_client_id"), "an issuer with no client id is reported")

	m = clusterMigrationOf(t, `
[listener]
openid_well_known = https://auth.example.com/realms/r1/.well-known/openid-configuration
openid_client_id = om3-webapp
`)
	assert.False(t, refusedAbout(m, "openid_client_id"), "the client id is set")

	m = clusterMigrationOf(t, `
[listener]
openid_issuer = https://auth.example.com/realms/r1
`)
	assert.True(t, refusedAbout(m, "openid_client_id"), "an issuer om3 has, with no client id, is reported too")

	m = clusterMigrationOf(t, `
[listener]
openid_well_known = https://auth.example.com/realms/r1/config
`)
	assert.Empty(t, m.Sets)
	assert.True(t, refusedAbout(m, "listener.openid_well_known"))

	m = clusterMigrationOf(t, `
[listener]
openid_well_known = https://auth.example.com/realms/r1/.well-known/openid-configuration
openid_authority = https://auth.example.com/realms/r1/
`)
	assert.True(t, unset(m, "listener.openid_well_known"), "the issuer, under its alias, says the same")
}

// The schedule of the brocade section moves to the brocade switches setting
// none, and the section goes.
func TestNodeMigrationBrocadeSchedule(t *testing.T) {
	m := clusterMigrationOf(t, `
[brocade]
schedule = @1d

[switch#sw1]
type = brocade
method = ssh

[switch#sw2]
type = brocade
schedule = @2h

[switch#sw3]
type = other
`)
	v, ok := setOf(m, "switch#sw1.schedule")
	require.True(t, ok)
	assert.Equal(t, "@1d", v)
	_, ok = setOf(m, "switch#sw2.schedule")
	assert.False(t, ok, "it has its own")
	_, ok = setOf(m, "switch#sw3.schedule")
	assert.False(t, ok, "not a brocade switch")
	assert.True(t, deleted(m, "brocade"))
}

// What om no longer reads is removed.
func TestNodeMigrationRemovedKeywords(t *testing.T) {
	m := clusterMigrationOf(t, `
[node]
default_mon_format = compact
dbopensvc = https://collector.example.com
dbcompliance = https://collector.example.com/init/compliance/call/xmlrpc
dblogcron = false
db_update_interval = 600

[reboot]
schedule = @1d
once = false
pre = yum upgrade -y

[dequeue_actions]
schedule = @1m

[patches]
schedule = ~00:00-06:00

[arbitrator#1]
uri = arb1.example.com
timeout = 5
secret = abc

[hb#1]
type = relay
relay = relay1
username = relayuser
password = system/sec/relay
secret = abc

[stats]
schedule = @10m
`)
	assert.False(t, deleted(m, "reboot"), "the reboot triggers are read")
	assert.True(t, deleted(m, "dequeue_actions"))
	assert.True(t, deleted(m, "patches"))
	assert.False(t, deleted(m, "stats"), "the stats section is read")
	for _, k := range []string{"node.default_mon_format", "node.dbopensvc", "node.dbcompliance", "node.dblogcron", "node.db_update_interval", "reboot.schedule", "reboot.once", "arbitrator#1.timeout", "arbitrator#1.secret", "hb#1.secret"} {
		assert.True(t, unset(m, k), "%s is dropped", k)
	}
	assert.False(t, unset(m, "reboot.pre"), "the reboot pre trigger is read")
	assert.Empty(t, m.Refusals)
}

// A relay heartbeat still on a secret and a switch reached with telnet are
// reported, and kept.
func TestNodeMigrationReportsDecisions(t *testing.T) {
	m := clusterMigrationOf(t, `
[hb#1]
type = relay
relay = relay1
secret = abc

[switch#sw1]
type = brocade
method = telnet
`)
	assert.True(t, refusedAbout(m, "hb#1"))
	assert.True(t, refusedAbout(m, "switch#sw1"))
	assert.False(t, unset(m, "hb#1.secret"))
}

// The minimum available memory and swap of a v2 node configuration, a
// percentage or a size, are read under their v2 names, and stay as written.
func TestNodeMigrationKeepsTheV2MinAvailForms(t *testing.T) {
	m := clusterMigrationOf(t, `
[node]
min_avail_mem = 2%
min_avail_swap = 2Gi
`)
	assert.Empty(t, m.Sets)
	assert.Empty(t, m.Unsets)
}

// A configuration om reads as it is has nothing to migrate.
func TestNodeMigrationOfACurrentConfiguration(t *testing.T) {
	m := clusterMigrationOf(t, `
[cluster]
name = c1
nodes = n1 n2

[hb#1]
type = unicast

[network#rb]
type = routed_bridge
network = 10.100.0.0/16
mask_per_node = 24
`)
	assert.Empty(t, m.Sets)
	assert.Empty(t, m.Unsets)
	assert.Empty(t, m.Deletes)
	assert.Empty(t, m.Refusals)
}

// The node configuration resolves its keywords as the cluster one does.
func TestNodeMigrationOfANodeConfiguration(t *testing.T) {
	n, err := NewNode(WithConfigData([]byte("[node]\nmin_avail_mem_pct = 10\n")), WithVolatile(true))
	require.NoError(t, err)
	m := MigrateNodeConfig(n.Config())
	v, ok := setOf(m, "node.min_avail_mem")
	require.True(t, ok)
	assert.Equal(t, "10", v)
}

// The rules of each kind of configuration are listed one per paragraph, as
// the help of the migrate commands shows them.
func TestMigrationRulesDoc(t *testing.T) {
	for _, rules := range []MigrationRules{ObjectMigrationRules, NodeMigrationRules} {
		doc := rules.Doc(78)
		assert.Equal(t, len(rules), strings.Count("\n"+doc, "\n  - "), doc)
		for _, line := range strings.Split(doc, "\n") {
			assert.LessOrEqual(t, len(line), 78, line)
		}
	}
	assert.Equal(t, NodeMigrationRules, MigrationRulesOf(naming.KindCcfg))
	assert.Equal(t, ObjectMigrationRules, MigrationRulesOf(naming.KindSvc))
}

// An arbitrator written with the v2 name keyword and no port was reached on
// the 1214 port of a v2 agent, which om no longer implies: it is reported.
// One written with uri is an om configuration, reached as meant.
func TestNodeMigrationReportsAV2ArbitratorWithoutPort(t *testing.T) {
	m := clusterMigrationOf(t, `
[arbitrator#1]
name = arb1.example.com

[arbitrator#2]
name = arb2.example.com:1214

[arbitrator#3]
name = https://arb3.example.com/check

[arbitrator#4]
uri = arb4.example.com
`)
	assert.True(t, refusedAbout(m, "arbitrator#1.uri = arb1.example.com:1214"), "%v", m.Refusals)
	assert.False(t, refusedAbout(m, "arbitrator#2"), "a port is named")
	assert.False(t, refusedAbout(m, "arbitrator#3"), "an http check names its port in its url")
	assert.False(t, refusedAbout(m, "arbitrator#4"), "an om uri")
}

// A configuration naming the collector om feeds ran the actions it queued:
// om refuses them unless collector.actions says otherwise, which is
// reported, not written. One setting collector.actions decided, and one
// naming no collector, as the v2 node.dbopensvc om ignores, has nothing to
// decide.
func TestNodeMigrationReportsTheCollectorActions(t *testing.T) {
	for _, config := range []string{
		"[node]\ncollector = https://collector.example.com\n",
		"[collector]\nurl = https://collector.example.com\n",
		"[collector]\nfeeder = https://feeder.example.com\n",
	} {
		m := clusterMigrationOf(t, config)
		assert.True(t, refusedAbout(m, "set collector.actions = true"), "%s: %v", config, m.Refusals)
	}
	for _, config := range []string{
		"[collector]\nurl = https://collector.example.com\nactions = false\n",
		"[collector]\nurl = https://collector.example.com\nactions = true\n",
		"[node]\ndbopensvc = https://collector.example.com\n",
		"[cluster]\nname = c1\n",
	} {
		m := clusterMigrationOf(t, config)
		assert.False(t, refusedAbout(m, "collector.actions"), "%s: %v", config, m.Refusals)
	}
}

// The collector keywords of the node section, and their v2 names, move to
// the collector section. One set for a node is dropped: none of them is
// scopable, so om does not read it, and the collector keyword it would
// become would refuse the commit of the migration.
func TestNodeMigrationMovesTheCollectorKeywords(t *testing.T) {
	m := clusterMigrationOf(t, `
[node]
collector = https://collector.example.com
collector_feeder = https://collector.example.com/feeder
collector_server = https://collector.example.com/server
collector_timeout = 8
collector_timeout@n2 = 12
db_min_ping_interval = 120
db_min_update_interval = 30
`)
	for from, to := range map[string]string{
		"node.collector":              "collector.url",
		"node.collector_feeder":       "collector.feeder",
		"node.collector_server":       "collector.server",
		"node.collector_timeout":      "collector.timeout",
		"node.db_min_ping_interval":   "collector.ping_interval",
		"node.db_min_update_interval": "collector.status_delay",
	} {
		assert.True(t, unset(m, from), "%s is dropped", from)
		_, ok := setOf(m, to)
		assert.True(t, ok, "%s is set", to)
	}
	for k, v := range map[string]string{
		"collector.url":           "https://collector.example.com",
		"collector.timeout":       "8",
		"collector.ping_interval": "120",
	} {
		got, _ := setOf(m, k)
		assert.Equal(t, v, got, k)
	}
	_, ok := setOf(m, "node.collector_ping_interval")
	assert.False(t, ok, "the alias is not written under the deprecated name")
	assert.True(t, unset(m, "node.collector_timeout@n2"), "a scoped keyword is dropped")
	for _, op := range m.Sets {
		assert.NotContains(t, op.Key.Option, "@", "%s: a collector keyword is not scopable", op.Key)
	}
	assert.True(t, notedAbout(m, "the node configurations setting a node.collector* keyword"), "%v", m.Notes)
}

// What om does not read is dropped, not moved: a node keyword beside the
// collector one it reads, a v2 name beside the deprecated name, and a
// scoped node keyword. A scoped collector keyword is not this rule's.
func TestNodeMigrationCollectorKeywordsOmDoesNotRead(t *testing.T) {
	m := clusterMigrationOf(t, `
[node]
collector = https://old.example.com
collector_ping_interval = 90
db_min_ping_interval = 120
collector_status_delay@n2 = 20
collector_timeout = 8

[collector]
url = https://collector.example.com
timeout@n2 = 3
`)
	for _, k := range []string{"node.collector", "node.db_min_ping_interval", "node.collector_status_delay@n2"} {
		assert.True(t, unset(m, k), "%s is dropped", k)
	}
	assert.False(t, unset(m, "collector.timeout@n2"))
	for _, k := range []string{"collector.url", "collector.status_delay@n2"} {
		_, ok := setOf(m, k)
		assert.False(t, ok, "%s is not written", k)
	}
	v, _ := setOf(m, "collector.ping_interval")
	assert.Equal(t, "90", v, "the deprecated name is read before the v2 one")
	v, _ = setOf(m, "collector.timeout")
	assert.Equal(t, "8", v)
}

func notedAbout(m Migration, s string) bool {
	for _, note := range m.Notes {
		if strings.Contains(note, s) {
			return true
		}
	}
	return false
}

// A node configuration is migrated beside the cluster one, which om merges
// with it: a node keyword the collector section of the cluster
// configuration shadows is dropped, not written where it would override
// it, and one the node configuration reads, over the cluster one, is moved
// there, where it still overrides the cluster one.
func TestNodeMigrationCollectorKeywordsBesideTheCluster(t *testing.T) {
	migrate := func(node, cluster string) Migration {
		t.Helper()
		n, err := NewNode(WithConfigData([]byte(node)), WithVolatile(true))
		require.NoError(t, err)
		c, err := newCcfg(naming.Cluster, WithConfigData([]byte(cluster)), WithVolatile(true))
		require.NoError(t, err)
		return MigrateNodeConfigBeside(n.Config(), c.Config())
	}

	m := migrate("[node]\ncollector = https://stale.example.com\ncollector_timeout = 8\n", "[collector]\nurl = https://good.example.com\n")
	assert.True(t, unset(m, "node.collector"))
	_, ok := setOf(m, "collector.url")
	assert.False(t, ok, "the url of the cluster configuration is read: %v", m.Sets)
	assert.True(t, notedAbout(m, "om reads collector.url of the cluster configuration"), "%v", m.Notes)
	v, _ := setOf(m, "collector.timeout")
	assert.Equal(t, "8", v, "the cluster configuration sets no timeout")
	assert.False(t, notedAbout(m, "migrate first"), "a node configuration is not the cluster one")

	m = migrate("[node]\ncollector = https://node.example.com\n", "[node]\ncollector = https://cluster.example.com\n")
	v, _ = setOf(m, "collector.url")
	assert.Equal(t, "https://node.example.com", v, "the key of the node configuration wins over the cluster one")

	m = migrate("[node]\ndb_min_ping_interval = 120\n", "[node]\ncollector_ping_interval = 90\n")
	assert.True(t, unset(m, "node.db_min_ping_interval"))
	_, ok = setOf(m, "collector.ping_interval")
	assert.False(t, ok, "om reads the deprecated name of the cluster configuration before the v2 one")
}

// A node configuration is reported with the cluster one, as om merges them:
// either may name the collector, and either set collector.actions.
func TestNodeMigrationReportsTheCollectorActionsBesideTheCluster(t *testing.T) {
	migrate := func(node, cluster string) Migration {
		t.Helper()
		n, err := NewNode(WithConfigData([]byte(node)), WithVolatile(true))
		require.NoError(t, err)
		c, err := newCcfg(naming.Cluster, WithConfigData([]byte(cluster)), WithVolatile(true))
		require.NoError(t, err)
		return MigrateNodeConfigBeside(n.Config(), c.Config())
	}
	for _, c := range []struct {
		name, node, cluster string
		reported            string
	}{
		{
			name:     "the cluster names the collector",
			node:     "[node]\nenv = PRD\n",
			cluster:  "[collector]\nurl = https://c.example.com\n",
			reported: "collector.url of the cluster configuration names a collector",
		},
		{
			name:     "the node names the collector",
			node:     "[node]\ncollector = https://c.example.com\n",
			cluster:  "[cluster]\nname = c1\n",
			reported: "node.collector names a collector",
		},
		{
			name:    "the cluster sets actions",
			node:    "[node]\ncollector = https://c.example.com\n",
			cluster: "[collector]\nactions = true\n",
		},
		{
			name:    "the node sets actions",
			node:    "[collector]\nactions = false\n",
			cluster: "[collector]\nurl = https://c.example.com\n",
		},
		{
			name:    "no collector",
			node:    "[node]\nenv = PRD\n",
			cluster: "[cluster]\nname = c1\n",
		},
	} {
		m := migrate(c.node, c.cluster)
		if c.reported == "" {
			assert.False(t, refusedAbout(m, "collector.actions"), "%s: %v", c.name, m.Refusals)
		} else {
			assert.True(t, refusedAbout(m, c.reported), "%s: %v", c.name, m.Refusals)
		}
	}
	m := MigrateNodeConfigBeside(mustNodeConfig(t, "[node]\nenv = PRD\n"), nil)
	assert.False(t, refusedAbout(m, "collector.actions"), "no cluster configuration: %v", m.Refusals)
}

func mustNodeConfig(t *testing.T, s string) *xconfig.T {
	t.Helper()
	n, err := NewNode(WithConfigData([]byte(s)), WithVolatile(true))
	require.NoError(t, err)
	return n.Config()
}
