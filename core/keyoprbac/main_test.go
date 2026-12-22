package keyoprbac

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/daemon/rbac"
)

// noGrant is the user the policy is written for: one the api did not already
// let through as root.
var noGrant = rbac.Grants{}

// none is a section holding nothing but the keyword being checked.
var none = section()

// section builds the accessor the policy reads the rest of a section through.
func section(options ...string) Section {
	set := make(map[string]bool, len(options))
	for _, option := range options {
		set[option] = true
	}
	return func(option string) bool { return set[option] }
}

func TestDeniedByDriverGroup(t *testing.T) {
	// A driver group the policy says nothing about is refused whatever the
	// keyword, including a keyword nobody has written yet. This is the
	// property the table exists to keep: a driver added to om later is
	// refused until a rule allows it, rather than allowed until someone
	// remembers to refuse it.
	for _, section := range []string{"disk#1", "sync#1", "app#1", "share#1", "expose#1", "certificate#1"} {
		require.Errorf(t, Denied(noGrant, naming.KindSvc, section, "type", "whatever", none), "section %s", section)
		require.Errorf(t, Denied(noGrant, naming.KindSvc, section, "a_keyword_of_a_driver_added_later", "x", none), "section %s", section)
	}
	assert.EqualError(t, Denied(noGrant, naming.KindSvc, "disk#1", "name", "x", none), "this driver group requires the root grant")
}

func TestAllowedInAGroupWithNoRuleForTheKeyword(t *testing.T) {
	// A group the policy admits is writable except for the keywords it names.
	for _, section := range []string{"container#1", "task#1", "volume#1", "DEFAULT", "env", "labels"} {
		require.NoErrorf(t, Denied(noGrant, naming.KindSvc, section, "a_keyword_with_no_rule", "x", none), "section %s", section)
	}
}

func TestDeniedKeywords(t *testing.T) {
	for _, section := range []string{"container#1", "task#1"} {
		for _, option := range []string{"run_args", "dns", "dns_search"} {
			err := Denied(noGrant, naming.KindSvc, section, option, "x", none)
			require.Errorf(t, err, "%s.%s", section, option)
			assert.EqualError(t, err, "requires the root grant")
		}
	}
	assert.EqualError(t, Denied(noGrant, naming.KindSvc, "DEFAULT", "pre_monitor_action", "/bin/true", none), "requires the root grant")
}

func TestRestoreFromIsSetByTheDaemon(t *testing.T) {
	// The snapshot may be of an object of another namespace: only root
	// names one, the daemon on a create from a store, and anyone may take
	// it away.
	assert.EqualError(t, Denied(noGrant, naming.KindSvc, "DEFAULT", "restore_from", "tar1 ns2/svc/web 7c0e41d2", none), "requires the root grant")
	assert.NoError(t, DeniedUnset(noGrant, naming.KindSvc, "DEFAULT", "restore_from", "tar1 ns2/svc/web 7c0e41d2", none))
}

