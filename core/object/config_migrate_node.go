package object

import (
	"fmt"
	"math/bits"
	"net"
	"slices"
	"strconv"
	"strings"

	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/util/httppolicy"
	"github.com/opensvc/om3/v3/util/key"
)

// NodeMigrationRules is the rules the configuration of a node, or of the
// cluster, is migrated by.
var NodeMigrationRules = MigrationRules{
	{
		Doc: "A keyword written under a former name, which om still reads as an alias, " +
			"is written under its name: " +
			"node.min_avail_mem_pct becomes min_avail_mem, listener.tls_port becomes port, " +
			"the name of an arbitrator becomes uri, the cmd of a stonith becomes command, " +
			"and so on for every alias the keyword reference lists.",
		apply: migrateAliases,
	},
	{
		Doc: "The collector keywords of the node section move to the collector section, without their collector_ prefix: " +
			"node.collector becomes collector.url, node.collector_feeder collector.feeder, " +
			"node.collector_server collector.server, node.collector_timeout collector.timeout, " +
			"node.collector_ping_interval, or its v2 name node.db_min_ping_interval, collector.ping_interval, " +
			"and node.collector_status_delay, or its v2 name node.db_min_update_interval, collector.status_delay. " +
			"One om does not read is dropped: one the collector section sets already, as om reads the collector section first, " +
			"and one set for a node, as none of them is scopable. " +
			"A node configuration is read with the cluster one, a keyword the cluster configuration shadows being dropped, " +
			"and the node configurations setting node.collector* keywords are to be migrated before the cluster one.",
		apply: migrateCollectorSection,
	},
	{
		Doc:   "The secret of a pure array becomes its private_key, which names the same secret and reads its private_key key.",
		apply: migratePureArraySecret,
	},
	{
		Doc: "The ips_per_node of a routed_bridge network becomes mask_per_node, " +
			"the prefix length of the subnet each node is given, on the address family of its network. " +
			"A network setting neither is given the mask_per_node the ips_per_node default of 1024 amounts to, " +
			"so its subnets keep their size.",
		apply: migrateIPsPerNode,
	},
	{
		Doc: "listener.openid_well_known becomes listener.openid_issuer: " +
			"the url without its /.well-known/openid-configuration end, which om appends itself. " +
			"An issuer without listener.openid_client_id is reported: om refuses openid logins " +
			"without the client id om3-webapp is registered with at the provider.",
		apply: migrateOpenIDWellKnown,
	},
	{
		Doc: "The schedule of the brocade section moves to the brocade switch sections that set none, " +
			"as each switch is inventoried on its own schedule, and the brocade section is deleted.",
		apply: migrateBrocadeSchedule,
	},
	{
		Doc: "node.allowed_urls becomes node.source_rules, an allow url rule per pattern, " +
			"and node.allowed_cidrs becomes node.endpoint_rules, an allow address rule per range for fetch, " +
			"the only use they opened: the rules are read before the default ones, as the lists were added to them.",
		apply: migrateSSRFLists,
	},
	{
		Doc: "What om no longer reads is removed: the rotate_root_pw, stats_collection, dequeue_actions and patches sections, " +
			"the schedule and once of the reboot section, which om node reboot no longer runs on, " +
			"node.default_mon_format, node.dblogcron, as om reports no action the scheduler starts, " +
			"node.db_update_interval, the timeout and the secret of an arbitrator, " +
			"and the secret of a relay heartbeat that authenticates with a username.",
		apply: migrateRemovedKeywords,
	},
	{
		Doc: "A relay heartbeat authenticating with a secret, and a switch reached with telnet, are reported and kept: " +
			"what replaces them is a decision, a relay user with the heartbeat grant and a password secret, " +
			"an ssh key or a password secret. " +
			"An arbitrator written with name, reached by a tcp connect without a port, is reported: om reaches it on listener.port, " +
			"1215 by default, where a v2 agent was reached on 1214, and only its admin knows whether it still runs one. " +
			"A configuration naming a collector and not setting collector.actions is reported: " +
			"the node ran the actions the collector queued for it, as root, and om runs them only when collector.actions = true. " +
			"A node configuration is read with the cluster one there too: either may name the collector, and either set collector.actions.",
		apply: reportNodeDecisions,
	},
}

// removedNodeSections is the sections of a node or cluster configuration om
// no longer reads anything of.
var removedNodeSections = []string{"rotate_root_pw", "stats_collection", "dequeue_actions", "patches"}

