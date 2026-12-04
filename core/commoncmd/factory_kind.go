package commoncmd

import (
	"github.com/spf13/cobra"
)

// NewCmdAny creates the "any" command, whose selector picks objects of any
// kind, where the command of a kind picks the objects of that kind only.
func NewCmdAny() *cobra.Command {
	return &cobra.Command{
		GroupID: GroupIDObjectKinds,
		Use:     "any",
		Short:   "manage objects of any kind, tentatively exposing all commands",
	}
}

// NewCmdCcfg creates the "ccfg" command
func NewCmdCcfg() *cobra.Command {
	return &cobra.Command{
		GroupID: GroupIDObjectKinds,
		Use:     "ccfg",
		Short:   "manage the cluster shared configuration",
		Long: `The cluster nodes merge their private configuration
over the cluster shared configuration.

The shared configuration is hosted in a ccfg-kind object, and is
replicated using the same rules as other kinds of object (last write is
eventually replicated).`,
	}
}

// NewCmdCfg creates the "cfg" command
func NewCmdCfg() *cobra.Command {
	return &cobra.Command{
		GroupID: GroupIDObjectKinds,
		Use:     "cfg",
		Short:   "manage configmaps",
		Long: `A configmap is an unencrypted key-value store.

Values can be binary or text.

A key can be installed as a file in a Vol, then exposed to apps
and containers.

A key can be exposed as a environment variable for apps and
containers.

A signal can be sent to consumer processes upon exposed key value
changes.

The key names can include the '/' character, interpreted as a path separator
when installing the key in a volume.`,
	}
}

// NewCmdSec creates the "sec" command
func NewCmdSec() *cobra.Command {
	return &cobra.Command{
		GroupID: GroupIDObjectKinds,
		Use:     "sec",
		Short:   "manage secrets",
		Long: `A secret is an encrypted key-value store.

Values can be binary or text.

A key can be installed as a file in a Vol, then exposed to apps
and containers.

A key can be exposed as a environment variable for apps and
containers.

A signal can be sent to consumer processes upon exposed key value
changes.

The key names can include the '/' character, interpreted as a path separator
when installing the key in a volume.`,
	}
}

// NewCmdSVC creates the "svc" command
func NewCmdSVC() *cobra.Command {
	return &cobra.Command{
		GroupID: GroupIDObjectKinds,
		Use:     "svc",
		Short:   "manage services",
		Long: `Service objects subsystem.

A service is typically made of ip, app, container and task resources.

They can use support objects like volumes, secrets and configmaps to
isolate lifecycles or to abstract cluster-specific knowledge.`,
	}
}

// NewCmdUsr creates the "usr" command
func NewCmdUsr() *cobra.Command {
	return &cobra.Command{
		GroupID: GroupIDObjectKinds,
		Use:     "usr",
		Short:   "manage users",
		Long: `A user stores the grants and credentials of user of the agent API.

User objects are not necessary with OpenID authentication, as the
grants are embedded in the trusted bearer tokens.`,
	}
}

// NewCmdVol creates the "vol" command
func NewCmdVol() *cobra.Command {
	return &cobra.Command{
		GroupID: GroupIDObjectKinds,
		Use:     "vol",
		Short:   "manage volumes",
		Long: `A volume is a persistent data provider.

A volume is made of disk, fs and sync resources. It is created by a pool,
to satisfy a demand from a volume resource in a service.

Volumes and their subdirectories can be mounted inside containers.`,
	}
}

// NewCmdNscfg creates the "nscfg" command
// NewCmdRegistry creates the "registry" command
func NewCmdRegistry() *cobra.Command {
	return &cobra.Command{
		GroupID: GroupIDObjectKinds,
		Use:     "registry",
		Short:   "manage image registries",
		Long: `A registry describes an image registry: its server, and the
credentials the pulls of the containers naming it log in with, the
username keyword and the password key, encrypted as the keys of a sec.

A container names it with registry = ./registry/<name>, or
<namespace>/registry/<name> for one of another namespace whose share
keyword names its namespace, as the ones the cluster administrator offers
from the system namespace.`,
	}
}