func TestDeniedByValue(t *testing.T) {
	cases := []struct {
		section string
		option  string
		value   string
		denied  bool
	}{
		{"container#1", "type", "docker", false},
		{"container#1", "type", "podman", false},
		{"container#1", "type", "oci", false},
		{"container#1", "type", "kvm", false},
		{"container#1", "type", "lxc", true},
		{"task#1", "type", "docker", false},
		{"task#1", "type", "host", true},
		{"fs#1", "type", "flag", false},
		{"fs#1", "type", "xfs", true},
		{"fs#1", "type", "zfs", true},
		{"DEFAULT", "monitor_action", "switch", false},
		{"DEFAULT", "monitor_action", "freezestop", false},
		{"DEFAULT", "monitor_action", "none", false},
		{"DEFAULT", "monitor_action", "reboot", true},
		{"DEFAULT", "monitor_action", "crash", true},

		{"container#1", "volume_mounts", "data:/data:rw", false},
		{"container#1", "volume_mounts", "data/html:/usr/share/nginx/html:ro", false},
		{"container#1", "volume_mounts", "/etc:/etc:ro", true},
		{"container#1", "volume_mounts", "/srv/data:/data:rw", true},
		{"container#1", "volume_mounts", "a:/a ../../etc:/etc", true},
		{"container#1", "volume_mounts", "a/../../etc:/etc", true},
		{"container#1", "volume_mounts", "tmpfs:/var/lib/opensvc:size=16m", false},
		{"task#1", "volume_mounts", "tmpfs:/tmp", false},
		{"container#1", "volume_mounts", "tmpfs:/a/../../etc", true},

		{"volume#1", "install", "/etc/nginx.conf from https://example.com/c source https://example.com/c", false},
		{"volume#1", "install", "/etc/nginx.conf source /etc/shadow", true},
		{"volume#1", "install", "/bin/sh from ./cfg/c key sh mode 4755 user 0", true},
		{"volume#1", "install", "/srv/ mode 2775", true},
		{"volume#1", "install", "/srv/ mode 1777", false},
		{"volume#1", "install", "/etc/nginx.conf from ./cfg/c mode 0640 user 101", false},
		{"volume#1", "install", "/run/pw from ./sec/s key pw source random", false},
		{"volume#1", "install", "/run/pw from ./sec/s key pw source /dev/urandom", true},
		{"volume#1", "install", "/web/html/index.html.gz required source https://github.com/opensvc/oc3-frontend/releases/latest/download/index.html.gz", false},
		{"volume#1", "install", "/web/index.html source /srv/www/index.html", true},
		{"volume#1", "install", "/bin/tool source https://example.com/tool mode 4755 user 0", true},

		{"container#1", "environment", "A=1 PW from ./sec/s key pw", false},
		{"container#1", "environment", "PW from ./sec/s key pw source random", false},
		{"container#1", "environment", "PW from ./sec/s key pw source https://example.com/pw", false},
		{"container#1", "environment", "PW from ./sec/s key pw source /etc/shadow", true},
		{"container#1", "environment", "PW from ./sec/s key pw source /dev/urandom", true},
		{"container#1", "environment", "PW from ./sec/s key pw source http:///etc/shadow", true},
		{"container#1", "create_environment", "PW from ./sec/s key pw source /etc/shadow", true},
		{"container#1", "create_environment", "LANG=C", true},
		{"container#1", "create_secrets_environment", "LD_PRELOAD=s/key", true},
		{"container#1", "create_configs_environment", "PATH=c/key", true},
		{"task#1", "environment", "PW from ./sec/s key pw source random", false},
		{"task#1", "environment", "PW from ./sec/s key pw source /etc/shadow", true},
		{"volume#1", "perm", "0644", false},
		{"volume#1", "perm", "644", false},
		{"volume#1", "perm", "1777", false},
		{"volume#1", "perm", "2755", true},
		{"volume#1", "perm", "4755", true},
		{"volume#1", "dirperm", "6755", true},
		{"volume#1", "dirperm", "0755", false},

		{"share#1", "type", "nfs", false},
		{"share#1", "type", "smb", true},
		{"share#1", "path", "data", false},
		{"share#1", "path", "data/", false},
		{"share#1", "path", "data/.", false},
		{"share#1", "path", "volume#1:/", false},
		{"share#1", "path", "volume#data:/", false},
		{"share#1", "path", "volume#1:/x/..", false},
		{"share#1", "path", "data/www", true},
		{"share#1", "path", "volume#1:/www", true},
		{"share#1", "path", "volume#1:", true},
		{"share#1", "path", "fs#1:/", true},
		{"share#1", "path", "volume:/", true},
		{"share#1", "path", "/srv/data", true},
		{"share#1", "path", "/", true},
		{"share#1", "path", "", true},
		{"share#1", "path", "../etc", true},
		{"share#1", "opts", "*(ro)", false},
		{"share#1", "opts", "10.0.0.0/24(rw,sync,no_subtree_check,root_squash) client1(ro,all_squash,anonuid=1000,anongid=1000)", false},
		{"share#1", "opts", "*(rw,sec=krb5:krb5i:krb5p)", false},
		{"share#1", "opts", "*(sync,wdelay,hide,no_subtree_check,sec=sys,rw,secure,root_squash,no_all_squash)", false},
		{"share#1", "opts", "*(rw,no_root_squash)", true},
		{"share#1", "opts", "*(rw,all_squash,anonuid=0)", true},
		{"share#1", "opts", "*(rw,anongid=0)", true},
		{"share#1", "opts", "*(rw,anonuid=root)", true},
		{"share#1", "opts", "*(rw,fsid=0)", true},
		{"share#1", "opts", "*(rw,fsid=12)", true},
		{"share#1", "opts", "*(rw,crossmnt)", true},
		{"share#1", "opts", "*(rw,nohide)", true},
		{"share#1", "opts", "*(rw,insecure)", true},
		{"share#1", "opts", "*(rw,refer=/x@otherhost)", true},
		{"share#1", "opts", "*(rw,sec=)", true},
		{"share#1", "opts", "*(ro) *(rw,no_root_squash)", true},
		{"share#1", "opts", "-a(ro)", true},
		{"share#1", "opts", "*", true},
		{"share#1", "opts", "*(ro", true},
		{"share#1", "opts", "", true},
	}
	for _, tc := range cases {
		err := Denied(noGrant, naming.KindSvc, tc.section, tc.option, tc.value, none)
		if tc.denied {
			require.Errorf(t, err, "%s.%s=%s must be denied", tc.section, tc.option, tc.value)
		} else {
			require.NoErrorf(t, err, "%s.%s=%s must be allowed", tc.section, tc.option, tc.value)
		}
	}
}

func TestDeniedTriggersOnEveryGroup(t *testing.T) {
	// A trigger runs a command of the user's choosing, so it is refused
	// wherever it is set, including in the groups the policy otherwise
	// admits.
	for _, section := range []string{"container#1", "task#1", "fs#1", "ip#1", "volume#1", "DEFAULT", "disk#1"} {
		for _, option := range []string{"pre_start", "post_stop", "blocking_pre_run", "pre_unprovision"} {
			err := Denied(noGrant, naming.KindSvc, section, option, "/bin/rm -rf /", none)
			require.Errorf(t, err, "%s.%s", section, option)
			assert.EqualErrorf(t, err, "triggers require the root grant", "%s.%s", section, option)
		}
	}
}

func TestDeniedIgnoresTheIndexAndTheScope(t *testing.T) {
	// The resource index and the scoping suffix do not change what a keyword
	// is, so neither is a way around a rule.
	assert.Error(t, Denied(noGrant, naming.KindSvc, "container#12", "run_args", "x", none))
	assert.Error(t, Denied(noGrant, naming.KindSvc, "container#a-name", "run_args", "x", none))
	assert.Error(t, Denied(noGrant, naming.KindSvc, "container#1", "run_args@node1", "x", none))
	assert.Error(t, Denied(noGrant, naming.KindSvc, "container#1", "dns@fr-par", "x", none))
	assert.Error(t, Denied(noGrant, naming.KindSvc, "container#1", "type@node1", "lxc", none))
	assert.NoError(t, Denied(noGrant, naming.KindSvc, "container#1", "type@node1", "docker", none))
}