// collectorMoves is the deprecated node keywords of the collector, and the
// collector ones replacing them.
var collectorMoves = []struct{ from, to *keywords.Keyword }{
	{&kwNodeCollector, &kwCollectorURL},
	{&kwNodeCollectorFeeder, &kwCollectorFeeder},
	{&kwNodeCollectorServer, &kwCollectorServer},
	{&kwNodeCollectorTimeout, &kwCollectorTimeout},
	{&kwNodeCollectorPingInterval, &kwCollectorPingInterval},
	{&kwNodeCollectorStatusDelay, &kwCollectorStatusDelay},
}

// migrateAliases writes the keywords written under a former name under their
// name.
//
// The keyword reference reads the alias as the keyword, so the configuration
// works as it is, but the name it shows is not the one the documentation, the
// completion and the get command know it by.
func migrateAliases(cfg *xconfig.T, m *Migration) {
	if cfg.Referrer == nil {
		return
	}
	for _, section := range cfg.SectionStrings() {
		for _, option := range cfg.Keys(section) {
			k := key.New(section, option)
			kw := cfg.Referrer.KeywordLookup(k, cfg.SectionType(k))
			base, scope := cutScope(option)
			if kw == nil || kw.Option == base || !slices.Contains(kw.Aliases, base) {
				continue
			}
			if movesToCollector(kw) {
				// migrateCollectorSection writes it under the
				// collector keyword, not the deprecated one.
				continue
			}
			renameKey(cfg, m, k, withScope(kw.Option, scope))
		}
	}
}

// movesToCollector says whether kw is a deprecated node keyword of the
// collector, which migrateCollectorSection moves.
func movesToCollector(kw *keywords.Keyword) bool {
	for _, move := range collectorMoves {
		if kw.Section == move.from.Section && kw.Option == move.from.Option {
			return true
		}
	}
	return false
}

// migrateCollectorSection moves the deprecated node keywords of the
// collector, and their v2 names, to the collector section.
//
// om reads the first set of the collector keyword, the deprecated one and
// its former names, in the configuration of the node merged with the
// cluster one, a key of the node configuration winning over the same key of
// the cluster one. The keyword it reads is moved, and the others, which it
// does not read, are dropped: one the cluster configuration shadows, and
// one set for a node, as none of them is scopable.
//
// The configuration of a node is read beside the cluster one when the
// migration knows it, see MigrateNodeConfigBeside. The cluster
// configuration can not see the node ones: a node keyword it moves to the
// collector section would be read before the node.collector* keyword of a
// node configuration, which is to be migrated first.
func migrateCollectorSection(cfg *xconfig.T, m *Migration) {
	options := cfg.Keys("node")
	_, isCluster := cfg.Referrer.(*Ccfg)
	moved := false
	for _, move := range collectorMoves {
		read, inCfg := collectorReadKey(cfg, m.cluster, move.from, move.to)
		for _, option := range options {
			base, scope := cutScope(option)
			if base != move.from.Option && !slices.Contains(move.from.Aliases, base) {
				continue
			}
			from := key.New("node", option)
			m.Unsets = append(m.Unsets, from)
			switch {
			case scope != "":
				m.Notes = append(m.Notes, fmt.Sprintf("%s is dropped: om does not read it, node.%s is not scopable", from, move.from.Option))
			case !inCfg:
				m.Notes = append(m.Notes, fmt.Sprintf("%s is dropped: om reads %s of the cluster configuration", from, read))
			case from != read:
				m.Notes = append(m.Notes, fmt.Sprintf("%s is dropped: om reads %s", from, read))
			default:
				to := key.New(move.to.Section, move.to.Option)
				m.Sets = append(m.Sets, set(to.Section, to.Option, rawValue(cfg, from)))
				m.Notes = append(m.Notes, fmt.Sprintf("%s becomes %s", from, to))
				moved = true
			}
		}
	}
	if moved && isCluster {
		m.Notes = append(m.Notes, "migrate first, with om node config migrate, the node configurations setting a node.collector* keyword: "+
			"once the cluster configuration sets the collector section, om reads it before them")
	}
}