func NewCmdNscfg() *cobra.Command {
	return &cobra.Command{
		GroupID: GroupIDObjectKinds,
		Use:     "nscfg",
		Short:   "manage namespace configurations",
	}
}

// NewCmdNetwork creates the "network" command
func NewCmdNetwork() *cobra.Command {
	return &cobra.Command{
		GroupID: GroupIDSubsystems,
		Use:     "network",
		Short:   "manage backend networks",
		Aliases: []string{"net"},
		Long: `A backend network provides ip addresses to svc objects via ip.cni resources. These addresses are automatically allocated, accessible from all cluster nodes, and resolved by the cluster dns.

A network is a network#<name> section of the cluster configuration, or a
network object of the system namespace, system/network/<name>, its keywords
in the DEFAULT section, which root alone writes. A network object is named
by the resources of the namespaces its share keyword names, and replaces a
section of the same name. om cluster config migrate --networks makes
network objects of the sections.`,
	}
}

// NewCmdNetworkIP creates the "ip" subcommand for network
func NewCmdNetworkIP() *cobra.Command {
	return &cobra.Command{
		GroupID: GroupIDSubsystems,
		Use:     "ip",
		Short:   "manage ip on backend networks",
	}
}

// NewCmdPool creates the "pool" command
func NewCmdPool() *cobra.Command {
	return &cobra.Command{
		GroupID: GroupIDSubsystems,
		Use:     "pool",
		Short:   "manage storage pools",
		Long: `A pool is a vol provider. Pools abstract the hardware and software specificities of the cluster infrastructure.

A pool is a pool#<name> section of the cluster configuration, or a pool
object of the system namespace, system/pool/<name>, its keywords in the
DEFAULT section, which root alone writes. A pool object replaces a section
of the same name, and a volume names it by its name or by its path. om
cluster config migrate --pools makes pool objects of the sections, with
share = *.

A rados pool resting on a ceph array may also be an object of another
namespace, <namespace>/pool/<name>, which its administrator writes. A
volume of a namespace takes a pool of its namespace first, then a pool
of the system namespace whose share admits it, or a pool section. The
filesystems of a pool of a namespace are mounted nosuid and nodev.`,
	}
}

// NewCmdPoolVolume creates the "volume" subcommand for pool
func NewCmdPoolVolume() *cobra.Command {
	return &cobra.Command{
		GroupID: GroupIDSubsystems,
		Use:     "volume",
		Short:   "manage storage pool volumes",
		Aliases: []string{"vol"},
	}
}

// NewCmdNodeCapabilities creates the "capabilities" subcommand for node
func NewCmdNodeCapabilities() *cobra.Command {
	return &cobra.Command{
		GroupID: GroupIDSubsystems,
		Use:     "capabilities",
		Short:   "scan and list what the node is capable of",
		Aliases: []string{"capa", "caps", "cap"},
	}
}

// NewCmdNodeCollector creates the "collector" subcommand for node
func NewCmdNodeCollector() *cobra.Command {
	return &cobra.Command{
		GroupID: GroupIDSubsystems,
		Use:     "collector",
		Short:   "node collector data management commands",
	}
}

// NewCmdNodeCollectorTag creates the "tag" subcommand for node collector
func NewCmdNodeCollectorTag() *cobra.Command {
	return &cobra.Command{
		GroupID: GroupIDSubsystems,
		Use:     "tag",
		Short:   "collector tags management commands",
	}
}

// NewCmdNodeCompliance creates the "compliance" subcommand for node
func NewCmdNodeCompliance() *cobra.Command {
	return &cobra.Command{
		GroupID: GroupIDSubsystems,
		Use:     "compliance",
		Short:   "node configuration manager commands",
	}
}

// NewCmdNodeSCSI creates the "scsi" subcommand for node
func NewCmdNodeSCSI() *cobra.Command {
	return &cobra.Command{
		GroupID: GroupIDSubsystems,
		Use:     "scsi",
		Short:   "scsi commands",
	}
}

// NewCmdNodeRelay creates the "relay" subcommand for node
func NewCmdNodeRelay() *cobra.Command {
	return &cobra.Command{
		GroupID: GroupIDSubsystems,
		Use:     "relay",
		Short:   "relay commands",
	}
}