func TestDeniedHonorsTheGrantTheRuleNames(t *testing.T) {
	// A priority weighs the objects of one namespace against those of
	// another, so it takes a grant of its own rather than root.
	err := Denied(noGrant, naming.KindSvc, "DEFAULT", "priority", "10", none)
	require.Error(t, err)
	assert.EqualError(t, err, "requires the prioritizer grant")

	assert.NoError(t, Denied(rbac.Grants{rbac.GrantPrioritizer}, naming.KindSvc, "DEFAULT", "priority", "10", none))
	// A negative priority goes around the limit the node sets on the actions
	// running at once, which is root's to decide.
	for _, v := range []string{"0", " 0 ", "-0", "1", "50"} {
		assert.NoError(t, Denied(rbac.Grants{rbac.GrantPrioritizer}, naming.KindSvc, "DEFAULT", "priority", v, none), "%q", v)
	}
	for _, v := range []string{"-1", " -1", "-50", "-99999999999999999999", "{env.unknown}"} {
		err = Denied(rbac.Grants{rbac.GrantPrioritizer}, naming.KindSvc, "DEFAULT", "priority", v, none)
		assert.EqualError(t, err, "a negative priority requires the root grant", "%q", v)
		assert.EqualError(t, DeniedUnset(rbac.Grants{rbac.GrantPrioritizer}, naming.KindSvc, "DEFAULT", "priority@n1", v, none),
			"a negative priority requires the root grant", "%q unset", v)
		assert.NoError(t, Denied(rbac.Grants{rbac.GrantRoot}, naming.KindSvc, "DEFAULT", "priority", v, none), "%q", v)
	}
	assert.Error(t, Denied(rbac.Grants{rbac.GrantPrioritizer}, naming.KindSvc, "container#1", "run_args", "x", none),
		"the prioritizer grant must not open the keywords asking for root")

	// The api lets a root user through before asking, but the rule says the
	// same thing on its own.
	assert.NoError(t, Denied(rbac.Grants{rbac.GrantRoot}, naming.KindSvc, "container#1", "run_args", "x", none))
}

func TestDocSaysWhatTheRuleEnforces(t *testing.T) {
	assert.Equal(t, "Requires the root grant.", Doc(naming.KindSvc, "container", "run_args"))
	assert.Equal(t, "Requires the root grant.", Doc(naming.KindSvc, "container#1", "dns"))
	assert.Equal(t, "Requires the root grant, except for the values oci, docker, podman, kvm.", Doc(naming.KindSvc, "container", "type"))
	assert.Equal(t, "Requires the root grant, except for the values flag.", Doc(naming.KindSvc, "fs", "type"))
	assert.Equal(t, "Requires the root grant, except for a cni address, for a netns address om draws from a cluster network, other than a layer 2 one, and for a host address om draws from a lan network, on the interface and with the netmask the network says.", Doc(naming.KindSvc, "ip", "type"))
	assert.Equal(t, "Requires the root grant.", Doc(naming.KindSvc, "ip", "name"))
	assert.Equal(t, "A network named by a path requires the root grant.", Doc(naming.KindSvc, "ip", "network"))
	assert.Equal(t, "Host path mounts in container require the root grant.", Doc(naming.KindSvc, "container", "volume_mounts"))
	assert.Equal(t, "A server-local source uri requires the root grant.", Doc(naming.KindSvc, "container", "environment"))
	assert.Equal(t, "A server-local source uri requires the root grant.", Doc(naming.KindSvc, "task", "environment"))
	assert.Equal(t, "A server-local source uri, or a setuid or setgid mode, requires the root grant.", Doc(naming.KindSvc, "volume", "install"))
	assert.Equal(t, "Requires the prioritizer grant, and a negative priority requires the root grant.", Doc(naming.KindSvc, "DEFAULT", "priority"))
	assert.Equal(t, "Triggers require the root grant.", Doc(naming.KindSvc, "container", "pre_start"))
	assert.Equal(t, "This driver group requires the root grant.", Doc(naming.KindSvc, "disk", "name"))

	// A keyword any user may set says nothing, rather than saying it needs
	// nothing on every keyword of every driver.
	assert.Equal(t, "", Doc(naming.KindSvc, "container", "command"))
	assert.Equal(t, "An image starting with a '-' requires the root grant.", Doc(naming.KindSvc, "container", "image"))
	assert.Equal(t, "", Doc(naming.KindSvc, "env", "anything"))
}

// A network is a name: a cni address reads the configuration named after it,
// and runs the plugin it names, so a path to a configuration elsewhere is
// root's to write.
func TestANetworkIsNamedNotPathed(t *testing.T) {
	for _, v := range []string{"../../tmp/evil", "/tmp/evil", "a/b", "..", "."} {
		assert.Error(t, Denied(noGrant, naming.KindSvc, "ip#1", "network", v, section("type")), v)
	}
	assert.NoError(t, Denied(noGrant, naming.KindSvc, "ip#1", "network", "backend1", section("type")))
	assert.NoError(t, Denied(rbac.Grants{rbac.GrantRoot}, naming.KindSvc, "ip#1", "network", "../x", section("type")))
}

func TestIPDrawnFromAClusterNetwork(t *testing.T) {
	// A cni address is the network's to choose, and the driver has no keyword
	// naming one.
	assert.NoError(t, Denied(noGrant, naming.KindSvc, "ip#1", "type", "cni", section("network", "netns")))

	// A netns address is om's to choose when the resource names a network to
	// draw from and no address of its own.
	assert.NoError(t, Denied(noGrant, naming.KindSvc, "ip#1", "type", "netns", section("network", "netns")))
	assert.NoError(t, Denied(noGrant, naming.KindSvc, "ip#1", "type", "netns", section("network")))

	// Naming the address is what a user holding no root grant may not do,
	// whether instead of a network or alongside one.
	assert.Error(t, Denied(noGrant, naming.KindSvc, "ip#1", "type", "netns", section("name")))
	assert.Error(t, Denied(noGrant, naming.KindSvc, "ip#1", "type", "netns", section("network", "name")))
	assert.Error(t, Denied(noGrant, naming.KindSvc, "ip#1", "type", "netns", none),
		"a netns resource drawing from no network has an address of its own")

	// A scope is not a way around it: the section is read as written, so a
	// name set for a peer node counts here.
	assert.Error(t, Denied(noGrant, naming.KindSvc, "ip#1", "type", "netns", section("network", "name")))

	// Every other ip type addresses a node interface, but for a host address
	// drawn from a network: that the network is a lan one is checked where
	// the network is known, and a host address naming no network names its
	// own.
	for _, typ := range []string{"route", "sgcp_dnsalias", "amazon", ""} {
		assert.Errorf(t, Denied(noGrant, naming.KindSvc, "ip#1", "type", typ, section("network")), "type %s", typ)
	}
	assert.Error(t, Denied(noGrant, naming.KindSvc, "ip#1", "type", "host", none))

	// The keywords naming an address, or the link that carries it, are the
	// node administrator's whatever the type.
	for _, option := range []string{"name", "dev", "gateway", "netmask", "macaddr", "mode", "alias", "vlan_tag", "vlan_mode", "del_net_route", "check_carrier"} {
		assert.Errorf(t, Denied(noGrant, naming.KindSvc, "ip#1", option, "x", section("network")), "option %s", option)
	}

	// An ip keyword added to a driver later is refused until the policy has
	// weighed it, as a whole group is.
	assert.Error(t, Denied(noGrant, naming.KindSvc, "ip#1", "an_ip_keyword_added_later", "x", section("network")))

	// What the object does with the address it was given stays open, which is
	// every keyword an ip.cni resource needs.
	for _, option := range []string{"network", "netns", "nsdev", "expose", "dns_name_suffix"} {
		value := "x"
		if option == "netns" {
			// A namespace is one of a container of the object.
			value = "container#0"
		}
		assert.NoErrorf(t, Denied(noGrant, naming.KindSvc, "ip#1", option, value, none), "option %s", option)
	}
}