// collectorReadKey returns the key om reads a collector setting from: the
// first set, without a node scope, of the collector keyword to, the
// deprecated node keyword from, and its former names, in cfg or in the
// cluster configuration cluster it is read with, cfg first, and whether it
// is the key of cfg. It returns the collector keyword, of cfg, when none is
// set.
func collectorReadKey(cfg, cluster *xconfig.T, from, to *keywords.Keyword) (key.T, bool) {
	candidates := []key.T{key.New(to.Section, to.Option)}
	for _, name := range append([]string{from.Option}, from.Aliases...) {
		candidates = append(candidates, key.New(from.Section, name))
	}
	for _, k := range candidates {
		if cfg.HasKey(k) {
			return k, true
		}
		if cluster != nil && cluster.HasKey(k) {
			return k, false
		}
	}
	return candidates[0], true
}

// migratePureArraySecret writes the secret of a pure array as its
// private_key. The secret named the secret holding the key, which the short
// form of private_key names the same way.
func migratePureArraySecret(cfg *xconfig.T, m *Migration) {
	for _, section := range sectionsOf(cfg, "array") {
		if rawValue(cfg, key.New(section, "type")) != "pure" {
			continue
		}
		for _, option := range cfg.Keys(section) {
			if base, scope := cutScope(option); base == "secret" {
				renameKey(cfg, m, key.New(section, option), withScope("private_key", scope))
			}
		}
	}
}

// migrateIPsPerNode writes the subnet size of a routed_bridge network as a
// prefix length.
//
// A number of addresses can not say the size of an ipv6 subnet, which is
// what replaced it. The driver still reads it when mask_per_node is not set,
// and its default when neither is, so a network setting nothing is given the
// prefix that default amounts to: the default goes away with the keyword.
func migrateIPsPerNode(cfg *xconfig.T, m *Migration) {
	for _, section := range sectionsOf(cfg, "network") {
		if rawValue(cfg, key.New(section, "type")) != "routed_bridge" {
			continue
		}
		ipsKey := key.New(section, "ips_per_node")
		maskKey := key.New(section, "mask_per_node")
		hasIPs := cfg.HasKey(ipsKey)
		if cfg.HasKey(maskKey) {
			if hasIPs {
				m.Unsets = append(m.Unsets, ipsKey)
				m.Notes = append(m.Notes, fmt.Sprintf("%s is dropped: %s is set, and the driver reads it first", ipsKey, maskKey))
			}
			continue
		}
		network := rawValue(cfg, key.New(section, "network"))
		_, ipnet, err := net.ParseCIDR(network)
		if err != nil {
			m.Refusals = append(m.Refusals, fmt.Sprintf("%s: the address family of network %q can not be told, so neither can the prefix length of its subnets: set %s", section, network, maskKey))
			continue
		}
		_, totalBits := ipnet.Mask.Size()
		ips := uint64(1024)
		said := "the ips_per_node default of 1024"
		if hasIPs {
			ips, err = strconv.ParseUint(rawValue(cfg, ipsKey), 10, 64)
			if err != nil || ips == 0 {
				m.Refusals = append(m.Refusals, fmt.Sprintf("%s: %s = %q is not a number of addresses: set %s", section, ipsKey, rawValue(cfg, ipsKey), maskKey))
				continue
			}
			said = fmt.Sprintf("ips_per_node %d", ips)
		}
		hostBits := bits.Len64(ips - 1)
		if hostBits > totalBits {
			m.Refusals = append(m.Refusals, fmt.Sprintf("%s: %d addresses do not fit a %d-bit address: set %s", section, ips, totalBits, maskKey))
			continue
		}
		mask := strconv.Itoa(totalBits - hostBits)
		m.Sets = append(m.Sets, set(section, "mask_per_node", mask))
		if hasIPs {
			m.Unsets = append(m.Unsets, ipsKey)
		}
		m.Notes = append(m.Notes, fmt.Sprintf("%s: %s is mask_per_node %s on network %s", section, said, mask, network))
	}
}

// wellKnownSuffix ends the url of the openid configuration of an issuer.
const wellKnownSuffix = "/.well-known/openid-configuration"