// NewCmdNodeSSH creates the "ssh" subcommand for node
func NewCmdNodeSSH() *cobra.Command {
	return &cobra.Command{
		GroupID: GroupIDSubsystems,
		Use:     "ssh",
		Short:   "ssh commands",
	}
}

func NewCmdArrayList() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "list",
		Short:   "list the cluster-managed storage arrays",
		Aliases: []string{"ls"},
		GroupID: GroupIDQuery,
	}
	return cmd
}

// NewCmdStore returns the parent of the store commands.
func NewCmdStore() *cobra.Command {
	return &cobra.Command{
		GroupID: GroupIDObjectKinds,
		Use:     "store",
		Short:   "manage the backup stores",
		Long: `A store keeps the backups the sync.store resources of the objects write
into it, as runs: one sync update of an object, all of its heads and its
configuration, under one snapshot id.

A store is an object of the store kind, <namespace>/store/<name>: the ones
of a namespace are its administrator's, reached over the network, and the
ones of the system namespace the cluster administrator's, offered to the
namespaces their share keyword names. The keys reaching a store are
encrypted as the keys of a sec.

-s selects the stores: a name alone is a store of the system namespace, as a
keyword reads it, <namespace>//<name> one of another namespace, the kind
implied, and a path any.`,
		Example: ForProgram(`  om store -s tar1 ls
  om store -s test//tar1 ls
  om store -s '*//tar1' ls`),
	}
}

// NewCmdStoreList returns the store list command.
func NewCmdStoreList() *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Short:   "list the store objects",
		Aliases: []string{"ls"},
		GroupID: GroupIDQuery,
	}
}

// NewCmdStoreSnapshot returns the parent of the store snapshot commands.
func NewCmdStoreSnapshot() *cobra.Command {
	return &cobra.Command{
		Use:     "snapshot",
		Aliases: []string{"snap"},
		Short:   "list the snapshots the stores hold",
		GroupID: GroupIDQuery,
	}
}

// NewCmdStoreSnapshotRm returns the store snapshot rm command.
func NewCmdStoreSnapshotRm() *cobra.Command {
	return &cobra.Command{
		Use:   "rm",
		Short: "remove a snapshot from a store",
		Long: `Remove a snapshot from a store: the run of an object a sync update wrote,
named by its id or a prefix of it.

A run marked protected, by a sync update with --protect, is never removed by
the retention: this command is how it goes.

The store is the one -s selects, by its name in the system namespace, by
<namespace>//<name> in another, or by its path.`,
		Example: ForProgram(`  # remove a run kept before an upgrade
  om store snapshot rm -s tar1 --snapshot 7c0e41d2
  om system/store/tar1 snapshot rm --snapshot 7c0e41d2`),
	}
}

// NewCmdStoreSnapshotList returns the store snapshot list command.
func NewCmdStoreSnapshotList() *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Short:   "list the snapshots the stores hold, of every object",
		Aliases: []string{"ls"},
		Long: `List the snapshots the stores hold, of every object, oldest first, read
from the stores rather than from the objects: on a cluster where an object
does not exist yet, its snapshots are listed too.`,
	}
}

// NewCmdSwitch returns the parent of the SAN switch commands.
func NewCmdSwitch() *cobra.Command {
	return &cobra.Command{
		GroupID: GroupIDSubsystems,
		Use:     "switch",
		Short:   "manage the SAN switches",
		Long: `A switch is a SAN switch the nodes inventory for the collector, which
indexes its ports, zones and aliases.

A switch is a switch#<name> section of the node or cluster configuration,
or a switch object of the system namespace, system/switch/<name>, its
keywords in the DEFAULT section, which root alone writes, and the keys its
password and key keywords name from . key <key> held in the object,
encrypted as the ones of a sec. A switch object replaces a section of the
same name. om cluster config migrate --switches and om node config migrate
--switches make switch objects of the sections.

The switch to act on is the one -s selects, or the path form names, as
"om system/switch/sansw1 push".`,
	}
}

// NewCmdSwitchList returns the command listing the SAN switches.
func NewCmdSwitchList() *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Short:   "list the SAN switches",
		Aliases: []string{"ls"},
		GroupID: GroupIDQuery,
	}
}