func TestDeniedWithoutASectionRefuses(t *testing.T) {
	// A rule about the setup cannot be answered without the section, and a
	// check that could not run is not a check that passed.
	assert.Error(t, Denied(noGrant, naming.KindSvc, "ip#1", "type", "netns", nil))
	assert.Error(t, Denied(noGrant, naming.KindSvc, "ip#1", "type", "cni", nil))
	assert.Error(t, Denied(noGrant, naming.KindSvc, "container#1", "volume_mounts", "a:/a", nil))

	// A rule that reads only the keyword still answers.
	assert.NoError(t, Denied(noGrant, naming.KindSvc, "container#1", "command", "nginx", nil))
	assert.Error(t, Denied(noGrant, naming.KindSvc, "container#1", "run_args", "x", nil))
}

// TestEveryRuleIsDocumented keeps the table honest: a rule with no reason
// enforces something the documentation cannot explain.
func TestEveryRuleIsDocumented(t *testing.T) {
	check := func(name string, rule Rule) {
		assert.NotEmptyf(t, rule.Reason, "%s has no reason", name)
		assert.NotEmptyf(t, rule.Grant, "%s names no grant", name)
		assert.Falsef(t, rule.Denies != nil && len(rule.Values) > 0,
			"%s has both Values and Denies, and Denies would win", name)
	}
	for group, groupPolicy := range rules {
		if groupPolicy.Default != nil {
			check(group+" default", *groupPolicy.Default)
		}
		for kind, rule := range groupPolicy.KindDefaults {
			name := group + " default on a " + kind.String()
			check(name, *rule)
			assert.NotEmptyf(t, Doc(kind, group, "a_keyword_with_no_rule"), "%s documents nothing", name)
		}
		for option, rule := range groupPolicy.Rules {
			name := group + "." + option
			if rule.Grant == "" {
				// A zero rule is a keyword the group opens on purpose.
				assert.Emptyf(t, rule.Reason, "%s is open but gives a reason", name)
				assert.Emptyf(t, Doc(naming.KindSvc, group, option), "%s is open but documents a grant", name)
				continue
			}
			check(name, rule)
			assert.NotEmptyf(t, Doc(naming.KindSvc, group, option), "%s documents nothing", name)
		}
	}
}

// TestCommonKeywordsSurviveAGroupDefault pins that giving a group a Default
// refuses the keywords of its drivers, not the keywords every section carries.
// A user who may create an ip resource may still say it is optional, tag it,
// or put it in a subset.
func TestCommonKeywordsSurviveAGroupDefault(t *testing.T) {
	for _, option := range []string{"optional", "disable", "monitor", "standby", "shared", "tags", "subset", "restart", "restart_delay", "provision", "start_requires"} {
		assert.NoErrorf(t, Denied(noGrant, naming.KindSvc, "ip#1", option, "true", section("network")), "option %s", option)
		assert.Emptyf(t, Doc(naming.KindSvc, "ip", option), "option %s", option)
	}

	// A trigger is a common keyword too, and stays refused everywhere.
	assert.Error(t, Denied(noGrant, naming.KindSvc, "ip#1", "pre_start", "/bin/true", section("network")))
}

// The limits on what a namespace takes of the cluster are given from outside
// it: administering a namespace is not rationing the cluster between them.
func TestSettingTheLimitsOfANamespaceNeedsTheSquatterGrant(t *testing.T) {
	squatter := rbac.Grants{rbac.GrantSquatter}
	admin := rbac.Grants{rbac.NewGrant(rbac.RoleAdmin, "test")}

	for _, tc := range []struct{ section, option string }{
		{"claim#1", "type"},
		{"claim#1", "name"},
		{"claim#1", "limit"},
		{"DEFAULT", "pg_cpus"},
		{"DEFAULT", "pg_cpu_quota"},
		{"DEFAULT", "pg_mem_limit"},
	} {
		name := tc.section + "." + tc.option
		assert.NoErrorf(t, Denied(squatter, naming.KindNscfg, tc.section, tc.option, "x", none),
			"%s: a squatter sets the limits", name)
		assert.EqualErrorf(t, Denied(admin, naming.KindNscfg, tc.section, tc.option, "x", none),
			reasonSquatter, "%s: an admin of the namespace does not", name)
		assert.EqualErrorf(t, Denied(noGrant, naming.KindNscfg, tc.section, tc.option, "x", none),
			reasonSquatter, "%s: no grant sets nothing", name)
	}
}

// The same pg keyword on an object caps that object alone, and stays the
// object administrator's to set.
func TestThePgKeywordsOfAnObjectAreNotRationed(t *testing.T) {
	for _, option := range []string{"pg_cpus", "pg_cpu_quota", "pg_mem_limit"} {
		for _, kind := range []naming.Kind{naming.KindSvc, naming.KindVol} {
			assert.NoErrorf(t, Denied(noGrant, kind, "DEFAULT", option, "x", none),
				"%s DEFAULT.%s", kind, option)
		}
	}
}