// migrateOpenIDWellKnown writes the url of the openid configuration as the
// issuer it is the configuration of. om derives the url from the issuer, and
// reads the well-known keyword no more.
func migrateOpenIDWellKnown(cfg *xconfig.T, m *Migration) {
	for _, option := range cfg.Keys("listener") {
		base, scope := cutScope(option)
		if base != "openid_well_known" {
			continue
		}
		k := key.New("listener", option)
		value := rawValue(cfg, k)
		issuer, ok := strings.CutSuffix(strings.TrimSuffix(value, "/"), wellKnownSuffix)
		if !ok || issuer == "" {
			m.Refusals = append(m.Refusals, fmt.Sprintf("%s = %q is kept: it does not end with %s, so the issuer it is the configuration of can not be told: set listener.openid_issuer", k, value, wellKnownSuffix))
			continue
		}
		target := withScope("openid_issuer", scope)
		if current, isSet := issuerOf(cfg, scope); isSet {
			if strings.TrimSuffix(current, "/") == issuer {
				m.Unsets = append(m.Unsets, k)
				m.Notes = append(m.Notes, fmt.Sprintf("%s is dropped: the issuer is set, to the one it is the configuration of", k))
			} else {
				m.Refusals = append(m.Refusals, fmt.Sprintf("%s = %q is kept: the issuer is set to %q, another one: unset the one you do not mean", k, value, current))
			}
			continue
		}
		m.Sets = append(m.Sets, set("listener", target, issuer))
		m.Unsets = append(m.Unsets, k)
		m.Notes = append(m.Notes, fmt.Sprintf("%s becomes listener.%s = %s", k, target, issuer))
	}
	reportMissingOpenIDClientID(cfg, m)
}

// reportMissingOpenIDClientID reports an openid issuer, set or migrated to,
// with no client id beside it.
//
// om verifies a token was issued for the client om3-webapp is registered as
// at the provider, and without that client id it ignores the openid
// strategy altogether: every openid login is refused, and the daemon says
// so in a warning of its log alone. The client id is the provider's to tell,
// so it is reported rather than written.
//
// The node and the cluster configurations are read merged, and this sees one
// of them: the report says the other may set it.
func reportMissingOpenIDClientID(cfg *xconfig.T, m *Migration) {
	hasIssuer, hasClientID := false, false
	for _, option := range cfg.Keys("listener") {
		switch base, _ := cutScope(option); base {
		case "openid_issuer", "openid_authority", "openid_well_known":
			hasIssuer = true
		case "openid_client_id":
			hasClientID = true
		}
	}
	if hasIssuer && !hasClientID {
		m.Refusals = append(m.Refusals, "listener: an openid issuer is set, and no listener.openid_client_id: "+
			"om refuses every openid login without the client id om3-webapp is registered with at the provider. "+
			"Set it, unless the node or cluster configuration this one is merged with does")
	}
}

// issuerOf returns the openid issuer the listener sets for a scope, under its
// name or its alias.
func issuerOf(cfg *xconfig.T, scope string) (string, bool) {
	for _, option := range []string{"openid_issuer", "openid_authority"} {
		k := key.New("listener", withScope(option, scope))
		if cfg.HasKey(k) {
			return rawValue(cfg, k), true
		}
	}
	return "", false
}

// migrateBrocadeSchedule moves the schedule of the brocade section, which
// inventoried every brocade switch, to the switches: each is inventoried on
// its own schedule, and nothing reads the brocade section.
func migrateBrocadeSchedule(cfg *xconfig.T, m *Migration) {
	if !cfg.HasSectionString("brocade") {
		return
	}
	switches := make([]string, 0)
	for _, section := range sectionsOf(cfg, "switch") {
		if rawValue(cfg, key.New(section, "type")) == "brocade" {
			switches = append(switches, section)
		}
	}
	for _, option := range cfg.Keys("brocade") {
		base, scope := cutScope(option)
		k := key.New("brocade", option)
		if base != "schedule" {
			m.Notes = append(m.Notes, fmt.Sprintf("%s is dropped: nothing reads the brocade section", k))
			continue
		}
		value := rawValue(cfg, k)
		target := withScope("schedule", scope)
		carried := 0
		for _, section := range switches {
			if cfg.HasKey(key.New(section, target)) {
				continue
			}
			m.Sets = append(m.Sets, set(section, target, value))
			carried++
			m.Notes = append(m.Notes, fmt.Sprintf("%s becomes %s.%s", k, section, target))
		}
		if carried == 0 {
			m.Notes = append(m.Notes, fmt.Sprintf("%s is dropped: no brocade switch section without a schedule to carry it to", k))
		}
	}
	m.Deletes = append(m.Deletes, "brocade")
}

// migrateSSRFLists writes the lists node.allowed_urls and
// node.allowed_cidrs added to the policy as the rules read before the
// default ones: an allow per entry, in the order of the list. A range opened
// only downloads, the only connections the policy judged: its rule is for
// fetch.
func migrateSSRFLists(cfg *xconfig.T, m *Migration) {
	migrateSSRFList(cfg, m, "allowed_urls", "source_rules", httppolicy.ParseSources, func(s string) string {
		return "allow url " + s
	})
	migrateSSRFList(cfg, m, "allowed_cidrs", "endpoint_rules", httppolicy.ParseEndpoints, func(s string) string {
		return "allow address " + s + " for " + httppolicy.UseFetch
	})
}