// A volume is the storage itself, so its resources are not the namespace
// administrator's to edit. The same driver groups on a service describe what
// the service asks for and does with what it was given, which is theirs.
func TestTheResourcesOfAVolumeNeedTheRootGrant(t *testing.T) {
	admin := rbac.Grants{rbac.NewGrant(rbac.RoleAdmin, "test")}

	// A volume served by a pool carries volume sections when the pool builds
	// it out of other volumes, and filesystem sections for what it exposes.
	// Neither was asked for by the namespace: both were written when the
	// volume was served.
	for _, option := range []string{"name", "pool", "size", "access", "configs", "secrets", "directories", "install", "mnt", "dev", "mkfs_opt", "a_keyword_of_a_driver_added_later"} {
		for _, sec := range []string{"volume#1", "fs#1"} {
			err := Denied(admin, naming.KindVol, sec, option, "x", none)
			require.Errorf(t, err, "%s.%s", sec, option)
			assert.EqualErrorf(t, err, "a resource of a volume requires the root grant", "%s.%s", sec, option)
		}
	}

	// A flag is a file in the object var directory, and an open filesystem
	// type on a service. On a volume it is part of the storage all the same.
	assert.NoError(t, Denied(admin, naming.KindSvc, "fs#1", "type", "flag", none))
	assert.Error(t, Denied(admin, naming.KindVol, "fs#1", "type", "flag", none))

	// The same sections of a service are the consumer asking for storage and
	// saying what it does with it, which is what an object administrator is
	// for.
	for _, option := range []string{"name", "pool", "size", "access", "configs", "secrets", "directories", "mnt", "mkfs_opt"} {
		assert.NoErrorf(t, Denied(admin, naming.KindSvc, "volume#1", option, "x", none), "volume#1.%s", option)
	}

	// What a volume is was decided when it was served, so the keywords that
	// say it are refused the same way its resources are.
	for _, option := range []string{"pool", "nodes", "access", "children", "devices_from", "id", "orchestrate", "a_keyword_of_a_kind_added_later"} {
		err := Denied(admin, naming.KindVol, "DEFAULT", option, "x", none)
		require.Errorf(t, err, "DEFAULT.%s", option)
		assert.EqualErrorf(t, err, "a volume keyword other than size requires the root grant", "DEFAULT.%s", option)
	}

	// The size is the exception, because the pool claim of the namespace is
	// what rations it. The claim is enforced on the write, not here.
	assert.NoError(t, Denied(admin, naming.KindVol, "DEFAULT", "size", "1g", none))

	// The same keywords of a service say what the object administrator asked
	// for, and stay theirs.
	for _, option := range []string{"pool", "nodes", "access", "orchestrate"} {
		assert.NoErrorf(t, Denied(admin, naming.KindSvc, "DEFAULT", option, "x", none), "DEFAULT.%s", option)
	}

	// The keywords every section carries survive the rule, as they do every
	// other group default, in the resource sections and in DEFAULT.
	for _, option := range []string{"optional", "disable", "monitor", "standby", "shared", "tags", "subset", "comment"} {
		assert.NoErrorf(t, Denied(admin, naming.KindVol, "fs#1", option, "true", none), "fs#1.%s", option)
	}
	for _, option := range []string{"comment", "disable", "pg_cpu_shares"} {
		assert.NoErrorf(t, Denied(admin, naming.KindVol, "DEFAULT", option, "x", none), "DEFAULT.%s", option)
	}
}

// A task.acme runs om's own action, so a namespace administrator may ask for
// one. The acme section of a sec is theirs too, but the host path its
// renewal writes in as root.
// A subset runs its resources in parallel or one after the other, which is
// the object's business. A keyword subsets gain later is weighed first.
func TestSubsetParallel(t *testing.T) {
	assert.NoError(t, Denied(noGrant, naming.KindSvc, "subset#container:oc3", "parallel", "true", none))
	assert.NoError(t, Denied(noGrant, naming.KindVol, "subset#fs:data", "parallel@node1", "true", none))
	assert.Error(t, Denied(noGrant, naming.KindSvc, "subset#container:oc3", "future_keyword", "x", none), "unweighed keywords need the root grant")
	assert.Error(t, Denied(noGrant, naming.KindSvc, "subset#container:oc3", "pre_start", "/bin/true", none), "a trigger needs the root grant on a subset too")
}

func TestAcmeRules(t *testing.T) {
	assert.NoError(t, Denied(noGrant, naming.KindSvc, "task#acme", "type", "acme", none))
	assert.Error(t, Denied(noGrant, naming.KindSvc, "task#acme", "type", "host", none))
	assert.NoError(t, Denied(noGrant, naming.KindSvc, "task#acme", "secs", "web ns2/sec/shared", none))
	assert.NoError(t, Denied(noGrant, naming.KindSvc, "task#acme", "webroot", "volume#1:/www", none))
	assert.NoError(t, Denied(noGrant, naming.KindSec, "acme", "directory", "letsencrypt", none))
	assert.NoError(t, Denied(noGrant, naming.KindSec, "acme", "renew_before", "20d", none))
	assert.Error(t, Denied(noGrant, naming.KindSec, "acme", "webroot", "/srv/www", none))
	assert.Error(t, Denied(noGrant, naming.KindSec, "acme", "future_keyword", "x", none), "unweighed keywords need the root grant")
}

// A mount from a resource of the service is the service's own storage, as a
// mount from a vol of the namespace is. Climbing out of it is not.
func TestVolumeMountFromAResource(t *testing.T) {
	assert.NoError(t, Denied(noGrant, naming.KindSvc, "container#1", "volume_mounts", "volume#1:/haproxy/certs:/certs volume#1:/haproxy/haproxy.cfg:/etc/haproxy.cfg:ro", none))
	assert.Error(t, Denied(noGrant, naming.KindSvc, "container#1", "volume_mounts", "volume#1:/../../etc:/x", none))
	assert.Error(t, Denied(noGrant, naming.KindSvc, "container#1", "volume_mounts", "/etc:/x", none))
}