func migrateSSRFList(cfg *xconfig.T, m *Migration, from, to string, parse func(keyword, value string) (httppolicy.Rules, error), rule func(string) string) {
	for _, option := range cfg.Keys("node") {
		base, scope := cutScope(option)
		if base != from {
			continue
		}
		k := key.New("node", option)
		toKey := key.New("node", withScope(to, scope))
		if cfg.HasKey(toKey) {
			m.Refusals = append(m.Refusals, fmt.Sprintf("%s is kept: %s is set too: write its entries as rules there, and unset it", k, toKey))
			continue
		}
		entries := strings.Fields(rawValue(cfg, k))
		if len(entries) == 0 {
			m.Unsets = append(m.Unsets, k)
			m.Notes = append(m.Notes, fmt.Sprintf("%s is dropped: it is empty", k))
			continue
		}
		rules := make([]string, len(entries))
		for i, entry := range entries {
			rules[i] = rule(entry)
		}
		value := strings.Join(rules, " ")
		if _, err := parse(toKey.String(), value); err != nil {
			m.Refusals = append(m.Refusals, fmt.Sprintf("%s is kept: its entries are no rules: %s", k, err))
			continue
		}
		m.Sets = append(m.Sets, set("node", toKey.Option, value))
		m.Unsets = append(m.Unsets, k)
		m.Notes = append(m.Notes, fmt.Sprintf("%s becomes %s = %s", k, toKey, value))
	}
}

// migrateRemovedKeywords removes what om no longer reads, so that a
// validation names what is wrong rather than what is obsolete.
func migrateRemovedKeywords(cfg *xconfig.T, m *Migration) {
	for _, section := range removedNodeSections {
		if cfg.HasSectionString(section) {
			m.Deletes = append(m.Deletes, section)
			m.Notes = append(m.Notes, fmt.Sprintf("the %s section is deleted: om no longer reads it", section))
		}
	}
	unset := func(section string, options ...string) {
		for _, option := range cfg.Keys(section) {
			if base, _ := cutScope(option); slices.Contains(options, base) {
				k := key.New(section, option)
				m.Unsets = append(m.Unsets, k)
				m.Notes = append(m.Notes, fmt.Sprintf("%s is dropped: om no longer reads it", k))
			}
		}
	}
	unset("node", "default_mon_format", "dbopensvc", "dbcompliance", "dblogcron", "db_update_interval")
	unset("reboot", "schedule", "once")
	for _, section := range sectionsOf(cfg, "arbitrator") {
		unset(section, "timeout", "secret")
	}
	for _, section := range relayHeartbeats(cfg) {
		if cfg.HasKey(key.New(section, "username")) {
			unset(section, "secret")
		}
	}
}

// reportNodeDecisions reports what no rule can write, as what replaces it is
// a decision: a heartbeat relay user and its password, a switch credential.
func reportNodeDecisions(cfg *xconfig.T, m *Migration) {
	for _, section := range relayHeartbeats(cfg) {
		if cfg.HasKey(key.New(section, "secret")) && !cfg.HasKey(key.New(section, "username")) {
			m.Refusals = append(m.Refusals, fmt.Sprintf("%s: a relay heartbeat authenticates with the username and the password of a user of the relay with the heartbeat grant, and the secret is not read: set %s.username and %s.password", section, section, section))
		}
	}
	for _, section := range sectionsOf(cfg, "arbitrator") {
		// An arbitrator written with name, the v2 keyword, was reached
		// on the 1214 port of a v2 agent. One written with uri, the om
		// keyword, is reached on listener.port as its admin meant.
		if cfg.HasKey(key.New(section, "uri")) {
			continue
		}
		uri := rawValue(cfg, key.New(section, "name"))
		if arbitratorDialsTheListenerPort(uri) {
			m.Refusals = append(m.Refusals, fmt.Sprintf("%s: %s.name = %s names no port, and om reaches it on listener.port, 1215 by default, where a v2 agent was reached on 1214: set %s.uri = %s:1214 if the arbitrator still runs a v2 agent", section, section, uri, section, uri))
		}
	}
	for _, section := range sectionsOf(cfg, "switch") {
		if rawValue(cfg, key.New(section, "method")) == "telnet" {
			m.Refusals = append(m.Refusals, fmt.Sprintf("%s: telnet sends the password in clear and is refused: set %s.method = ssh, with a key or a password secret", section, section))
		}
	}
	// Granting the collector the root actions it queues is a decision,
	// which the default refuses.
	// A node configuration is read with the cluster one, as om merges
	// them: either may name the collector, and either set the keyword.
	actionsKey := key.New(kwCollectorActions.Section, kwCollectorActions.Option)
	if cfg.HasKey(actionsKey) || (m.cluster != nil && m.cluster.HasKey(actionsKey)) {
		return
	}
	named, ok := collectorNamedBy(cfg)
	where := named.String()
	if !ok && m.cluster != nil {
		named, ok = collectorNamedBy(m.cluster)
		where = named.String() + " of the cluster configuration"
	}
	if ok {
		m.Refusals = append(m.Refusals, fmt.Sprintf("%s names a collector, and %s is not set: the node ran the actions the collector queued for it, as root, and om refuses them, saying it to the collector: set %s = true to run them", where, actionsKey, actionsKey))
	}
}