// The shares of a volume are part of the storage, as its filesystems are, so
// the values a service may export are refused on a volume.
func TestDeniedShareOfAVolume(t *testing.T) {
	for option, value := range map[string]string{"type": "nfs", "path": "volume#1:/", "opts": "*(ro)"} {
		require.NoErrorf(t, Denied(noGrant, naming.KindSvc, "share#1", option, value, none), "svc share#1.%s=%s", option, value)
		assert.EqualErrorf(t, Denied(noGrant, naming.KindVol, "share#1", option, value, none), "a resource of a volume requires the root grant", "vol share#1.%s=%s", option, value)
	}
	assert.EqualError(t, Denied(noGrant, naming.KindVol, "share#1", "a_keyword_of_a_driver_added_later", "x", none), "a resource of a volume requires the root grant")
	assert.EqualError(t, Denied(noGrant, naming.KindSvc, "share#1", "a_keyword_of_a_driver_added_later", "x", none), "requires the root grant")
	require.NoError(t, Denied(noGrant, naming.KindSvc, "share#1", "comment", "x", none))
}

// A host address om draws from a network is allowed, the network saying the
// address, the interface and the netmask: a section naming one of them is
// not, and the addr om writes is judged as a keyword of its own.
func TestHostIPType(t *testing.T) {
	assert.NoError(t, Denied(noGrant, naming.KindSvc, "ip#1", "type", "host", section("network")))
	assert.NoError(t, Denied(noGrant, naming.KindSvc, "ip#1", "type", "host", section("network", "addr", "expose")))
	for _, s := range [][]string{{}, {"network", "name"}, {"network", "dev"}, {"network", "netmask"}} {
		assert.Error(t, Denied(noGrant, naming.KindSvc, "ip#1", "type", "host", section(s...)), "%v", s)
	}
}

// Setting addr chooses the address. Taking it away releases what om gave.
func TestAddrMayBeUnset(t *testing.T) {
	assert.EqualError(t, Denied(noGrant, naming.KindSvc, "ip#1", "addr", "fd01::5:52", none),
		"an address of the user's choosing requires the root grant: om writes the address it draws from the network")
	assert.NoError(t, DeniedUnset(noGrant, naming.KindSvc, "ip#1", "addr", "fd01::5:52", none))
	assert.Error(t, DeniedUnset(noGrant, naming.KindSvc, "ip#1", "name", "fd01::5:52", none), "a keyword a user may not set stays one they may not unset")
}

// A container is the object's own: the name the engine knows it by is root's
// to choose, and an image is an operand, never an option of the engine.
func TestAContainerNameAndImageAreTheObjects(t *testing.T) {
	admin := rbac.Grants{rbac.NewGrant(rbac.RoleAdmin, "ns1")}
	set := section("type")
	for _, rid := range []string{"container#1", "task#1"} {
		assert.Error(t, Denied(admin, naming.KindSvc, rid, "name", "other", set), rid)
		assert.NoError(t, Denied(rbac.Grants{rbac.GrantRoot}, naming.KindSvc, rid, "name", "other", set), rid)
		assert.Error(t, Denied(admin, naming.KindSvc, rid, "image", "--privileged", set), rid)
		assert.NoError(t, Denied(admin, naming.KindSvc, rid, "image", "ghcr.io/opensvc/pause", set), rid)
	}
}

// The stores of a sec are its namespace's to declare: a store reached over
// the network, its key kept in a sec. A directory of the node, and a key
// written in the section, are root's.
func TestNamespaceStores(t *testing.T) {
	assert.NoError(t, Denied(noGrant, naming.KindSec, "store#remote", "type", "tar", none))
	assert.NoError(t, Denied(noGrant, naming.KindSec, "store#remote", "url", "sftp://backup@sftp.example/srv", none))
	assert.ErrorContains(t, Denied(noGrant, naming.KindSec, "store#local", "url", "/srv/backups", none), "a directory of the node")
	assert.ErrorContains(t, Denied(noGrant, naming.KindSec, "store#local", "url", "file:///srv/backups", none), "a directory of the node")
	assert.NoError(t, Denied(noGrant, naming.KindSec, "store#remote", "host_key", "ssh-ed25519 AAAA", none))
	assert.NoError(t, Denied(noGrant, naming.KindSec, "store#remote", "ssh_private_key", "from . key ssh_private_key", none))
	assert.ErrorContains(t, Denied(noGrant, naming.KindSec, "store#remote", "ssh_private_key", "-----BEGIN OPENSSH PRIVATE KEY-----", none), "from . key <key>")
	assert.NoError(t, Denied(noGrant, naming.KindSec, "store#remote", "keep", "7d", none))
	assert.Error(t, Denied(noGrant, naming.KindSec, "store#remote", "schedule", "@1d", none), "a keyword the policy has not weighed")
}

// A plakar store of a sec is its namespace's to declare at a sftp server or
// a s3 bucket, which its driver reaches with the credentials of the store
// only. Its passphrase and its credentials are keys of a datastore, never
// values of the section. The other locations, a plakar server over https
// and a directory of the node among them, and the url of another type than
// the one of the section, are root's.
func TestNamespacePlakarStores(t *testing.T) {
	root := rbac.Grants{rbac.GrantRoot}
	assert.NoError(t, Denied(noGrant, naming.KindSec, "store#remote", "type", "plakar", none))
	assert.Error(t, Denied(noGrant, naming.KindSec, "store#remote", "type", "restic", none), "a type the policy has not weighed")
	for _, url := range []string{"sftp://backup@sftp.example/srv", "s3://s3.example/bucket/prefix"} {
		assert.NoError(t, Denied(noGrant, naming.KindSec, "store#remote", "url", url, none), url)
		assert.NoError(t, DeniedByDriver(noGrant, naming.KindSec, "store#remote", "url", url, "plakar", none), url)
	}
	for _, url := range []string{
		"/srv/plakar",
		"fs:///srv/plakar",
		"srv/plakar",
		"http://plakar.example:9876/",
		"https://plakar.example:9876/",
		"https://localhost:1215/",
		"ftp://ftp.example/srv",
		"rclone://remote/srv",
		"stdio://",
		"ptar:///srv/x.ptar",
		"SFTP://backup@sftp.example/srv",
		" sftp://backup@sftp.example/srv",
		"@store",
		"",
	} {
		assert.ErrorContains(t, Denied(noGrant, naming.KindSec, "store#remote", "url", url, none), "requires the root grant", url)
		assert.ErrorContains(t, DeniedByDriver(noGrant, naming.KindSec, "store#remote", "url", url, "plakar", none), "requires the root grant", url)
		assert.NoError(t, Denied(root, naming.KindSec, "store#remote", "url", url, none), url)
		assert.NoError(t, DeniedByDriver(root, naming.KindSec, "store#remote", "url", url, "plakar", none), url)
	}

	// The url is held to the schemes of the type of its section: a tar
	// store stays a sftp server.
	assert.NoError(t, DeniedByDriver(noGrant, naming.KindSec, "store#remote", "url", "sftp://backup@sftp.example/srv", "tar", none))
	for _, url := range []string{"https://plakar.example:9876/", "s3://s3.example/bucket", "/srv/backups"} {
		assert.ErrorContains(t, DeniedByDriver(noGrant, naming.KindSec, "store#remote", "url", url, "tar", none), "a url of a tar store other than sftp://", url)
		assert.NoError(t, DeniedByDriver(root, naming.KindSec, "store#remote", "url", url, "tar", none), url)
	}
	assert.ErrorContains(t, DeniedByDriver(noGrant, naming.KindSec, "store#remote", "url", "/srv/plakar", "plakar", none), "a url of a plakar store other than s3:// or sftp://")
	// A url keyword of another group is not a store url.
	assert.NoError(t, DeniedByDriver(noGrant, naming.KindSvc, "sync#1", "keep", "3", "store", none))

	// A secret is a key of the sec declaring the store, never a value of
	// the section, nor a key of another datastore, read as the object using
	// the store rather than as its writer.
	for option, secret := range map[string]string{
		"passphrase":      "s3cret",
		"ssh_private_key": "-----BEGIN OPENSSH PRIVATE KEY-----",
		"access_key":      "AKIDEXAMPLE",
		"secret_key":      "s3cret",
		"token":           "s3cret",
		"ca":              "-----BEGIN CERTIFICATE-----",
	} {
		assert.NoError(t, Denied(noGrant, naming.KindSec, "store#remote", option, "from . key "+option, none), option)
		assert.ErrorContains(t, Denied(noGrant, naming.KindSec, "store#remote", option, "from ./sec/other key "+option, none), "from . key <key>", option)
		assert.ErrorContains(t, Denied(noGrant, naming.KindSec, "store#remote", option, "from tbk/sec/other key "+option, none), "from . key <key>", option)
		assert.ErrorContains(t, Denied(noGrant, naming.KindSec, "store#remote", option, "from .. key "+option, none), "from . key <key>", option)
		assert.NoError(t, Denied(root, naming.KindSec, "store#remote", option, "from tbk/sec/other key "+option, none), option)
		assert.NoError(t, DeniedByDriver(noGrant, naming.KindSec, "store#remote", option, "from . key "+option, "plakar", none), option)
		assert.ErrorContains(t, Denied(noGrant, naming.KindSec, "store#remote", option, secret, none), "from . key <key>", option)
		assert.ErrorContains(t, Denied(noGrant, naming.KindSec, "store#remote", option, "from .", none), "from . key <key>", option)
		assert.NoError(t, Denied(root, naming.KindSec, "store#remote", option, secret, none), option)
	}
	// The key of the server is public: a value, or a key.
	assert.NoError(t, Denied(noGrant, naming.KindSec, "store#remote", "host_key", "ssh-ed25519 AAAA", none))
	assert.NoError(t, Denied(noGrant, naming.KindSec, "store#remote", "host_key", "from . key host_key", none))
	// The region of a s3 store is no secret either: a value of the section.
	assert.NoError(t, Denied(noGrant, naming.KindSec, "store#remote", "region", "eu-west-3", none))
	assert.NoError(t, DeniedByDriver(noGrant, naming.KindSec, "store#remote", "region", "eu-west-3", "plakar", none))
	assert.NoError(t, Denied(noGrant, naming.KindSec, "store#remote", "keep", "7d", none))
	// A store reached without TLS is root's to decide, whatever the value
	// written: a namespace administrator sets neither true nor false.
	for _, value := range []string{"true", "false"} {
		assert.ErrorContains(t, Denied(noGrant, naming.KindSec, "store#remote", "disable_tls", value, none), "a store reached without TLS requires the root grant", value)
		assert.NoError(t, Denied(root, naming.KindSec, "store#remote", "disable_tls", value, none), value)
	}
	// What the policy has not weighed stays root's.
	for _, option := range []string{"schedule", "insecure", "tls_no_verify", "use_tls", "tls_insecure_no_verify", "endpoint", "identity", "passphrase_cmd"} {
		assert.Error(t, Denied(noGrant, naming.KindSec, "store#remote", option, "x", none), option)
	}
}