// collectorNamedBy returns the key naming the collector om feeds: a
// collector one, or a deprecated node.collector* one. The v2
// node.dbopensvc names none: om ignores it, and the migration drops it.
func collectorNamedBy(cfg *xconfig.T) (key.T, bool) {
	for _, k := range []key.T{
		key.New(kwCollectorURL.Section, kwCollectorURL.Option),
		key.New(kwCollectorFeeder.Section, kwCollectorFeeder.Option),
		key.New(kwCollectorServer.Section, kwCollectorServer.Option),
		key.New(kwNodeCollector.Section, kwNodeCollector.Option),
		key.New(kwNodeCollectorFeeder.Section, kwNodeCollectorFeeder.Option),
		key.New(kwNodeCollectorServer.Section, kwNodeCollectorServer.Option),
	} {
		if cfg.HasKey(k) {
			return k, true
		}
	}
	return key.T{}, false
}

// arbitratorDialsTheListenerPort says whether om checks the arbitrator of the
// uri by a tcp connect to the port of the cluster listener: a uri with no
// http scheme and no port, as the daemon dials it.
func arbitratorDialsTheListenerPort(uri string) bool {
	if uri == "" || strings.HasPrefix(uri, "http") {
		return false
	}
	return !strings.Contains(uri, ":")
}

// relayHeartbeats returns the heartbeat sections of type relay.
func relayHeartbeats(cfg *xconfig.T) []string {
	l := make([]string, 0)
	for _, section := range sectionsOf(cfg, "hb") {
		if rawValue(cfg, key.New(section, "type")) == "relay" {
			l = append(l, section)
		}
	}
	return l
}

// renameKey writes the value of a key under another option of its section,
// and drops it. A key whose new option is set too is dropped only when the
// two say the same.
func renameKey(cfg *xconfig.T, m *Migration, from key.T, to string) {
	value := rawValue(cfg, from)
	toKey := key.New(from.Section, to)
	if cfg.HasKey(toKey) {
		if rawValue(cfg, toKey) == value {
			m.Unsets = append(m.Unsets, from)
			m.Notes = append(m.Notes, fmt.Sprintf("%s is dropped: %s says the same", from, toKey))
		} else {
			m.Refusals = append(m.Refusals, fmt.Sprintf("%s is kept: %s is set too, to another value: unset the one you do not mean", from, toKey))
		}
		return
	}
	m.Sets = append(m.Sets, set(from.Section, to, value))
	m.Unsets = append(m.Unsets, from)
	m.Notes = append(m.Notes, fmt.Sprintf("%s becomes %s", from, toKey))
}

// sectionsOf returns the sections of a group, as "hb" for "hb#1" and "hb#2".
func sectionsOf(cfg *xconfig.T, group string) []string {
	l := make([]string, 0)
	for _, section := range cfg.SectionStrings() {
		if section == group || strings.HasPrefix(section, group+"#") {
			l = append(l, section)
		}
	}
	return l
}

// rawValue returns the value of a key as written, unevaluated.
func rawValue(cfg *xconfig.T, k key.T) string {
	v, _ := cfg.GetStrict(k)
	return v
}

// withScope returns the option written for the node scope names, or the
// option itself when scope is empty.
func withScope(option, scope string) string {
	if scope == "" {
		return option
	}
	return option + "@" + scope
}