// A sync resource of the store type is the namespace's, backing the object
// up into a store of a sec. The stores of the cluster configuration, and the
// other sync drivers, are root's.
func TestSyncIntoANamespaceStore(t *testing.T) {
	assert.NoError(t, Denied(noGrant, naming.KindSvc, "sync#1", "type", "store", none))
	assert.Error(t, Denied(noGrant, naming.KindSvc, "sync#1", "type", "rsync", none))
	assert.NoError(t, Denied(noGrant, naming.KindSvc, "sync#1", "store", "from ./sec/stores store#remote", none))
	assert.ErrorContains(t, Denied(noGrant, naming.KindSvc, "sync#1", "store", "tar1", none), "a store of the cluster configuration")
	for _, option := range []string{"rids", "exclude", "include_refs", "keep", "schedule", "max_delay", "log"} {
		assert.NoError(t, DeniedByDriver(noGrant, naming.KindSvc, "sync#1", option, "", "store", none), option)
		assert.Error(t, DeniedByDriver(noGrant, naming.KindSvc, "sync#1", option, "", "rsync", none), "%s of an rsync", option)
	}
}

// The quiesce of a container runs in the container, its namespace's to set;
// the quiesce of an app runs on the node, root's as the app is.
func TestQuiesceKeywords(t *testing.T) {
	for _, option := range []string{"quiesce", "quiesce_input", "quiesce_ready", "resume_input", "quiesce_timeout"} {
		assert.NoError(t, Denied(noGrant, naming.KindSvc, "container#1", option, "pause", none), option)
	}
	assert.Error(t, Denied(noGrant, naming.KindSvc, "app#1", "quiesce", "/bin/true", none))
	assert.Error(t, Denied(noGrant, naming.KindSvc, "app#1", "resume", "/bin/true", none))
}

func TestKVMKeywords(t *testing.T) {
	root := rbac.Grants{rbac.GrantRoot}
	for _, tc := range []struct {
		option string
		value  string
		denied bool
	}{
		{"vcpus", "2", false},
		{"memory", "2g", false},
		{"cloud_init", "from ./cfg/ci key user-data", false},
		{"disk", "volume#1 volume#2", false},
		{"disk", "disk#1", true},
		{"disk", "/dev/sda", true},
		{"disk", "volume#1 /dev/sda", true},
		{"disk", "volume#", true},
		{"image", "https://cloud-images.ubuntu.com/noble.img", false},
		{"image", "http://images.local/a.qcow2", false},
		{"image", "/etc/shadow", true},
		{"cdrom", "https://images.example.com/debian.iso", false},
		{"cdrom", "/dev/sda", true},
		{"image", "volume#2:/noble.qcow2", false},
		{"cdrom", "volume#2:/isos/debian.iso", false},
		{"image", "volume#2:/../etc/shadow", true},
		{"image", "volume#2:/", true},
		{"image", "disk#1:/x", true},
		{"image", "fs#1:/x", true},
		{"image", "volume#2", true},
		{"image", "file:///etc/shadow", true},
		{"osinfo", "ubuntu24.04", false},
		{"osinfo", "detect=on,require=off", true},
		{"osinfo", "-x", true},
		{"network", "backend3 backend5", false},
		{"network", "../x", true},
		{"virtinst", "virt-install", true},
		{"virtinst_args", "--disk /dev/sda", true},
		{"bridge", "br-prd", true},
		{"network_filter", "false", true},
		{"rcmd", "ssh", true},
		{"osvc_root_path", "/x", true},
		{"hostname", "dev2n2", true},
		{"vsock_port", "1215", true},
		{"a_keyword_added_later", "x", true},
	} {
		err := DeniedByDriver(rbac.Grants{}, naming.KindSvc, "container#1", tc.option, tc.value, "kvm", func(string) bool { return false })
		assert.Equal(t, tc.denied, err != nil, "%s=%s: %v", tc.option, tc.value, err)
		assert.NoError(t, DeniedByDriver(root, naming.KindSvc, "container#1", tc.option, tc.value, "kvm", func(string) bool { return false }), "root: %s", tc.option)
	}
	assert.NoError(t, DeniedByDriver(rbac.Grants{}, naming.KindSvc, "container#1", "tags", "x", "kvm", nil), "a common keyword")
	assert.NoError(t, DeniedByDriver(rbac.Grants{}, naming.KindSvc, "container#1", "virtinst", "x", "docker", nil), "a keyword docker reads nothing of")
}

// The keywords of a store object are judged as the ones of a store section
// of a sec: a namespace administrator declares a store reached over the
// network, with the keys of the store alone, and its share. The shared of a
// tar store, a directory of each node, is root's.
func TestStoreObjectKeywords(t *testing.T) {
	ns := rbac.Grants{rbac.NewGrant(rbac.RoleAdmin, "ns1")}
	root := rbac.Grants{rbac.GrantRoot}
	k := naming.KindStore
	assert.NoError(t, Denied(ns, k, "DEFAULT", "type", "plakar", none))
	assert.NoError(t, Denied(ns, k, "DEFAULT", "url", "sftp://backup@sftp.example/srv", none))
	assert.NoError(t, DeniedByDriver(ns, k, "DEFAULT", "url", "s3://s3.example/bucket", "plakar", none))
	assert.ErrorContains(t, DeniedByDriver(ns, k, "DEFAULT", "url", "s3://s3.example/bucket", "tar", nil), "requires the root grant")
	assert.ErrorContains(t, Denied(ns, k, "DEFAULT", "url", "/srv/backups", nil), "requires the root grant")
	assert.NoError(t, Denied(root, k, "DEFAULT", "url", "/srv/backups", none))
	assert.NoError(t, Denied(ns, k, "DEFAULT", "share", "ns2", none))
	assert.ErrorContains(t, Denied(ns, k, "DEFAULT", "shared", "true", nil), "root")
	assert.ErrorContains(t, Denied(ns, k, "DEFAULT", "passphrase", "from ns1/sec/other key passphrase", nil), "from . key <key>")
	assert.NoError(t, Denied(ns, k, "DEFAULT", "passphrase", "from . key passphrase", none))

	// A sync names a store object by its path, and a store of the
	// cluster configuration, bare, is root's.
	assert.NoError(t, Denied(ns, naming.KindSvc, "sync#1", "store", "./store/remote", none))
	assert.NoError(t, Denied(ns, naming.KindSvc, "sync#1", "store", "system/store/main", none))
	assert.Error(t, Denied(ns, naming.KindSvc, "sync#1", "store", "main", none))
}
