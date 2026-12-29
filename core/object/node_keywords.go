package object

import (
	"errors"
	"fmt"
	"math"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/collector"
	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/core/kwoption"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/daemon/daemonenv"
	"github.com/opensvc/om3/v3/util/converters"
	"github.com/opensvc/om3/v3/util/dnsname"
	"github.com/opensvc/om3/v3/util/key"
	"github.com/opensvc/om3/v3/util/sizeconv"
)

const (
	DefaultNodeMaxParallel = 10

	// MinNodeMaxParallel is the least number of CRM actions the daemon lets
	// run in parallel, whatever node.max_parallel says: a lower one is too
	// dangerous to honor.
	MinNodeMaxParallel = 2

	// MaxNodeMaxParallel is the most CRM actions the daemon runs in
	// parallel: the runner counts them on 32 bits, and a larger value would
	// wrap, to 0 for 4294967296, the runner then starting no action.
	MaxNodeMaxParallel = math.MaxInt32
)

var (
	kwNodeID = keywords.Keyword{
		DefaultText: keywords.NewText(fs, "text/kw/node/id.default"),
		Option:      "id",
		Group:       nodeGroupIdentity.ID,
		Scopable:    false,
		Section:     "DEFAULT",
		Text:        keywords.NewText(fs, "text/kw/node/id"),
	}
	kwNodeOCI = keywords.Keyword{
		Candidates: []string{"podman", "docker"},
		Option:     "oci",
		Group:      nodeGroupContainers.ID,
		Section:    "node",
		Text:       keywords.NewText(fs, "text/kw/node/node.oci"),
	}
	kwNodeUUID = keywords.Keyword{
		Option:       "uuid",
		Group:        nodeGroupCredentials.ID,
		Section:      "node",
		Text:         keywords.NewText(fs, "text/kw/node/node.uuid"),
		RedactSecret: true,
	}
	kwNodePRKey = keywords.Keyword{
		DefaultText: keywords.NewText(fs, "text/kw/node/node.prkey.default"),
		Option:      "prkey",
		Group:       nodeGroupIdentity.ID,
		Section:     "node",
		Text:        keywords.NewText(fs, "text/kw/node/node.prkey"),
	}
	kwNodeConnectTo = keywords.Keyword{
		Example: "1.2.3.4",
		Option:  "connect_to",
		Group:   nodeGroupAsset.ID,
		Section: "node",
		Text:    keywords.NewText(fs, "text/kw/node/node.connect_to"),
	}
	kwNodeMemBytes = keywords.Keyword{
		Converter: converters.Size,
		Example:   "256mb",
		Option:    "mem_bytes",
		Group:     nodeGroupAsset.ID,
		Section:   "node",
		Text:      keywords.NewText(fs, "text/kw/node/node.mem_bytes"),
	}
	kwNodeMemBanks = keywords.Keyword{
		Converter: converters.Int,
		Example:   "4",
		Option:    "mem_banks",
		Group:     nodeGroupAsset.ID,
		Section:   "node",
		Text:      keywords.NewText(fs, "text/kw/node/node.mem_banks"),
	}
	kwNodeMemSlots = keywords.Keyword{
		Converter: converters.Int,
		Example:   "4",
		Option:    "mem_slots",
		Group:     nodeGroupAsset.ID,
		Section:   "node",
		Text:      keywords.NewText(fs, "text/kw/node/node.mem_slots"),
	}
	kwNodeOSVendor = keywords.Keyword{
		Example: "Digital",
		Option:  "os_vendor",
		Group:   nodeGroupAsset.ID,
		Section: "node",
		Text:    keywords.NewText(fs, "text/kw/node/node.os_vendor"),
	}
	kwNodeOSRelease = keywords.Keyword{
		Example: "5",
		Option:  "os_release",
		Group:   nodeGroupAsset.ID,
		Section: "node",
		Text:    keywords.NewText(fs, "text/kw/node/node.os_release"),
	}
	kwNodeOSKernel = keywords.Keyword{
		Example: "5.1234",
		Option:  "os_kernel",
		Group:   nodeGroupAsset.ID,
		Section: "node",
		Text:    keywords.NewText(fs, "text/kw/node/node.os_kernel"),
	}
	kwNodeOSArch = keywords.Keyword{
		Example: "5.1234",
		Option:  "os_arch",
		Group:   nodeGroupAsset.ID,
		Section: "node",
		Text:    keywords.NewText(fs, "text/kw/node/node.os_arch"),
	}
	kwNodeCPUFreq = keywords.Keyword{
		Example: "3.2 Ghz",
		Option:  "cpu_freq",
		Group:   nodeGroupAsset.ID,
		Section: "node",
		Text:    keywords.NewText(fs, "text/kw/node/node.cpu_freq"),
	}
	kwNodeCPUThreads = keywords.Keyword{
		Converter: converters.Int,
		Example:   "4",
		Option:    "cpu_threads",
		Group:     nodeGroupAsset.ID,
		Section:   "node",
		Text:      keywords.NewText(fs, "text/kw/node/node.cpu_threads"),
	}
	kwNodeCPUCores = keywords.Keyword{
		Converter: converters.Int,
		Example:   "2",
		Option:    "cpu_cores",
		Group:     nodeGroupAsset.ID,
		Section:   "node",
		Text:      keywords.NewText(fs, "text/kw/node/node.cpu_cores"),
	}
	kwNodeCPUDies = keywords.Keyword{
		Converter: converters.Int,
		Example:   "1",
		Option:    "cpu_dies",
		Group:     nodeGroupAsset.ID,
		Section:   "node",
		Text:      keywords.NewText(fs, "text/kw/node/node.cpu_dies"),
	}
	kwNodeCPUModel = keywords.Keyword{
		Example: "Alpha EV5",
		Option:  "cpu_model",
		Group:   nodeGroupAsset.ID,
		Section: "node",
		Text:    keywords.NewText(fs, "text/kw/node/node.cpu_model"),
	}
	kwNodeSerial = keywords.Keyword{
		Example: "abcdef0123456",
		Option:  "serial",
		Group:   nodeGroupAsset.ID,
		Section: "node",
		Text:    keywords.NewText(fs, "text/kw/node/node.serial"),
	}
	kwNodeBIOSVersion = keywords.Keyword{
		Example: "1.025",
		Option:  "bios_version",
		Group:   nodeGroupAsset.ID,
		Section: "node",
		Text:    keywords.NewText(fs, "text/kw/node/node.bios_version"),
	}
	kwNodeSPVersion = keywords.Keyword{
		Example: "1.026",
		Option:  "sp_version",
		Group:   nodeGroupAsset.ID,
		Section: "node",
		Text:    keywords.NewText(fs, "text/kw/node/node.sp_version"),
	}
	kwNodeEnclosure = keywords.Keyword{
		Example: "1",
		Option:  "enclosure",
		Group:   nodeGroupAsset.ID,
		Section: "node",
		Text:    keywords.NewText(fs, "text/kw/node/node.enclosure"),
	}
	kwNodeTZ = keywords.Keyword{
		Example: "+0200",
		Option:  "tz",
		Group:   nodeGroupAsset.ID,
		Section: "node",
		Text:    keywords.NewText(fs, "text/kw/node/node.tz"),
	}
	kwNodeManufacturer = keywords.Keyword{
		Example: "Digital",
		Option:  "manufacturer",
		Group:   nodeGroupAsset.ID,
		Section: "node",
		Text:    keywords.NewText(fs, "text/kw/node/node.manufacturer"),
	}
	kwNodeModel = keywords.Keyword{
		Example: "ds20e",
		Option:  "model",
		Group:   nodeGroupAsset.ID,
		Section: "node",
		Text:    keywords.NewText(fs, "text/kw/node/node.model"),
	}
	kwNodeArraySchedule = keywords.Keyword{
		Option:  "schedule",
		Group:   nodeGroupScheduling.ID,
		Section: "array",
		Text:    keywords.NewText(fs, "text/kw/node/array.schedule"),
	}
	kwNodeArrayXtremioName = keywords.Keyword{
		Example: "array1",
		Option:  "name",
		Group:   nodeGroupIdentity.ID,
		Section: "array",
		Text:    keywords.NewText(fs, "text/kw/node/array.xtremio.name"),
		Types:   []string{"xtremio"},
	}
	kwNodeStoreSchedule = keywords.Keyword{
		Option:  "schedule",
		Group:   nodeGroupScheduling.ID,
		Section: "store",
		Text:    keywords.NewText(fs, "text/kw/node/store.schedule"),
	}
	kwNodeStoreType = keywords.Keyword{
		Candidates: []string{"plakar", "tar"},
		Option:     "type",
		Group:      nodeGroupIdentity.ID,
		Required:   true,
		Section:    "store",
		Text:       keywords.NewText(fs, "text/kw/node/store.type"),
	}
	kwNodeStoreHostKey = keywords.Keyword{
		Example: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIBc1nVQ6Ck8M6zKQ1dHoRcgYzBH9Cf2rBG7aJ1LGq2xp",
		Option:  "host_key",
		Group:   nodeGroupEndpoint.ID,
		Section: "store",
		Text:    keywords.NewText(fs, "text/kw/node/store.tar.host_key"),
		Types:   []string{"tar"},
	}
	kwNodeStoreShared = keywords.Keyword{
		Converter: converters.Bool,
		Default:   "false",
		Option:    "shared",
		Group:     nodeGroupEndpoint.ID,
		Section:   "store",
		Text:      keywords.NewText(fs, "text/kw/node/store.tar.shared"),
		Types:     []string{"tar"},
	}
	kwNodeStoreSSHPrivateKey = keywords.Keyword{
		Example:      "from system/sec/backup key ssh_private_key",
		Option:       "ssh_private_key",
		Group:        nodeGroupCredentials.ID,
		RedactSecret: true,
		Section:      "store",
		Text:         keywords.NewText(fs, "text/kw/node/store.tar.ssh_private_key"),
		Types:        []string{"tar"},
	}
	kwNodeStoreURL = keywords.Keyword{
		Example:  "/srv/backups",
		Option:   "url",
		Group:    nodeGroupEndpoint.ID,
		Required: true,
		Section:  "store",
		Text:     keywords.NewText(fs, "text/kw/node/store.tar.url"),
		Types:    []string{"tar"},
	}
	kwNodeStorePlakarPassphrase = keywords.Keyword{
		Example:      "from system/sec/backup key passphrase",
		Option:       "passphrase",
		Group:        nodeGroupCredentials.ID,
		RedactSecret: true,
		Required:     true,
		Section:      "store",
		Text:         keywords.NewText(fs, "text/kw/node/store.plakar.passphrase"),
		Types:        []string{"plakar"},
	}
	kwNodeStorePlakarSSHPrivateKey = keywords.Keyword{
		Example:      "from system/sec/backup key ssh_private_key",
		Option:       "ssh_private_key",
		Group:        nodeGroupCredentials.ID,
		RedactSecret: true,
		Section:      "store",
		Text:         keywords.NewText(fs, "text/kw/node/store.plakar.ssh_private_key"),
		Types:        []string{"plakar"},
	}
	kwNodeStorePlakarHostKey = keywords.Keyword{
		Example: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIBc1nVQ6Ck8M6zKQ1dHoRcgYzBH9Cf2rBG7aJ1LGq2xp",
		Option:  "host_key",
		Group:   nodeGroupEndpoint.ID,
		Section: "store",
		Text:    keywords.NewText(fs, "text/kw/node/store.plakar.host_key"),
		Types:   []string{"plakar"},
	}
	kwNodeStorePlakarAccessKey = keywords.Keyword{
		Example:      "from system/sec/backup key access_key",
		Option:       "access_key",
		Group:        nodeGroupCredentials.ID,
		RedactSecret: true,
		Section:      "store",
		Text:         keywords.NewText(fs, "text/kw/node/store.plakar.access_key"),
		Types:        []string{"plakar"},
	}
	kwNodeStorePlakarSecretKey = keywords.Keyword{
		Example:      "from system/sec/backup key secret_key",
		Option:       "secret_key",
		Group:        nodeGroupCredentials.ID,
		RedactSecret: true,
		Section:      "store",
		Text:         keywords.NewText(fs, "text/kw/node/store.plakar.secret_key"),
		Types:        []string{"plakar"},
	}
	kwNodeStorePlakarRegion = keywords.Keyword{
		Example: "eu-west-3",
		Option:  "region",
		Group:   nodeGroupEndpoint.ID,
		Section: "store",
		Text:    keywords.NewText(fs, "text/kw/node/store.plakar.region"),
		Types:   []string{"plakar"},
	}
	kwNodeStorePlakarDisableTLS = keywords.Keyword{
		Converter: converters.Bool,
		Default:   "false",
		Option:    "disable_tls",
		Group:     nodeGroupEndpoint.ID,
		Section:   "store",
		Text:      keywords.NewText(fs, "text/kw/node/store.plakar.disable_tls"),
		Types:     []string{"plakar"},
	}
	kwNodeStorePlakarToken = keywords.Keyword{
		Example:      "from system/sec/backup key token",
		Option:       "token",
		Group:        nodeGroupCredentials.ID,
		RedactSecret: true,
		Section:      "store",
		Text:         keywords.NewText(fs, "text/kw/node/store.plakar.token"),
		Types:        []string{"plakar"},
	}
	kwNodeStorePlakarCA = keywords.Keyword{
		Example: "from system/cfg/backup key ca",
		Option:  "ca",
		Group:   nodeGroupEndpoint.ID,
		Section: "store",
		Text:    keywords.NewText(fs, "text/kw/node/store.plakar.ca"),
		Types:   []string{"plakar"},
	}
	kwNodeStorePlakarURL = keywords.Keyword{
		Example:  "/srv/plakar",
		Option:   "url",
		Group:    nodeGroupEndpoint.ID,
		Required: true,
		Section:  "store",
		Text:     keywords.NewText(fs, "text/kw/node/store.plakar.url"),
		Types:    []string{"plakar"},
	}
	kwNodeStoreKeep = keywords.Keyword{
		Example: "24h 7d 4w 6m",
		Option:  "keep",
		Group:   nodeGroupRetention.ID,
		Section: "store",
		Text:    keywords.NewText(fs, "text/kw/node/store.keep"),
	}
	kwNodeUXGroupGrant = keywords.Keyword{
		Converter: converters.ListLowercase,
		Example:   "operator:ns1 guest:ns2",
		Option:    "grant",
		Group:     nodeGroupAuthentication.ID,
		Scopable:  true,
		Section:   "uxgroup",
		Text:      keywords.NewText(fs, "text/kw/node/uxgroup.grant"),
	}
	kwNodeSwitchSchedule = keywords.Keyword{
		Option:  "schedule",
		Group:   nodeGroupScheduling.ID,
		Section: "switch",
		Text:    keywords.NewText(fs, "text/kw/node/switch.schedule"),
	}
	// nodePrivateKeywords are the keywords of the node configuration only:
	// what the agent writes for the node, as its id, its collector uuid and
	// its prkey, and what describes the node itself, as the asset values
	// overriding the ones discovered. The cluster configuration does not
	// take them, and its validation says so.
	//
	// A keyword the nodes read in the cluster configuration, as a default
	// their own configuration overrides, is a nodeCommonKeywords one.
	nodePrivateKeywords = []*keywords.Keyword{
		&kwNodeID,
		&kwNodeUUID,
		&kwNodePRKey,
		&kwNodeConnectTo,
		&kwNodeMemBytes,
		&kwNodeMemBanks,
		&kwNodeMemSlots,
		&kwNodeOSVendor,
		&kwNodeOSRelease,
		&kwNodeOSKernel,
		&kwNodeOSArch,
		&kwNodeCPUFreq,
		&kwNodeCPUCores,
		&kwNodeCPUThreads,
		&kwNodeCPUDies,
		&kwNodeCPUModel,
		&kwNodeSerial,
		&kwNodeBIOSVersion,
		&kwNodeSPVersion,
		&kwNodeEnclosure,
		&kwNodeTZ,
		&kwNodeManufacturer,
		&kwNodeModel,
	}

	// kwNodeComment has no Section, so it is accepted in any section of the
	// node and cluster configurations, like the core objects counterpart.
	kwNodeComment = keywords.Keyword{
		Option: "comment",
		Group:  nodeGroupIdentity.ID,
		Text:   keywords.NewText(fs, "text/kw/core/comment"),
	}

	kwNodeImagePrefetch = keywords.Keyword{
		Converter: converters.Bool,
		Default:   "true",
		Option:    "image_prefetch",
		Group:     nodeGroupContainers.ID,
		Section:   "node",
		Since:     "v3.0.0-rc73",
		Text:      keywords.NewText(fs, "text/kw/node/node.image_prefetch"),
	}
	kwNodeSecureFetch = keywords.Keyword{
		Converter: converters.Bool,
		Default:   "true",
		Option:    "secure_fetch",
		Group:     nodeGroupFetch.ID,
		Section:   "node",
		Text:      keywords.NewText(fs, "text/kw/node/node.secure_fetch"),
	}
	kwNodeMinAvailMem = keywords.Keyword{
		Aliases:   []string{"min_avail_mem_pct"},
		Converter: converters.Share,
		Default:   "2%",
		Example:   "2Gi",
		Option:    "min_avail_mem",
		Group:     nodeGroupLimits.ID,
		Section:   "node",
		Validate:  validShare,
		Text:      keywords.NewText(fs, "text/kw/node/node.min_avail_mem"),
	}
	kwNodeMinAvailSwap = keywords.Keyword{
		Aliases:   []string{"min_avail_swap_pct"},
		Converter: converters.Share,
		Default:   "10%",
		Example:   "4Gi",
		Option:    "min_avail_swap",
		Group:     nodeGroupLimits.ID,
		Section:   "node",
		Validate:  validShare,
		Text:      keywords.NewText(fs, "text/kw/node/node.min_avail_swap"),
	}
	kwNodeEnv = keywords.Keyword{
		Default: "TST",
		Option:  "env",
		Group:   nodeGroupEnv.ID,
		Section: "node",
		Text:    keywords.NewText(fs, "text/kw/node/node.env"),
	}
	kwNodeAllowEnvs = keywords.Keyword{
		Converter: converters.List,
		Example:   "PRD PPRD",
		Option:    "allow_envs",
		Group:     nodeGroupEnv.ID,
		Section:   "node",
		Text:      keywords.NewText(fs, "text/kw/node/node.allow_envs"),
	}
	kwNodeAIAgentURL = keywords.Keyword{
		Example:  "https://ai.example.com:8090",
		Option:   "agent_url",
		Group:    nodeGroupEndpoint.ID,
		Section:  "ai",
		Since:    "v3.0.0-rc56",
		Text:     keywords.NewText(fs, "text/kw/node/ai.agent_url"),
		Validate: validAIAgentURL,
	}
	kwNodeConsolePort = keywords.Keyword{
		Converter: converters.Int,
		Option:    "port",
		Group:     nodeGroupListener.ID,
		Section:   "console",
		Default:   "1216",
		Text:      keywords.NewText(fs, "text/kw/node/console.port"),
	}
	kwNodeSourceRules = keywords.Keyword{
		Example:  "allow url https://cloud-images.ubuntu.com/* allow url https://images.example.com/*",
		Option:   "source_rules",
		Group:    nodeGroupFetch.ID,
		Section:  "node",
		Text:     keywords.NewText(fs, "text/kw/node/node.source_rules"),
		Validate: validSourceRules,
	}
	kwNodeEndpointRules = keywords.Keyword{
		Example:  "deny address 10.0.5.10 allow address 10.0.5.0/24 for fetch",
		Option:   "endpoint_rules",
		Group:    nodeGroupFetch.ID,
		Section:  "node",
		Text:     keywords.NewText(fs, "text/kw/node/node.endpoint_rules"),
		Validate: validEndpointRules,
	}
	kwNodeConsoleURL = keywords.Keyword{
		Option:  "url",
		Group:   nodeGroupListener.ID,
		Section: "console",
		Example: "wss://access.example.com/opensvc-console/",
		Text:    keywords.NewText(fs, "text/kw/node/console.url"),
	}
	kwNodeMaxParallel = keywords.Keyword{
		Converter: converters.Int,
		Default:   fmt.Sprintf("%d", DefaultNodeMaxParallel),
		Option:    "max_parallel",
		Group:     nodeGroupLimits.ID,
		Section:   "node",
		Text:      keywords.NewText(fs, "text/kw/node/node.max_parallel"),
		Validate:  validMaxParallel,
	}
	kwNodeMaxKeySize = keywords.Keyword{
		Converter: converters.Size,
		Default:   "1mb",
		Option:    "max_key_size",
		Group:     nodeGroupLimits.ID,
		Section:   "node",
		Text:      keywords.NewText(fs, "text/kw/node/node.max_key_size"),
	}
	kwNodeMaxInstallSize = keywords.Keyword{
		Converter: converters.Size,
		Default:   "64mb",
		Option:    "max_install_size",
		Group:     nodeGroupLimits.ID,
		Section:   "node",
		Text:      keywords.NewText(fs, "text/kw/node/node.max_install_size"),
	}
	kwNodeAllowedNetworks = keywords.Keyword{
		Converter: converters.List,
		Default:   "10.0.0.0/8 172.16.0.0/24 192.168.0.0/16",
		Option:    "allowed_networks",
		Group:     nodeGroupAddressing.ID,
		Section:   "node",
		Text:      keywords.NewText(fs, "text/kw/node/node.allowed_networks"),
	}
	kwNodeLocCountry = keywords.Keyword{
		Example: "fr",
		Option:  "loc_country",
		Group:   nodeGroupLocation.ID,
		Section: "node",
		Text:    keywords.NewText(fs, "text/kw/node/node.loc_country"),
	}
	kwNodeLocCity = keywords.Keyword{
		Example: "Paris",
		Option:  "loc_city",
		Group:   nodeGroupLocation.ID,
		Section: "node",
		Text:    keywords.NewText(fs, "text/kw/node/node.loc_city"),
	}
	kwNodeLocZIP = keywords.Keyword{
		Example: "75017",
		Option:  "loc_zip",
		Group:   nodeGroupLocation.ID,
		Section: "node",
		Text:    keywords.NewText(fs, "text/kw/node/node.loc_zip"),
	}
	kwNodeLocAddr = keywords.Keyword{
		Example: "7 rue blanche",
		Option:  "loc_addr",
		Group:   nodeGroupLocation.ID,
		Section: "node",
		Text:    keywords.NewText(fs, "text/kw/node/node.loc_addr"),
	}
	kwNodeLocBuilding = keywords.Keyword{
		Example: "Crystal",
		Option:  "loc_building",
		Group:   nodeGroupLocation.ID,
		Section: "node",
		Text:    keywords.NewText(fs, "text/kw/node/node.loc_building"),
	}
	kwNodeLocFloor = keywords.Keyword{
		Example: "21",
		Option:  "loc_floor",
		Group:   nodeGroupLocation.ID,
		Section: "node",
		Text:    keywords.NewText(fs, "text/kw/node/node.loc_floor"),
	}
	kwNodeLocRoom = keywords.Keyword{
		Example: "102",
		Option:  "loc_room",
		Group:   nodeGroupLocation.ID,
		Section: "node",
		Text:    keywords.NewText(fs, "text/kw/node/node.loc_room"),
	}
	kwNodeLocRack = keywords.Keyword{
		Example: "R42",
		Option:  "loc_rack",
		Group:   nodeGroupLocation.ID,
		Section: "node",
		Text:    keywords.NewText(fs, "text/kw/node/node.loc_rack"),
	}
	kwNodeSecZone = keywords.Keyword{
		Example: "dmz1",
		Option:  "sec_zone",
		Group:   nodeGroupLocation.ID,
		Section: "node",
		Text:    keywords.NewText(fs, "text/kw/node/node.sec_zone"),
	}
	kwNodeTeamInteg = keywords.Keyword{
		Example: "TINT",
		Option:  "team_integ",
		Group:   nodeGroupLocation.ID,
		Section: "node",
		Text:    keywords.NewText(fs, "text/kw/node/node.team_integ"),
	}
	kwNodeTeamSupport = keywords.Keyword{
		Example: "TSUP",
		Option:  "team_support",
		Group:   nodeGroupLocation.ID,
		Section: "node",
		Text:    keywords.NewText(fs, "text/kw/node/node.team_support"),
	}
	kwNodeAssetEnv = keywords.Keyword{
		Example: "Production",
		Option:  "asset_env",
		Group:   nodeGroupLocation.ID,
		Section: "node",
		Text:    keywords.NewText(fs, "text/kw/node/node.asset_env"),
	}
	kwNodeDBOpensvc = keywords.Keyword{
		Deprecated: "v3.0.0-rc58",
		ReplacedBy: "collector.url",
		Example:    "https://collector.opensvc.com",
		Option:     "dbopensvc",
		Group:      nodeGroupEndpoint.ID,
		Section:    "node",
		Text:       keywords.NewText(fs, "text/kw/node/node.dbopensvc"),
	}
	kwNodeCollector = keywords.Keyword{
		Deprecated: "v3.0.0-rc44",
		ReplacedBy: "collector.url",
		Example:    "https://collector.opensvc.com",
		Option:     "collector",
		Group:      nodeGroupEndpoint.ID,
		Section:    "node",
		Text:       keywords.NewText(fs, "text/kw/node/node.collector"),
	}
	kwNodeCollectorServer = keywords.Keyword{
		Deprecated:  "v3.0.0-rc44",
		ReplacedBy:  "collector.server",
		Example:     "https://collector.opensvc.com/server",
		Option:      "collector_server",
		Group:       nodeGroupEndpoint.ID,
		Section:     "node",
		Text:        keywords.NewText(fs, "text/kw/node/node.collector_server"),
		DefaultText: keywords.NewText(fs, "text/kw/node/node.collector_server.default"),
	}
	kwNodeCollectorFeeder = keywords.Keyword{
		Deprecated:  "v3.0.0-rc44",
		ReplacedBy:  "collector.feeder",
		Example:     "https://collector.opensvc.com/feeder",
		Option:      "collector_feeder",
		Group:       nodeGroupEndpoint.ID,
		Section:     "node",
		Text:        keywords.NewText(fs, "text/kw/node/node.collector_feeder"),
		DefaultText: keywords.NewText(fs, "text/kw/node/node.collector_feeder.default"),
	}
	kwNodeCollectorPingInterval = keywords.Keyword{
		Deprecated: "v3.0.0-rc44",
		ReplacedBy: "collector.ping_interval",
		Example:    "120s",
		Option:     "collector_ping_interval",
		Group:      nodeGroupTiming.ID,
		Aliases:    []string{"db_min_ping_interval"},
		Section:    "node",
		Converter:  converters.Duration,
		Default:    "60s",
		Text:       keywords.NewText(fs, "text/kw/node/node.collector_ping_interval"),
	}
	kwNodeCollectorStatusDelay = keywords.Keyword{
		Deprecated: "v3.0.0-rc44",
		ReplacedBy: "collector.status_delay",
		Example:    "30s",
		Option:     "collector_status_delay",
		Group:      nodeGroupTiming.ID,
		Aliases:    []string{"db_min_update_interval"},
		Section:    "node",
		Converter:  converters.Duration,
		Default:    "10s",
		Text:       keywords.NewText(fs, "text/kw/node/node.collector_status_delay"),
	}
	kwNodeCollectorTimeout = keywords.Keyword{
		Deprecated: "v3.0.0-rc44",
		ReplacedBy: "collector.timeout",
		Option:     "collector_timeout",
		Group:      nodeGroupTimeouts.ID,
		Section:    "node",
		Converter:  converters.Duration,
		Default:    "10s",
		Text:       keywords.NewText(fs, "text/kw/node/node.collector_timeout"),
	}
	kwCollectorURL = keywords.Keyword{
		Example: "https://collector.opensvc.com",
		Option:  "url",
		Group:   nodeGroupEndpoint.ID,
		Section: "collector",
		Since:   "v3.0.0-rc44",
		Text:    keywords.NewText(fs, "text/kw/node/collector.url"),
	}
	kwCollectorServer = keywords.Keyword{
		Example:     "https://collector.opensvc.com/server",
		Option:      "server",
		Group:       nodeGroupEndpoint.ID,
		Section:     "collector",
		Since:       "v3.0.0-rc44",
		Text:        keywords.NewText(fs, "text/kw/node/collector.server"),
		DefaultText: keywords.NewText(fs, "text/kw/node/collector.server.default"),
	}
	kwCollectorFeeder = keywords.Keyword{
		Example:     "https://collector.opensvc.com/feeder",
		Option:      "feeder",
		Group:       nodeGroupEndpoint.ID,
		Section:     "collector",
		Since:       "v3.0.0-rc44",
		Text:        keywords.NewText(fs, "text/kw/node/collector.feeder"),
		DefaultText: keywords.NewText(fs, "text/kw/node/collector.feeder.default"),
	}
	kwCollectorPingInterval = keywords.Keyword{
		Example:   "120s",
		Option:    "ping_interval",
		Group:     nodeGroupTiming.ID,
		Section:   "collector",
		Since:     "v3.0.0-rc44",
		Converter: converters.Duration,
		Default:   "60s",
		Text:      keywords.NewText(fs, "text/kw/node/collector.ping_interval"),
	}
	kwCollectorSpeakerGracePeriod = keywords.Keyword{
		Example:   "1m",
		Option:    "speaker_grace_period",
		Group:     nodeGroupTiming.ID,
		Section:   "collector",
		Since:     "v3.0.0-rc61",
		Converter: converters.Duration,
		Default:   "30s",
		Text:      keywords.NewText(fs, "text/kw/node/collector.speaker_grace_period"),
		Validate:  validSpeakerGracePeriod,
	}
	kwCollectorStatusDelay = keywords.Keyword{
		Example:   "30s",
		Option:    "status_delay",
		Group:     nodeGroupTiming.ID,
		Section:   "collector",
		Since:     "v3.0.0-rc44",
		Converter: converters.Duration,
		Default:   "10s",
		Text:      keywords.NewText(fs, "text/kw/node/collector.status_delay"),
	}
	kwCollectorTimeout = keywords.Keyword{
		Example:   "10s",
		Option:    "timeout",
		Group:     nodeGroupTimeouts.ID,
		Section:   "collector",
		Since:     "v3.0.0-rc44",
		Converter: converters.Duration,
		Default:   "10s",
		Text:      keywords.NewText(fs, "text/kw/node/collector.timeout"),
	}
	kwCollectorActionBatch = keywords.Keyword{
		Example:   "200",
		Option:    "action_batch",
		Group:     nodeGroupLimits.ID,
		Section:   "collector",
		Since:     "v3.0.0-rc44",
		Converter: converters.Int,
		Default:   "100",
		Text:      keywords.NewText(fs, "text/kw/node/collector.action_batch"),
	}
	kwCollectorActionLogTimeout = keywords.Keyword{
		Example:   "30s",
		Option:    "action_log_timeout",
		Group:     nodeGroupTimeouts.ID,
		Section:   "collector",
		Since:     "v3.0.0-rc44",
		Converter: converters.Duration,
		Default:   "10s",
		Text:      keywords.NewText(fs, "text/kw/node/collector.action_log_timeout"),
	}
	kwCollectorActions = keywords.Keyword{
		Option:    "actions",
		Group:     nodeGroupAuthentication.ID,
		Section:   "collector",
		Since:     "v3.0.1",
		Converter: converters.Bool,
		Default:   "false",
		Text:      keywords.NewText(fs, "text/kw/node/collector.actions"),
	}
	kwNodeDBInsecure = keywords.Keyword{
		Converter: converters.Bool,
		Option:    "dbinsecure",
		Group:     nodeGroupEndpoint.ID,
		Section:   "node",
		Text:      keywords.NewText(fs, "text/kw/node/node.dbinsecure"),
	}
	kwNodeDBCompliance = keywords.Keyword{
		Deprecated: "v3.0.0-rc58",
		Example:    "https://collector.opensvc.com",
		Option:     "dbcompliance",
		Group:      nodeGroupEndpoint.ID,
		Section:    "node",
		Text:       keywords.NewText(fs, "text/kw/node/node.dbcompliance"),
	}
	kwNodeDBLog = keywords.Keyword{
		Converter: converters.Bool,
		Default:   "true",
		Option:    "dblog",
		Group:     nodeGroupFeed.ID,
		Section:   "node",
		Text:      keywords.NewText(fs, "text/kw/node/node.dblog"),
	}
	kwNodeBranch = keywords.Keyword{
		Example: "uat",
		Option:  "branch",
		Group:   nodeGroupRepositories.ID,
		Section: "node",
		Text:    keywords.NewText(fs, "text/kw/node/node.branch"),
	}
	kwNodeRepo = keywords.Keyword{
		Example: "http://opensvc.repo.corp",
		Option:  "repo",
		Group:   nodeGroupRepositories.ID,
		Section: "node",
		Text:    keywords.NewText(fs, "text/kw/node/node.repo"),
	}
	kwNodeRepoPkg = keywords.Keyword{
		Example: "https://packages.opensvc.com",
		Option:  "repopkg",
		Group:   nodeGroupRepositories.ID,
		Section: "node",
		Text:    keywords.NewText(fs, "text/kw/node/node.repopkg"),
	}
	kwNodeRepoComp = keywords.Keyword{
		Example: "http://compliance.repo.corp",
		Option:  "repocomp",
		Group:   nodeGroupRepositories.ID,
		Section: "node",
		Text:    keywords.NewText(fs, "text/kw/node/node.repocomp"),
	}
	kwNodeRUser = keywords.Keyword{
		Default: "root",
		Example: "root opensvc@node1",
		Option:  "ruser",
		Group:   nodeGroupRemote.ID,
		Section: "node",
		Text:    keywords.NewText(fs, "text/kw/node/node.ruser"),
	}
	kwNodeMaintenanceGracePeriod = keywords.Keyword{
		Default:   "60",
		Converter: converters.Duration,
		Option:    "maintenance_grace_period",
		Group:     nodeGroupTiming.ID,
		Section:   "node",
		Text:      keywords.NewText(fs, "text/kw/node/node.maintenance_grace_period"),
	}
	kwNodeLoadPoolInterval = keywords.Keyword{
		Converter: converters.Duration,
		Default:   "60s",
		Example:   "5m",
		Option:    "load_pool_interval",
		Group:     nodeGroupTiming.ID,
		Section:   "node",
		Since:     "v3.0.0-rc61",
		Text:      keywords.NewText(fs, "text/kw/node/node.load_pool_interval"),
		Validate:  validLoadPoolInterval,
	}
	kwNodeRejoinGracePeriod = keywords.Keyword{
		Converter: converters.Duration,
		Default:   "90s",
		Option:    "rejoin_grace_period",
		Group:     nodeGroupTiming.ID,
		Section:   "node",
		Text:      keywords.NewText(fs, "text/kw/node/node.rejoin_grace_period"),
	}
	kwNodeReadyPeriod = keywords.Keyword{
		Converter: converters.Duration,
		Default:   "5s",
		Option:    "ready_period",
		Group:     nodeGroupTiming.ID,
		Section:   "node",
		Text:      keywords.NewText(fs, "text/kw/node/node.ready_period"),
	}
	kwNodeSysreportSchedule = keywords.Keyword{
		Default: "~00:00-06:00",
		Option:  "schedule",
		Group:   nodeGroupScheduling.ID,
		Section: "sysreport",
		Text:    keywords.NewText(fs, "text/kw/node/sysreport.schedule"),
	}
	kwNodeComplianceSchedule = keywords.Keyword{
		Default: "02:00-06:00",
		Option:  "schedule",
		Group:   nodeGroupScheduling.ID,
		Section: "compliance",
		Text:    keywords.NewText(fs, "text/kw/node/compliance.schedule"),
	}
	kwNodeComplianceAutoUpdate = keywords.Keyword{
		Converter: converters.Bool,
		Default:   "false",
		Option:    "auto_update",
		Group:     nodeGroupScheduling.ID,
		Section:   "compliance",
		Text:      keywords.NewText(fs, "text/kw/node/compliance.auto_update"),
	}
	kwNodeChecksSchedule = keywords.Keyword{
		Default: "~00:00-06:00",
		Option:  "schedule",
		Group:   nodeGroupScheduling.ID,
		Section: "checks",
		Text:    keywords.NewText(fs, "text/kw/node/checks.schedule"),
	}
	kwNodePackagesSchedule = keywords.Keyword{
		Default: "~00:00-06:00",
		Option:  "schedule",
		Group:   nodeGroupScheduling.ID,
		Section: "packages",
		Text:    keywords.NewText(fs, "text/kw/node/packages.schedule"),
	}
	kwNodeStatsSchedule = keywords.Keyword{
		Default: "~00:00-06:00",
		Option:  "schedule",
		Group:   nodeGroupScheduling.ID,
		Section: "stats",
		Text:    keywords.NewText(fs, "text/kw/node/stats.schedule"),
	}
	kwNodeStatsDisable = keywords.Keyword{
		Converter: converters.List,
		Example:   "blockdev mem_u",
		Option:    "disable",
		Group:     nodeGroupFeed.ID,
		Section:   "stats",
		Text:      keywords.NewText(fs, "text/kw/node/stats.disable"),
	}
	kwNodeAssetSchedule = keywords.Keyword{
		Default: "~00:00-06:00",
		Option:  "schedule",
		Group:   nodeGroupScheduling.ID,
		Section: "asset",
		Text:    keywords.NewText(fs, "text/kw/node/asset.schedule"),
	}
	kwNodeDisksSchedule = keywords.Keyword{
		Default: "~00:00-06:00",
		Option:  "schedule",
		Group:   nodeGroupScheduling.ID,
		Section: "disks",
		Text:    keywords.NewText(fs, "text/kw/node/disks.schedule"),
	}
	kwNodeListenerCRL = keywords.Keyword{
		Default: rawconfig.Paths.CACRL,
		Example: "https://crl.opensvc.com",
		Option:  "crl",
		Group:   nodeGroupCertificates.ID,
		Section: "listener",
		Text:    keywords.NewText(fs, "text/kw/node/listener.crl"),
	}
	kwNodeListenerDNSSockUID = keywords.Keyword{
		Deprecated: "v3.0.0-rc76",
		Option:     "dns_sock_uid",
		Group:      nodeGroupDNS.ID,
		Section:    "listener",
		Text:       keywords.NewText(fs, "text/kw/node/listener.dns_sock_uid"),
	}
	kwNodeListenerDNSSockGID = keywords.Keyword{
		Deprecated: "v3.0.0-rc76",
		Option:     "dns_sock_gid",
		Group:      nodeGroupDNS.ID,
		Section:    "listener",
		Text:       keywords.NewText(fs, "text/kw/node/listener.dns_sock_gid"),
	}
	kwNodeListenerDNSAddr = keywords.Keyword{
		Default:  "127.0.0.1",
		Option:   "dns_addr",
		Group:    nodeGroupDNS.ID,
		Scopable: true,
		Section:  "listener",
		Validate: validDNSAddr,
		Text:     keywords.NewText(fs, "text/kw/node/listener.dns_addr"),
	}
	kwNodeListenerDNSPort = keywords.Keyword{
		Converter: converters.Int,
		Default:   "335",
		Option:    "dns_port",
		Group:     nodeGroupDNS.ID,
		Scopable:  true,
		Section:   "listener",
		Validate:  validDNSPort,
		Text:      keywords.NewText(fs, "text/kw/node/listener.dns_port"),
	}
	kwNodeListenerDNSNotifyPort = keywords.Keyword{
		Converter: converters.Int,
		Default:   "53",
		Option:    "dns_notify_port",
		Group:     nodeGroupDNS.ID,
		Scopable:  true,
		Section:   "listener",
		Validate:  validDNSPort,
		Text:      keywords.NewText(fs, "text/kw/node/listener.dns_notify_port"),
	}
	kwNodeListenerDNSUID = keywords.Keyword{
		Converter: converters.Int,
		Default:   "64953",
		Option:    "dns_uid",
		Group:     nodeGroupDNS.ID,
		Scopable:  true,
		Section:   "listener",
		Text:      keywords.NewText(fs, "text/kw/node/listener.dns_uid"),
		Validate:  validDNSUID,
	}
	kwNodeListenerUXOwnerGroup = keywords.Keyword{
		Default: "opensvc",
		Example: "osvc-users",
		Option:  "ux_owner_group",
		Group:   nodeGroupAuthentication.ID,
		Section: "listener",
		Text:    keywords.NewText(fs, "text/kw/node/listener.ux_owner_group"),
	}
	kwNodeListenerPublicMetrics = keywords.Keyword{
		Converter: converters.Bool,
		Default:   "false",
		Option:    "public_metrics",
		Group:     nodeGroupAuthentication.ID,
		Section:   "listener",
		Text:      keywords.NewText(fs, "text/kw/node/listener.public_metrics"),
	}
	kwNodeListenerUI = keywords.Keyword{
		Converter: converters.Bool,
		Default:   "false",
		Option:    "ui",
		Group:     nodeGroupAuthentication.ID,
		Scopable:  true,
		Section:   "listener",
		Since:     "v3.0.2",
		Text:      keywords.NewText(fs, "text/kw/node/listener.ui"),
	}
	kwNodeListenerVsockPort = keywords.Keyword{
		Converter: converters.Int,
		Example:   "1215",
		Option:    "vsock_port",
		Group:     nodeGroupListener.ID,
		Section:   "listener",
		Since:     "v3.0.0-rc56",
		Text:      keywords.NewText(fs, "text/kw/node/listener.vsock_port"),
	}
	kwNodeListenerAddr = keywords.Keyword{
		Aliases:  []string{"tls_addr"},
		Default:  "",
		Example:  "1.2.3.4",
		Option:   "addr",
		Group:    nodeGroupListener.ID,
		Scopable: true,
		Section:  "listener",
		Text:     keywords.NewText(fs, "text/kw/node/listener.addr"),
	}
	kwNodeListenerPort = keywords.Keyword{
		Aliases:   []string{"tls_port"},
		Converter: converters.Int,
		Default:   fmt.Sprintf("%d", daemonenv.HTTPPort),
		Option:    "port",
		Group:     nodeGroupListener.ID,
		Scopable:  true,
		Section:   "listener",
		Text:      keywords.NewText(fs, "text/kw/node/listener.port"),
	}
	kwNodeListenerOpenIDIssuer = keywords.Keyword{
		Aliases: []string{"openid_authority"},
		Example: "https://keycloak.opensvc.com/auth/realms/clusters",
		Option:  "openid_issuer",
		Group:   nodeGroupAuthentication.ID,
		Section: "listener",
		Text:    keywords.NewText(fs, "text/kw/node/listener.openid_issuer"),
	}
	kwNodeListenerOpenIDClientID = keywords.Keyword{
		Default: "om3",
		Option:  "openid_client_id",
		Group:   nodeGroupAuthentication.ID,
		Section: "listener",
		Text:    keywords.NewText(fs, "text/kw/node/listener.openid_client_id"),
	}
	kwNodeListenerTLSSecs = keywords.Keyword{
		Converter: converters.List,
		Example:   "system/sec/public",
		Option:    "tls_secs",
		Group:     nodeGroupCertificates.ID,
		Section:   "listener",
		Since:     "v3.0.0-rc44",
		Text:      keywords.NewText(fs, "text/kw/node/listener.tls_secs"),
	}
	kwNodeListenerACMEPort = keywords.Keyword{
		Converter: converters.Int,
		Example:   "80",
		Option:    "acme_port",
		Group:     nodeGroupCertificates.ID,
		Section:   "listener",
		Since:     "v3.0.0-rc44",
		Text:      keywords.NewText(fs, "text/kw/node/listener.acme_port"),
	}
	kwNodeListenerThrottleRate = keywords.Keyword{
		Aliases:   []string{"rate_limiter_rate"},
		Default:   "20",
		Converter: converters.Int,
		Option:    "throttle_rate",
		Group:     nodeGroupThrottling.ID,
		Section:   "listener",
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/node/listener.throttle_rate"),
	}
	kwNodeListenerThrottleBurst = keywords.Keyword{
		Aliases:   []string{"rate_limiter_burst"},
		Default:   "100",
		Converter: converters.Int,
		Option:    "throttle_burst",
		Group:     nodeGroupThrottling.ID,
		Section:   "listener",
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/node/listener.throttle_burst"),
	}
	kwNodeListenerThrottleExpires = keywords.Keyword{
		Aliases:   []string{"rate_limiter_expires"},
		Default:   "60s",
		Converter: converters.Duration,
		Option:    "throttle_expires",
		Group:     nodeGroupThrottling.ID,
		Section:   "listener",
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/node/listener.throttle_expires"),
	}
	kwNodeSyslogFacility = keywords.Keyword{
		Default: "daemon",
		Option:  "facility",
		Group:   nodeGroupLogging.ID,
		Section: "syslog",
		Text:    keywords.NewText(fs, "text/kw/node/syslog.facility"),
	}
	kwNodeSyslogLevel = keywords.Keyword{
		Candidates: []string{"critical", "error", "warning", "info", "debug"},
		Default:    "info",
		Option:     "level",
		Group:      nodeGroupLogging.ID,
		Section:    "syslog",
		Text:       keywords.NewText(fs, "text/kw/node/syslog.level"),
	}
	kwNodeSyslogHost = keywords.Keyword{
		DefaultText: keywords.NewText(fs, "text/kw/node/syslog.host.default"),
		Option:      "host",
		Group:       nodeGroupEndpoint.ID,
		Section:     "syslog",
		Text:        keywords.NewText(fs, "text/kw/node/syslog.host"),
	}
	kwNodeSyslogPort = keywords.Keyword{
		Default: "514",
		Option:  "port",
		Group:   nodeGroupEndpoint.ID,
		Section: "syslog",
		Text:    keywords.NewText(fs, "text/kw/node/syslog.port"),
	}
	kwNodeClusterDNS = keywords.Keyword{
		Converter: converters.List,
		Option:    "dns",
		Group:     nodeGroupDNS.ID,
		Scopable:  true,
		Section:   "cluster",
		Text:      keywords.NewText(fs, "text/kw/node/cluster.dns"),
	}
	kwNodeClusterDNSReverse = keywords.Keyword{
		Converter: converters.Bool,
		Default:   "true",
		Option:    "dns_reverse",
		Group:     nodeGroupDNS.ID,
		Section:   "cluster",
		Text:      keywords.NewText(fs, "text/kw/node/cluster.dns_reverse"),
	}
	kwNodeClusterDNSZone = keywords.Keyword{
		Example:  "prod1.dc1.example.com",
		Option:   "dns_zone",
		Group:    nodeGroupDNS.ID,
		Section:  "cluster",
		Validate: validDNSZone,
		Text:     keywords.NewText(fs, "text/kw/node/cluster.dns_zone"),
	}
	kwNodeClusterDNSExpire = keywords.Keyword{
		Converter: converters.Duration,
		Default:   "1h",
		Option:    "dns_expire",
		Group:     nodeGroupDNS.ID,
		Section:   "cluster",
		Text:      keywords.NewText(fs, "text/kw/node/cluster.dns_expire"),
		Validate:  validDNSExpire,
	}
	kwNodeClusterDNSContact = keywords.Keyword{
		Example:  "dns-admin@example.com",
		Option:   "dns_contact",
		Group:    nodeGroupDNS.ID,
		Section:  "cluster",
		Validate: validDNSContact,
		Text:     keywords.NewText(fs, "text/kw/node/cluster.dns_contact"),
	}
	kwNodeClusterCA = keywords.Keyword{
		DefaultText: keywords.NewText(fs, "text/kw/node/cluster.ca.default"),
		Converter:   converters.List,
		Option:      "ca",
		Group:       nodeGroupAuthentication.ID,
		Section:     "cluster",
		Text:        keywords.NewText(fs, "text/kw/node/cluster.ca"),
	}
	kwNodeClusterCert = keywords.Keyword{
		DefaultText: keywords.NewText(fs, "text/kw/node/cluster.cert.default"),
		Option:      "cert",
		Group:       nodeGroupCertificates.ID,
		Section:     "cluster",
		Text:        keywords.NewText(fs, "text/kw/node/cluster.cert"),
	}
	kwNodeClusterID = keywords.Keyword{
		DefaultText: keywords.NewText(fs, "text/kw/node/cluster.id.default"),
		Option:      "id",
		Group:       nodeGroupIdentity.ID,
		Scopable:    true,
		Section:     "cluster",
		Text:        keywords.NewText(fs, "text/kw/node/cluster.id"),
	}
	kwNodeClusterName = keywords.Keyword{
		DefaultText: keywords.NewText(fs, "text/kw/node/cluster.name.default"),
		Option:      "name",
		Group:       nodeGroupIdentity.ID,
		Section:     "cluster",
		Text:        keywords.NewText(fs, "text/kw/node/cluster.name"),
	}
	kwNodeClusterSecret = keywords.Keyword{
		DefaultText:  keywords.NewText(fs, "text/kw/node/cluster.secret.default"),
		Option:       "secret",
		Group:        nodeGroupCredentials.ID,
		Scopable:     true,
		Section:      "cluster",
		Text:         keywords.NewText(fs, "text/kw/node/cluster.secret"),
		RedactSecret: true,
	}
	kwNodeClusterNodes = keywords.Keyword{
		Converter: converters.List,
		Option:    "nodes",
		Group:     nodeGroupNodes.ID,
		Section:   "cluster",
		Text:      keywords.NewText(fs, "text/kw/node/cluster.nodes"),
	}
	kwNodeClusterDRPNodes = keywords.Keyword{
		Converter: converters.List,
		Option:    "drpnodes",
		Group:     nodeGroupNodes.ID,
		Section:   "cluster",
		Text:      keywords.NewText(fs, "text/kw/node/cluster.drpnodes"),
	}
	kwNodeClusterEnvs = keywords.Keyword{
		Converter: converters.List,
		Option:    "envs",
		Group:     nodeGroupEnv.ID,
		Default:   "CERT DEV DRP FOR INT PRA PRD PRJ PPRD QUAL REC STG TMP TST UAT",
		Section:   "cluster",
		Text:      keywords.NewText(fs, "text/kw/node/cluster.envs"),
	}
	kwNodeClusterQuorum = keywords.Keyword{
		Converter: converters.Bool,
		Default:   "false",
		Option:    "quorum",
		Group:     nodeGroupQuorum.ID,
		Section:   "cluster",
		Text:      keywords.NewText(fs, "text/kw/node/cluster.quorum"),
	}
	kwNodeSSHKey = keywords.Keyword{
		Default: "opensvc",
		Option:  "sshkey",
		Group:   nodeGroupRemote.ID,
		Section: "node",
		Text:    keywords.NewText(fs, "text/kw/node/node.sshkey"),
	}
	kwNodeSplitAction = keywords.Keyword{
		Candidates: []string{"crash", "reboot", "disabled"},
		Default:    "crash",
		Option:     "split_action",
		Group:      nodeGroupQuorum.ID,
		Scopable:   true,
		Section:    "node",
		Text:       keywords.NewText(fs, "text/kw/node/node.split_action"),
	}
	kwNodeArbitratorURI = keywords.Keyword{
		Aliases:  []string{"name"},
		Example:  "http://www.opensvc.com",
		Option:   "uri",
		Group:    nodeGroupEndpoint.ID,
		Required: true,
		Section:  "arbitrator",
		Text:     keywords.NewText(fs, "text/kw/node/arbitrator.uri"),
	}
	kwNodeArbitratorInsecure = keywords.Keyword{
		Converter: converters.Bool,
		Default:   "false",
		Option:    "insecure",
		Group:     nodeGroupEndpoint.ID,
		Section:   "arbitrator",
		Text:      keywords.NewText(fs, "text/kw/node/arbitrator.insecure"),
	}
	kwNodeArbitratorWeight = keywords.Keyword{
		Converter: converters.Int,
		Default:   "1",
		Option:    "weight",
		Group:     nodeGroupQuorum.ID,
		Section:   "arbitrator",
		Text:      keywords.NewText(fs, "text/kw/node/arbitrator.weight"),
	}
	kwNodeStonithCommand = keywords.Keyword{
		Converter: converters.Shlex,
		Example:   "/bin/true",
		Option:    "command",
		Group:     nodeGroupQuorum.ID,
		Aliases:   []string{"cmd"},
		Required:  true,
		Scopable:  true,
		Section:   "stonith",
		Text:      keywords.NewText(fs, "text/kw/node/stonith.command"),
	}
	kwNodeRebootPre = keywords.Keyword{
		Example: "yum upgrade -y",
		Option:  "pre",
		Group:   nodeGroupTriggers.ID,
		Section: "reboot",
		Text:    keywords.NewText(fs, "text/kw/node/reboot.pre"),
	}
	kwNodeRebootBlockingPre = keywords.Keyword{
		Example: "yum upgrade -y",
		Option:  "blocking_pre",
		Group:   nodeGroupTriggers.ID,
		Section: "reboot",
		Text:    keywords.NewText(fs, "text/kw/node/reboot.blocking_pre"),
	}
	kwNodeHBType = keywords.Keyword{
		Candidates: []string{"unicast", "multicast", "disk", "relay"},
		Option:     "type",
		Group:      nodeGroupIdentity.ID,
		Required:   true,
		Section:    "hb",
		Text:       keywords.NewText(fs, "text/kw/node/hb.type"),
	}
	kwNodeHBUnicastAddr = keywords.Keyword{
		DefaultText: keywords.NewText(fs, "text/kw/node/hb.unicast.addr.default"),
		Example:     "1.2.3.4",
		Option:      "addr",
		Group:       nodeGroupTransport.ID,
		Scopable:    true,
		Section:     "hb",
		Text:        keywords.NewText(fs, "text/kw/node/hb.unicast.addr"),
		Types:       []string{"unicast"},
	}
	kwNodeHBUnicastIntf = keywords.Keyword{
		DefaultText: keywords.NewText(fs, "text/kw/node/hb.unicast.intf.default"),
		Example:     "eth0",
		Option:      "intf",
		Group:       nodeGroupTransport.ID,
		Scopable:    true,
		Section:     "hb",
		Text:        keywords.NewText(fs, "text/kw/node/hb.unicast.intf"),
		Types:       []string{"unicast"},
	}
	kwNodeHBUnicastPort = keywords.Keyword{
		Converter: converters.Int,
		Default:   "10000",
		Option:    "port",
		Group:     nodeGroupTransport.ID,
		Scopable:  true,
		Section:   "hb",
		Text:      keywords.NewText(fs, "text/kw/node/hb.unicast.port"),
		Types:     []string{"unicast"},
	}
	kwNodeHBTimeout = keywords.Keyword{
		Converter: converters.Duration,
		Default:   "15s",
		Option:    "timeout",
		Group:     nodeGroupTiming.ID,
		Scopable:  true,
		Section:   "hb",
		Text:      keywords.NewText(fs, "text/kw/node/hb.timeout"),
	}
	kwNodeHBInterval = keywords.Keyword{
		Converter: converters.Duration,
		Default:   "5s",
		Option:    "interval",
		Group:     nodeGroupTiming.ID,
		Scopable:  true,
		Section:   "hb",
		Text:      keywords.NewText(fs, "text/kw/node/hb.interval"),
	}
	kwNodeHBMulticastAddr = keywords.Keyword{
		Default:  "224.3.29.71",
		Option:   "addr",
		Group:    nodeGroupTransport.ID,
		Scopable: true,
		Section:  "hb",
		Text:     keywords.NewText(fs, "text/kw/node/hb.multicast.addr"),
		Types:    []string{"multicast"},
	}
	kwNodeHBMulticastIntf = keywords.Keyword{
		DefaultText: keywords.NewText(fs, "text/kw/node/hb.multicast.intf.default"),
		Example:     "eth0",
		Option:      "intf",
		Group:       nodeGroupTransport.ID,
		Scopable:    true,
		Section:     "hb",
		Text:        keywords.NewText(fs, "text/kw/node/hb.multicast.intf"),
		Types:       []string{"multicast"},
	}
	kwNodeHBMulticastPort = keywords.Keyword{
		Converter: converters.Int,
		Default:   "10000",
		Option:    "port",
		Group:     nodeGroupTransport.ID,
		Scopable:  true,
		Section:   "hb",
		Text:      keywords.NewText(fs, "text/kw/node/hb.multicast.port"),
		Types:     []string{"multicast"},
	}
	kwNodeHBUnicastNodes = keywords.Keyword{
		Converter:   converters.List,
		DefaultText: keywords.NewText(fs, "text/kw/node/hb.unicast.nodes.default"),
		Option:      "nodes",
		Group:       nodeGroupNodes.ID,
		Scopable:    true,
		Section:     "hb",
		Text:        keywords.NewText(fs, "text/kw/node/hb.unicast.nodes"),
		Types:       []string{"unicast"},
	}
	kwNodeHBDiskDev = keywords.Keyword{
		Example:  "/dev/mapper/36589cfc000000e03957c51dabab8373a",
		Option:   "dev",
		Group:    nodeGroupTransport.ID,
		Required: true,
		Scopable: true,
		Section:  "hb",
		Text:     keywords.NewText(fs, "text/kw/node/hb.disk.dev"),
		Types:    []string{"disk"},
	}
	kwNodeHBDiskMaxSlots = keywords.Keyword{
		Converter: converters.Int,
		Example:   "1024",
		Default:   "1024",
		Option:    "max_slots",
		Group:     nodeGroupTransport.ID,
		Section:   "hb",
		Text:      keywords.NewText(fs, "text/kw/node/hb.disk.max_slots"),
		Types:     []string{"disk"},
	}
	kwNodeHBRelayInsecure = keywords.Keyword{
		Converter: converters.Bool,
		Default:   "false",
		Option:    "insecure",
		Group:     nodeGroupTransport.ID,
		Section:   "hb",
		Text:      keywords.NewText(fs, "text/kw/node/hb.relay.insecure"),
		Types:     []string{"relay"},
	}
	kwNodeHBRelayRelay = keywords.Keyword{
		Example:  "https://relay.acme.com:1215",
		Option:   "relay",
		Group:    nodeGroupTransport.ID,
		Required: true,
		Section:  "hb",
		Text:     keywords.NewText(fs, "text/kw/node/hb.relay.relay"),
		Types:    []string{"relay"},
	}
	kwNodeHBRelayUsername = keywords.Keyword{
		Default: "relay",
		Option:  "username",
		Group:   nodeGroupCredentials.ID,
		Section: "hb",
		Text:    keywords.NewText(fs, "text/kw/node/hb.relay.username"),
		Types:   []string{"relay"},
	}
	kwNodeHBRelayPassword = keywords.Keyword{
		Default: naming.NsSys + "/sec/relay",
		Option:  "password",
		Group:   nodeGroupCredentials.ID,
		Section: "hb",
		Example: "from system/sec/relays key relay.acme.com/user1/password",
		Text:    keywords.NewText(fs, "text/kw/node/hb.relay.password"),
		Types:   []string{"relay"},
	}
	kwNodeCNIPlugins = keywords.Keyword{
		Default: "/usr/lib/cni",
		Example: "/var/lib/opensvc/cni/bin",
		Option:  "plugins",
		Group:   nodeGroupContainers.ID,
		Section: "cni",
		Text:    keywords.NewText(fs, "text/kw/node/cni.plugins"),
	}
	kwNodeCNIConfig = keywords.Keyword{
		Default: "/var/lib/opensvc/cni/net.d",
		Example: "/var/lib/opensvc/cni/net.d",
		Option:  "config",
		Group:   nodeGroupContainers.ID,
		Section: "cni",
		Text:    keywords.NewText(fs, "text/kw/node/cni.config"),
	}
	kwNodePoolType = keywords.Keyword{
		Candidates: []string{"directory", "loop", "vg", "zpool", "freenas", "share", "shm", "symmetrix", "truenas", "virtual", "hoc", "drbd", "pure", "rados"},
		Default:    "loop",
		Option:     "type",
		Group:      nodeGroupIdentity.ID,
		Section:    "pool",
		Text:       keywords.NewText(fs, "text/kw/node/pool.type"),
	}
	kwNodePoolSchedule = keywords.Keyword{
		Option:  kwoption.ScheduleStatus,
		Group:   nodeGroupVolumes.ID,
		Section: "pool",
		Text:    keywords.NewText(fs, "text/kw/node/pool.status_schedule"),
	}
	kwNodePoolMntOpt = keywords.Keyword{
		Option:   "mnt_opt",
		Group:    nodeGroupFilesystem.ID,
		Scopable: true,
		Section:  "pool",
		Text:     keywords.NewText(fs, "text/kw/node/pool.mnt_opt"),
	}
	kwNodePoolArray = keywords.Keyword{
		Example:  "array1",
		Option:   "array",
		Group:    nodeGroupSource.ID,
		Required: true,
		Scopable: true,
		Section:  "pool",
		Text:     keywords.NewText(fs, "text/kw/node/pool.array"),
		Types:    []string{"freenas", "symmetrix", "hoc", "pure", "truenas"},
	}
	kwNodePoolRadosRBDPool = keywords.Keyword{
		Example:  "rbd",
		Option:   "rbd_pool",
		Group:    nodeGroupSource.ID,
		Section:  "pool",
		Required: true,
		Text:     "The ceph pool where to create images.",
		Types:    []string{"rados"},
	}
	kwNodePoolRadosRBDNamespace = keywords.Keyword{
		Option:  "rbd_namespace",
		Group:   nodeGroupSource.ID,
		Section: "pool",
		Text:    "The ceph pool namespace where to create images.",
		Types:   []string{"rados"},
	}
	kwNodePoolRadosArray = keywords.Keyword{
		Example: "./array/ceph1",
		Option:  "array",
		Group:   nodeGroupSource.ID,
		Section: "pool",
		Text:    keywords.NewText(fs, "text/kw/node/pool.rados.array"),
		Types:   []string{"rados"},
	}
	kwNodePoolLabelPrefix = keywords.Keyword{
		Option:  "label_prefix",
		Group:   nodeGroupCreation.ID,
		Section: "pool",
		Text:    keywords.NewText(fs, "text/kw/node/pool.hoc.label_prefix"),
		Types:   []string{"hoc", "pure"},
	}
	kwNodePoolPureDeleteNow = keywords.Keyword{
		Converter: converters.Bool,
		Default:   "true",
		Option:    "delete_now",
		Group:     nodeGroupCreation.ID,
		Section:   "pool",
		Text:      keywords.NewText(fs, "text/kw/node/delete_now.pure.pod"),
		Types:     []string{"pure"},
	}
	kwNodePoolPurePod = keywords.Keyword{
		Option:  "pod",
		Group:   nodeGroupSource.ID,
		Section: "pool",
		Text:    keywords.NewText(fs, "text/kw/node/pool.pure.pod"),
		Types:   []string{"pure"},
	}
	kwNodePoolPureVolumeGroup = keywords.Keyword{
		Option:  "volumegroup",
		Group:   nodeGroupSource.ID,
		Section: "pool",
		Text:    keywords.NewText(fs, "text/kw/node/pool.pure.volumegroup"),
		Types:   []string{"pure"},
	}
	kwNodePoolHOCWWIDPrefix = keywords.Keyword{
		Option:  "wwid_prefix",
		Group:   nodeGroupIdentity.ID,
		Section: "array",
		Types:   []string{"hoc"},
		Text:    keywords.NewText(fs, "text/kw/node/array.hoc.wwid_prefix"),
	}
	kwNodePoolHOCPool = keywords.Keyword{
		Option:  "volume_id_range_from",
		Group:   nodeGroupSource.ID,
		Section: "pool",
		Text:    keywords.NewText(fs, "text/kw/node/pool.hoc.volume_id_range_from"),
		Types:   []string{"hoc"},
	}
	kwNodePoolVolumeIDRangeTo = keywords.Keyword{
		Option:  "volume_id_range_to",
		Group:   nodeGroupSource.ID,
		Section: "pool",
		Text:    keywords.NewText(fs, "text/kw/node/pool.hoc.volume_id_range_to"),
		Types:   []string{"hoc"},
	}
	kwNodePoolHOCVSMID = keywords.Keyword{
		Default: "",
		Option:  "vsm_id",
		Group:   nodeGroupSource.ID,
		Section: "pool",
		Text:    keywords.NewText(fs, "text/kw/node/pool.hoc.vsm_id"),
		Types:   []string{"hoc"},
	}
	kwNodePoolSymmetrixSRP = keywords.Keyword{
		Example:  "SRP_1",
		Option:   "srp",
		Group:    nodeGroupSource.ID,
		Required: true,
		Section:  "pool",
		Text:     keywords.NewText(fs, "text/kw/node/pool.symmetrix.srp"),
		Types:    []string{"symmetrix"},
	}
	kwNodePoolSymmetrixSLO = keywords.Keyword{
		Option:  "slo",
		Group:   nodeGroupCreation.ID,
		Section: "pool",
		Text:    keywords.NewText(fs, "text/kw/node/pool.symmetrix.slo"),
		Types:   []string{"symmetrix"},
	}
	kwNodePoolSymmetrixSRDF = keywords.Keyword{
		Converter: converters.Bool,
		Default:   "false",
		Option:    "srdf",
		Group:     nodeGroupCreation.ID,
		Section:   "pool",
		Text:      keywords.NewText(fs, "text/kw/node/pool.symmetrix.srdf"),
		Types:     []string{"symmetrix"},
	}
	kwNodePoolSymmetrixRDFG = keywords.Keyword{
		Option:  "rdfg",
		Group:   nodeGroupCreation.ID,
		Section: "pool",
		Text:    keywords.NewText(fs, "text/kw/node/pool.symmetrix.rdfg"),
		Types:   []string{"symmetrix"},
	}
	kwNodePoolDiskGroup = keywords.Keyword{
		Example:  "tank",
		Option:   "diskgroup",
		Group:    nodeGroupSource.ID,
		Required: true,
		Section:  "pool",
		Text:     keywords.NewText(fs, "text/kw/node/pool.diskgroup"),
		Types:    []string{"freenas", "hoc", "pure", "truenas"},
	}
	kwNodePoolTruenasInsecureTPC = keywords.Keyword{
		Converter: converters.Bool,
		Default:   "false",
		Option:    "insecure_tpc",
		Group:     nodeGroupCreation.ID,
		Section:   "pool",
		Text:      keywords.NewText(fs, "text/kw/node/pool.freenas.insecure_tpc"),
		Types:     []string{"freenas", "truenas"},
	}
	kwNodePoolTruenasCompression = keywords.Keyword{
		Candidates: []string{"inherit", "none", "lz4", "gzip-1", "gzip-2", "gzip-3", "gzip-4", "gzip-5", "gzip-6", "gzip-7", "gzip-8", "gzip-9", "zle", "lzjb"},
		Default:    "inherit",
		Option:     "compression",
		Group:      nodeGroupCreation.ID,
		Section:    "pool",
		Text:       keywords.NewText(fs, "text/kw/node/pool.freenas.compression"),
		Types:      []string{"freenas", "truenas"},
	}
	kwNodePoolTruenasSparse = keywords.Keyword{
		Default:   "false",
		Converter: converters.Bool,
		Option:    "sparse",
		Group:     nodeGroupCreation.ID,
		Section:   "pool",
		Text:      keywords.NewText(fs, "text/kw/node/pool.freenas.sparse"),
		Types:     []string{"freenas", "truenas"},
	}
	kwNodePoolTruenasBlockSize = keywords.Keyword{
		Converter: converters.Size,
		Default:   "512",
		Option:    "blocksize",
		Group:     nodeGroupCreation.ID,
		Section:   "pool",
		Text:      keywords.NewText(fs, "text/kw/node/pool.freenas.blocksize"),
		Types:     []string{"freenas", "truenas"},
	}
	kwNodePoolName = keywords.Keyword{
		Example:  "vg1",
		Option:   "name",
		Group:    nodeGroupSource.ID,
		Required: true,
		Section:  "pool",
		Text:     keywords.NewText(fs, "text/kw/node/pool.vg.name"),
		Types:    []string{"vg"},
	}
	kwNodePoolVGThinPool = keywords.Keyword{
		Example: "pool1",
		Option:  "thin_pool",
		Group:   nodeGroupSource.ID,
		Section: "pool",
		Since:   "v3.0.0-rc54",
		Text:    keywords.NewText(fs, "text/kw/node/pool.vg.thin_pool"),
		Types:   []string{"vg"},
	}
	kwNodePoolDRBDAddr = keywords.Keyword{
		DefaultText: keywords.NewText(fs, "text/kw/node/pool.drbd.addr.default"),
		Example:     "1.2.3.4",
		Option:      "addr",
		Group:       nodeGroupVolumes.ID,
		Section:     "pool",
		Scopable:    true,
		Text:        keywords.NewText(fs, "text/kw/node/pool.drbd.addr"),
		Types:       []string{"drbd"},
	}
	kwNodePoolDRBDMaxPeers = keywords.Keyword{
		Attr:         "MaxPeers",
		Converter:    converters.Int,
		DefaultText:  keywords.NewText(fs, "text/kw/node/pool.drbd.max_peers.default"),
		Example:      "8",
		Option:       "max_peers",
		Group:        nodeGroupCreation.ID,
		Provisioning: true,
		Section:      "pool",
		Text:         keywords.NewText(fs, "text/kw/node/pool.drbd.max_peers"),
		Types:        []string{"drbd"},
	}
	kwNodePoolDRBDMaxDelay = keywords.Keyword{
		Converter: converters.Duration,
		Example:   "10m",
		Option:    "max_delay",
		Group:     nodeGroupVolumes.ID,
		Section:   "pool",
		Text:      keywords.NewText(fs, "text/kw/node/pool.drbd.max_delay"),
		Types:     []string{"drbd"},
	}
	kwNodePoolDRBDNetwork = keywords.Keyword{
		Example: "backend1",
		Option:  "network",
		Group:   nodeGroupVolumes.ID,
		Section: "pool",
		Text:    keywords.NewText(fs, "text/kw/node/pool.drbd.network"),
		Types:   []string{"drbd"},
	}
	kwNodePoolDRBDTemplate = keywords.Keyword{
		Attr:    "Template",
		Example: "live-migration",
		Option:  "template",
		Group:   nodeGroupVolumes.ID,
		Section: "pool",
		Text:    "The value of the template keyword to set in the drbd resource of the created volumes",
		Types:   []string{"drbd"},
	}
	kwNodePoolDRBDVG = keywords.Keyword{
		Option:  "vg",
		Group:   nodeGroupSource.ID,
		Section: "pool",
		Text:    keywords.NewText(fs, "text/kw/node/pool.drbd.vg"),
		Types:   []string{"drbd"},
	}
	kwNodePoolZpoolName = keywords.Keyword{
		Example:  "tank",
		Option:   "name",
		Group:    nodeGroupSource.ID,
		Required: true,
		Section:  "pool",
		Text:     keywords.NewText(fs, "text/kw/node/pool.zpool.name"),
		Types:    []string{"zpool"},
	}
	kwNodePoolZpoolPool = keywords.Keyword{
		Option:  "zpool",
		Group:   nodeGroupSource.ID,
		Section: "pool",
		Text:    keywords.NewText(fs, "text/kw/node/pool.drbd.zpool"),
		Types:   []string{"drbd"},
	}
	kwNodePoolZpoolPath = keywords.Keyword{
		Option:  "path",
		Group:   nodeGroupSource.ID,
		Section: "pool",
		Text:    keywords.NewText(fs, "text/kw/node/pool.drbd.path"),
		Types:   []string{"drbd"},
	}
	kwNodePoolShmMode = keywords.Keyword{
		Converter:   converters.FileMode,
		DefaultText: keywords.NewText(fs, "text/kw/node/pool.shm.mode.default"),
		Example:     "750",
		Option:      "mode",
		Group:       nodeGroupFilesystem.ID,
		Section:     "pool",
		Since:       "v3.0.0-rc42",
		Text:        keywords.NewText(fs, "text/kw/node/pool.shm.mode"),
		Types:       []string{"shm"},
	}
	kwNodePoolSharePath = keywords.Keyword{
		Default: "{var}/pool/share",
		Option:  "path",
		Group:   nodeGroupSource.ID,
		Section: "pool",
		Text:    keywords.NewText(fs, "text/kw/node/pool.share.path"),
		Types:   []string{"share"},
	}
	kwNodePoolDirectoryPath = keywords.Keyword{
		Default: "{var}/pool/directory",
		Option:  "path",
		Group:   nodeGroupSource.ID,
		Section: "pool",
		Text:    keywords.NewText(fs, "text/kw/node/pool.directory.path"),
		Types:   []string{"directory"},
	}
	kwNodePoolDirectoryQuota = keywords.Keyword{
		Converter: converters.Bool,
		Default:   "false",
		Option:    "quota",
		Group:     nodeGroupFilesystem.ID,
		Section:   "pool",
		Text:      keywords.NewText(fs, "text/kw/node/pool.directory.quota"),
		Types:     []string{"directory"},
	}
	kwNodePoolVirtualTemplate = keywords.Keyword{
		Example:  "templates/vol/mpool-over-loop",
		Option:   "template",
		Group:    nodeGroupSource.ID,
		Required: true,
		Section:  "pool",
		Text:     keywords.NewText(fs, "text/kw/node/pool.virtual.template"),
		Types:    []string{"virtual"},
	}
	kwNodePoolVirtualVolumeEnv = keywords.Keyword{
		Converter: converters.List,
		Example:   "container#1.name:container_name env.foo:foo",
		Option:    "volume_env",
		Group:     nodeGroupVolumes.ID,
		Section:   "pool",
		Text:      keywords.NewText(fs, "text/kw/node/pool.virtual.volume_env"),
		Types:     []string{"virtual"},
	}
	kwNodePoolVirtualOptionalVolumeEnv = keywords.Keyword{
		Converter: converters.List,
		Example:   "container#1.name:container_name env.foo:foo",
		Option:    "optional_volume_env",
		Group:     nodeGroupVolumes.ID,
		Section:   "pool",
		Text:      keywords.NewText(fs, "text/kw/node/pool.virtual.optional_volume_env"),
		Types:     []string{"virtual"},
	}
	kwNodePoolVirtualCapabilities = keywords.Keyword{
		Converter: converters.List,
		Default:   "file roo rwo rox rwx",
		Option:    "capabilities",
		Group:     nodeGroupSource.ID,
		Section:   "pool",
		Text:      keywords.NewText(fs, "text/kw/node/pool.virtual.capabilities"),
		Types:     []string{"virtual"},
	}
	kwNodePoolLoopPath = keywords.Keyword{
		Default: "{var}/pool/loop",
		Option:  "path",
		Group:   nodeGroupSource.ID,
		Section: "pool",
		Text:    keywords.NewText(fs, "text/kw/node/pool.loop.path"),
		Types:   []string{"loop"},
	}
	kwNodePoolHOCPoolID = keywords.Keyword{
		Default: "",
		Option:  "pool_id",
		Group:   nodeGroupSource.ID,
		Section: "pool",
		Text:    keywords.NewText(fs, "text/kw/node/pool.hoc.pool_id"),
		Types:   []string{"hoc"},
	}
	kwNodePoolFSType = keywords.Keyword{
		Default: "xfs",
		Option:  "fs_type",
		Group:   nodeGroupFilesystem.ID,
		Section: "pool",
		Text:    keywords.NewText(fs, "text/kw/node/pool.fs_type"),
		Types:   []string{"freenas", "hoc", "symmetrix", "drbd", "vg", "pure", "truenas", "rados"},
	}
	// No minimum, for the pool a node has with no configuration: xfs refuses a
	// device under 300m.
	kwNodePoolLoopFSType = keywords.Keyword{
		Default: "ext4",
		Option:  "fs_type",
		Group:   nodeGroupFilesystem.ID,
		Section: "pool",
		Text:    keywords.NewText(fs, "text/kw/node/pool.fs_type"),
		Types:   []string{"loop"},
	}
	kwNodePoolMkfsOpt = keywords.Keyword{
		Example: "-O largefile",
		Option:  "mkfs_opt",
		Group:   nodeGroupFilesystem.ID,
		Section: "pool",
		Text:    keywords.NewText(fs, "text/kw/node/pool.mkfs_opt"),
	}
	kwNodePoolMkblkOpt = keywords.Keyword{
		Example: "-b 16k",
		Option:  "mkblk_opt",
		Group:   nodeGroupCreation.ID,
		Section: "pool",
		Text:    keywords.NewText(fs, "text/kw/node/pool.mkblk_opt"),
	}
	kwNodeHookEvents = keywords.Keyword{
		Converter: converters.List,
		Option:    "events",
		Group:     nodeGroupHook.ID,
		Section:   "hook",
		Text:      keywords.NewText(fs, "text/kw/node/hook.events"),
	}
	kwNodeHookCommand = keywords.Keyword{
		Converter: converters.Shlex,
		Option:    "command",
		Group:     nodeGroupHook.ID,
		Section:   "hook",
		Text:      keywords.NewText(fs, "text/kw/node/hook.command"),
	}
	kwNodeNetworkType = keywords.Keyword{
		Candidates: []string{"bridge", "routed_bridge", "lan", "l2_bridge"},
		Default:    "bridge",
		Option:     "type",
		Group:      nodeGroupIdentity.ID,
		Section:    "network",
		Text:       keywords.NewText(fs, "text/kw/node/network.type"),
	}
	kwNodeNetworkRoutedBridgeSubnet = keywords.Keyword{
		Option:   "subnet",
		Group:    nodeGroupAddressing.ID,
		Section:  "network",
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/node/network.routed_bridge.subnet"),
		Types:    []string{"routed_bridge"},
	}
	kwNodeNetworkRoutedBridgeGateway = keywords.Keyword{
		Option:   "gateway",
		Group:    nodeGroupRouting.ID,
		Scopable: true,
		Section:  "network",
		Text:     keywords.NewText(fs, "text/kw/node/network.routed_bridge.gateway"),
		Types:    []string{"routed_bridge"},
	}
	kwNodeNetworkRoutedBridgeIPsPerNode = keywords.Keyword{
		Converter:  converters.Int,
		Default:    "1024",
		Deprecated: "3.0.0",
		ReplacedBy: "mask_per_node",
		Option:     "ips_per_node",
		Group:      nodeGroupAddressing.ID,
		Section:    "network",
		Text:       keywords.NewText(fs, "text/kw/node/network.routed_bridge.ips_per_node"),
		Types:      []string{"routed_bridge"},
	}
	kwNodeNetworkRoutedBridgeMaskPerNode = keywords.Keyword{
		Converter: converters.Int,
		Default:   "0",
		Option:    "mask_per_node",
		Group:     nodeGroupAddressing.ID,
		Section:   "network",
		Text:      keywords.NewText(fs, "text/kw/node/network.routed_bridge.mask_per_node"),
	}
	kwNodeNetworkRoutedBridgeTables = keywords.Keyword{
		Converter: converters.List,
		Default:   "main",
		Example:   "main custom1 custom2",
		Option:    "tables",
		Group:     nodeGroupRouting.ID,
		Section:   "network",
		Text:      keywords.NewText(fs, "text/kw/node/network.routed_bridge.tables"),
		Types:     []string{"routed_bridge"},
	}
	kwNodeNetworkRoutedBridgeAddr = keywords.Keyword{
		DefaultText: keywords.NewText(fs, "text/kw/node/network.routed_bridge.addr.default"),
		Option:      "addr",
		Group:       nodeGroupRouting.ID,
		Section:     "network",
		Scopable:    true,
		Text:        keywords.NewText(fs, "text/kw/node/network.routed_bridge.addr"),
		Types:       []string{"routed_bridge"},
	}
	kwNodeNetworkRoutedBridgeTunnel = keywords.Keyword{
		Candidates: []string{"auto", "always", "never"},
		Default:    "auto",
		Option:     "tunnel",
		Group:      nodeGroupRouting.ID,
		Section:    "network",
		Text:       keywords.NewText(fs, "text/kw/node/network.routed_bridge.tunnel"),
		Types:      []string{"routed_bridge"},
	}
	kwNodeNetworkRoutedBridgeTunnelMode = keywords.Keyword{
		Candidates: []string{"gre", "ipip", "ip6ip6"},
		Default:    "ipip",
		Option:     "tunnel_mode",
		Group:      nodeGroupRouting.ID,
		Section:    "network",
		Text:       keywords.NewText(fs, "text/kw/node/network.routed_bridge.tunnel_mode"),
		Types:      []string{"routed_bridge"},
	}
	kwNodeNetworkBridgeNetwork = keywords.Keyword{
		Option:   "network",
		Group:    nodeGroupAddressing.ID,
		Section:  "network",
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/node/network.network"),
		Types:    []string{"bridge"},
	}
	kwNodeNetworkRoutedBridgeNetwork = keywords.Keyword{
		Option:  "network",
		Group:   nodeGroupAddressing.ID,
		Section: "network",
		Text:    keywords.NewText(fs, "text/kw/node/network.network"),
		Types:   []string{"routed_bridge"},
	}
	kwNodeNetworkLANNetwork = keywords.Keyword{
		Example: "192.168.10.0/24",
		Option:  "network",
		Group:   nodeGroupAddressing.ID,
		Section: "network",
		Text:    keywords.NewText(fs, "text/kw/node/network.lan.network"),
		Types:   []string{"lan"},
	}
	kwNodeNetworkLANRanges = keywords.Keyword{
		Converter: converters.List,
		Example:   "192.168.10.100-192.168.10.149 192.168.10.151-192.168.10.199",
		Option:    "ranges",
		Group:     nodeGroupAddressing.ID,
		Section:   "network",
		Text:      keywords.NewText(fs, "text/kw/node/network.lan.ranges"),
		Types:     []string{"lan"},
	}
	kwNodeNetworkLANDev = keywords.Keyword{
		Example:  "eth1",
		Option:   "dev",
		Group:    nodeGroupInterface.ID,
		Scopable: true,
		Section:  "network",
		Text:     keywords.NewText(fs, "text/kw/node/network.lan.dev"),
		Types:    []string{"lan"},
	}
	kwNodeNetworkLANModes = keywords.Keyword{
		Candidates: []string{"bridge", "macvlan", "ipvlan-l2", "dedicated", "ovs"},
		Converter:  converters.List,
		Example:    "macvlan ipvlan-l2",
		Option:     "modes",
		Group:      nodeGroupInterface.ID,
		Scopable:   true,
		Section:    "network",
		Text:       keywords.NewText(fs, "text/kw/node/network.lan.modes"),
		Types:      []string{"lan"},
	}
	kwNodeNetworkLANVLANTag = keywords.Keyword{
		Example:  "44",
		Option:   "vlan_tag",
		Group:    nodeGroupInterface.ID,
		Scopable: true,
		Section:  "network",
		Text:     keywords.NewText(fs, "text/kw/node/network.lan.vlan_tag"),
		Types:    []string{"lan"},
	}
	kwNodeNetworkLANVLANMode = keywords.Keyword{
		Candidates: []string{"access", "native-tagged", "native-untagged"},
		Example:    "access",
		Option:     "vlan_mode",
		Group:      nodeGroupInterface.ID,
		Scopable:   true,
		Section:    "network",
		Text:       keywords.NewText(fs, "text/kw/node/network.lan.vlan_mode"),
		Types:      []string{"lan"},
	}
	kwNodeNetworkDNS = keywords.Keyword{
		Converter: converters.List,
		Example:   "2001:db8::53 192.0.2.53",
		Option:    "dns",
		Group:     nodeGroupDNS.ID,
		Scopable:  true,
		Section:   "network",
		Text:      keywords.NewText(fs, "text/kw/node/network.dns"),
		Types:     []string{"lan", "bridge", "routed_bridge"},
	}
	kwNodeNetworkLANGateway = keywords.Keyword{
		Example:  "192.168.10.254",
		Option:   "gateway",
		Group:    nodeGroupRouting.ID,
		Scopable: true,
		Section:  "network",
		Text:     keywords.NewText(fs, "text/kw/node/network.lan.gateway"),
		Types:    []string{"lan"},
	}
	kwNodeNetworkDev = keywords.Keyword{
		Option:  "dev",
		Group:   nodeGroupInterface.ID,
		Section: "network",
		Text:    keywords.NewText(fs, "text/kw/node/network.dev"),
		Types:   []string{"bridge", "routed_bridge", "l2_bridge"},
	}
	kwNodeNetworkPublic = keywords.Keyword{
		Converter: converters.Bool,
		Option:    "public",
		Group:     nodeGroupRouting.ID,
		Section:   "network",
		Text:      keywords.NewText(fs, "text/kw/node/network.public"),
		Types:     []string{"bridge", "routed_bridge"},
	}
	kwNodeSwitchType = keywords.Keyword{
		Candidates: []string{"brocade"},
		Option:     "type",
		Group:      nodeGroupIdentity.ID,
		Required:   true,
		Section:    "switch",
		Text:       keywords.NewText(fs, "text/kw/node/switch.type"),
	}
	kwNodeSwitchName = keywords.Keyword{
		Example: "sansw1.my.corp",
		Option:  "name",
		Group:   nodeGroupEndpoint.ID,
		Section: "switch",
		Text:    keywords.NewText(fs, "text/kw/node/switch.brocade.name"),
		Types:   []string{"brocade"},
	}
	kwNodeSwitchMethod = keywords.Keyword{
		Candidates: []string{"telnet", "ssh"},
		Default:    "ssh",
		Example:    "ssh",
		Option:     "method",
		Group:      nodeGroupEndpoint.ID,
		Section:    "switch",
		Text:       keywords.NewText(fs, "text/kw/node/switch.brocade.method"),
		Types:      []string{"brocade"},
	}
	kwNodeSwitchUsername = keywords.Keyword{
		Example:  "admin",
		Option:   "username",
		Group:    nodeGroupCredentials.ID,
		Required: true,
		Section:  "switch",
		Text:     keywords.NewText(fs, "text/kw/node/switch.brocade.username"),
		Types:    []string{"brocade"},
	}
	kwNodeSwitchPassword = keywords.Keyword{
		Example: "mysec/password",
		Option:  "password",
		Group:   nodeGroupCredentials.ID,
		Section: "switch",
		Text:    keywords.NewText(fs, "text/kw/node/switch.brocade.password"),
		Types:   []string{"brocade"},
	}
	kwNodeSwitchKey = keywords.Keyword{
		Example: "from . key ssh_private_key",
		Option:  "key",
		Group:   nodeGroupCredentials.ID,
		Section: "switch",
		Text:    keywords.NewText(fs, "text/kw/node/switch.brocade.key"),
		Types:   []string{"brocade"},
	}
	kwNodeArrayType = keywords.Keyword{
		Candidates: []string{"ceph", "freenas", "hds", "symmetrix", "hp3par", "xtremio", "hoc", "pure", "truenas"},
		Option:     "type",
		Group:      nodeGroupIdentity.ID,
		Required:   true,
		Section:    "array",
		Text:       keywords.NewText(fs, "text/kw/node/array.type"),
	}
	kwNodePoolCompression = keywords.Keyword{
		Converter: converters.Bool,
		Default:   "false",
		Option:    "compression",
		Group:     nodeGroupCreation.ID,
		Section:   "pool",
		Text:      keywords.NewText(fs, "text/kw/node/pool.compression"),
		Types:     []string{"hoc"},
	}
	kwNodePoolTruenasDedup = keywords.Keyword{
		Default: "off",
		Option:  "dedup",
		Group:   nodeGroupCreation.ID,
		Section: "pool",
		Text:    keywords.NewText(fs, "text/kw/node/pool.freenas.dedup"),
		Types:   []string{"freenas", "truenas"},
	}
	kwNodePoolDedup = keywords.Keyword{
		Converter: converters.Bool,
		Default:   "false",
		Option:    "dedup",
		Group:     nodeGroupCreation.ID,
		Section:   "pool",
		Text:      keywords.NewText(fs, "text/kw/node/pool.dedup"),
		Types:     []string{"hoc"},
	}
	kwNodePoolAPI = keywords.Keyword{
		Example:  "https://array.opensvc.com/api/v1.0",
		Option:   "api",
		Group:    nodeGroupEndpoint.ID,
		Required: true,
		Section:  "array",
		Text:     keywords.NewText(fs, "text/kw/node/array.api"),
		Types:    []string{"freenas", "hoc", "pure", "truenas", "xtremio"},
	}
	kwNodePoolHOCHTTPProxy = keywords.Keyword{
		Example: "http://proxy.mycorp:3158",
		Option:  "http_proxy",
		Group:   nodeGroupEndpoint.ID,
		Section: "array",
		Text:    keywords.NewText(fs, "text/kw/node/array.hoc.http_proxy"),
		Types:   []string{"hoc"},
	}
	kwNodePoolHOCHTTPSProxy = keywords.Keyword{
		Example: "https://proxy.mycorp:3158",
		Option:  "https_proxy",
		Group:   nodeGroupEndpoint.ID,
		Section: "array",
		Text:    keywords.NewText(fs, "text/kw/node/array.hoc.https_proxy"),
		Types:   []string{"hoc"},
	}
	kwNodeArrayHOCRetry = keywords.Keyword{
		Converter: converters.Int,
		Default:   "30",
		Option:    "retry",
		Group:     nodeGroupTimeouts.ID,
		Section:   "array",
		Text:      keywords.NewText(fs, "text/kw/node/array.hoc.retry"),
		Types:     []string{"hoc"},
	}
	kwNodeArrayHOCDelay = keywords.Keyword{
		Converter: converters.Duration,
		Default:   "10s",
		Option:    "delay",
		Group:     nodeGroupTimeouts.ID,
		Section:   "array",
		Text:      keywords.NewText(fs, "text/kw/node/array.hoc.delay"),
		Types:     []string{"hoc"},
	}
	kwNodeArrayHOCModel = keywords.Keyword{
		Candidates: []string{"VSP G370", "VSP G700", "VSP G900", "VSP F370", "VSP F700", "VSP F900", "VSP G350", "VSP F350", "VSP G800", "VSP F800", "VSP G400", "VSP G600", "VSP F400", "VSP F600", "VSP G200", "VSP G1000", "VSP G1500", "VSP F1500", "Virtual Storage Platform", "HUS VM"},
		Example:    "VSP G350",
		Option:     "model",
		Group:      nodeGroupIdentity.ID,
		Required:   true,
		Section:    "array",
		Text:       keywords.NewText(fs, "text/kw/node/array.hoc.model"),
		Types:      []string{"hoc"},
	}
	kwNodeArrayUsernameRequired = keywords.Keyword{
		Example:  "root",
		Option:   "username",
		Group:    nodeGroupCredentials.ID,
		Required: true,
		Section:  "array",
		Text:     keywords.NewText(fs, "text/kw/node/array.username,required"),
		Types:    []string{"hds", "freenas", "xtremio", "hoc", "truenas"},
	}
	kwNodeArrayUsername = keywords.Keyword{
		Example: "root",
		Option:  "username",
		Group:   nodeGroupCredentials.ID,
		Section: "array",
		Text:    keywords.NewText(fs, "text/kw/node/array.username,optional"),
		Types:   []string{"hp3par", "symmetrix"},
	}
	kwNodeArrayCephMonHost = keywords.Keyword{
		Converter: converters.List,
		Example:   "mon1.ceph.example mon2.ceph.example:6789",
		Option:    "mon_host",
		Group:     nodeGroupEndpoint.ID,
		Required:  true,
		Section:   "array",
		Text:      keywords.NewText(fs, "text/kw/node/array.ceph.mon_host"),
		Types:     []string{"ceph"},
	}
	kwNodeArrayCephClientID = keywords.Keyword{
		Example:  "tenant1",
		Option:   "client_id",
		Group:    nodeGroupCredentials.ID,
		Required: true,
		Section:  "array",
		Text:     keywords.NewText(fs, "text/kw/node/array.ceph.client_id"),
		Types:    []string{"ceph"},
	}
	kwNodeArrayCephKeyring = keywords.Keyword{
		Example:  "from . key keyring",
		Option:   "keyring",
		Group:    nodeGroupCredentials.ID,
		Required: true,
		Section:  "array",
		Text:     keywords.NewText(fs, "text/kw/node/array.ceph.keyring"),
		Types:    []string{"ceph"},
	}
	kwNodeArrayPureClientID = keywords.Keyword{
		Example:  "bd2c75d0-f0d5-11ee-a362-8b0f2d1b83d7",
		Option:   "client_id",
		Group:    nodeGroupCredentials.ID,
		Required: true,
		Section:  "array",
		Text:     keywords.NewText(fs, "text/kw/node/array.pure.client_id"),
		Types:    []string{"pure"},
	}
	kwNodeArrayPureKeyID = keywords.Keyword{
		Example:  "df80ae3a-f0d5-11ee-94c9-b7c8d2f57c4f",
		Option:   "key_id",
		Group:    nodeGroupCredentials.ID,
		Required: true,
		Section:  "array",
		Text:     keywords.NewText(fs, "text/kw/node/array.pure.key_id"),
		Types:    []string{"pure"},
	}
	kwNodeArrayInsecure = keywords.Keyword{
		Converter: converters.Bool,
		Default:   "false",
		Option:    "insecure",
		Group:     nodeGroupEndpoint.ID,
		Example:   "true",
		Section:   "array",
		Text:      keywords.NewText(fs, "text/kw/node/array.pure.insecure"),
		Types:     []string{"pure", "hoc", "freenas", "truenas"},
	}
	kwNodeArrayPureIssuer = keywords.Keyword{
		Example:  "opensvc",
		Option:   "issuer",
		Group:    nodeGroupCredentials.ID,
		Required: true,
		Section:  "array",
		Text:     keywords.NewText(fs, "text/kw/node/array.pure.issuer"),
		Types:    []string{"pure"},
	}
	kwNodeArrayPurePrivateKey = keywords.Keyword{
		Example:  "from " + naming.NsSys + "/sec/array1 key private_key",
		Option:   "private_key",
		Group:    nodeGroupCredentials.ID,
		Required: true,
		Section:  "array",
		Text:     keywords.NewText(fs, "text/kw/node/array.pure.private_key"),
		Types:    []string{"pure"},
	}
	// kwNodeArrayPureSecret named the secret holding the key, and had no way
	// of naming the key inside it: it was read under the name "private_key"
	// and no other. The keyword replacing it names both.
	kwNodeArrayPureSecret = keywords.Keyword{
		Deprecated: "3.0.0",
		Example:    naming.NsSys + "/sec/array1",
		Option:     "secret",
		Group:      nodeGroupCredentials.ID,
		ReplacedBy: "private_key",
		Section:    "array",
		Text:       keywords.NewText(fs, "text/kw/node/array.pure.secret"),
		Types:      []string{"pure"},
	}
	kwNodeArrayPureUsername = keywords.Keyword{
		Example:  "opensvc",
		Option:   "username",
		Group:    nodeGroupCredentials.ID,
		Required: true,
		Section:  "array",
		Text:     keywords.NewText(fs, "text/kw/node/array.pure.username"),
		Types:    []string{"pure"},
	}
	kwNodeArrayPasswordRequired = keywords.Keyword{
		Example:  "from system/sec/array1 key password",
		Option:   "password",
		Group:    nodeGroupCredentials.ID,
		Required: true,
		Section:  "array",
		Text:     keywords.NewText(fs, "text/kw/node/array.password,required"),
		Types:    []string{"hds", "freenas", "xtremio", "truenas", "hoc"},
	}
	kwNodeArrayPasswordOptional = keywords.Keyword{
		Example: naming.NsSys + "/sec/array1",
		Option:  "password",
		Group:   nodeGroupCredentials.ID,
		Section: "array",
		Text:    keywords.NewText(fs, "text/kw/node/array.password,optional"),
		Types:   []string{"symmetrix"},
	}
	kwNodeArrayTimeout = keywords.Keyword{
		Converter: converters.Duration,
		Default:   "120s",
		Example:   "10s",
		Option:    "timeout",
		Group:     nodeGroupTimeouts.ID,
		Section:   "array",
		Text:      keywords.NewText(fs, "text/kw/node/array.timeout"),
		Types:     []string{"freenas", "hoc", "truenas"},
	}
	kwNodeArrayName = keywords.Keyword{
		Example: "a09",
		Option:  "name",
		Group:   nodeGroupIdentity.ID,
		Section: "array",
		Text:    keywords.NewText(fs, "text/kw/node/array.name"),
		Types:   []string{"hoc"},
	}
	kwNodeArraySymmetrixName = keywords.Keyword{
		Example: "00012345",
		Option:  "name",
		Group:   nodeGroupIdentity.ID,
		Section: "array",
		Text:    keywords.NewText(fs, "text/kw/node/array.symmetrix.name"),
		Types:   []string{"symmetrix"},
	}
	kwNodeArraySymmetrixSymcliPath = keywords.Keyword{
		Default: "/usr/symcli",
		Example: "/opt/symcli",
		Option:  "symcli_path",
		Group:   nodeGroupTools.ID,
		Section: "array",
		Text:    keywords.NewText(fs, "text/kw/node/array.symmetrix.symcli_path"),
		Types:   []string{"symmetrix"},
	}
	kwNodeArraySymmetrixSymcliConnect = keywords.Keyword{
		Example: "MY_SYMAPI_SERVER",
		Option:  "symcli_connect",
		Group:   nodeGroupEndpoint.ID,
		Section: "array",
		Text:    keywords.NewText(fs, "text/kw/node/array.symmetrix.symcli_connect"),
		Types:   []string{"symmetrix"},
	}
	kwNodeArrayHDSBin = keywords.Keyword{
		Example: "/opt/hds/bin/HiCommandCLI",
		Option:  "bin",
		Group:   nodeGroupTools.ID,
		Section: "array",
		Text:    keywords.NewText(fs, "text/kw/node/array.hds.bin"),
		Types:   []string{"hds"},
	}
	kwNodeArrayHDSJREPath = keywords.Keyword{
		Example: "/opt/java",
		Option:  "jre_path",
		Group:   nodeGroupTools.ID,
		Section: "array",
		Text:    keywords.NewText(fs, "text/kw/node/array.hds.jre_path"),
		Types:   []string{"hds"},
	}
	kwNodeArrayHDSName = keywords.Keyword{
		Option:  "name",
		Group:   nodeGroupIdentity.ID,
		Example: "HUSVM.1234",
		Section: "array",
		Text:    keywords.NewText(fs, "text/kw/node/array.hds.name"),
		Types:   []string{"hds"},
	}
	kwNodeArrayHDSURL = keywords.Keyword{
		Example:  "https://hdsmanager/",
		Option:   "url",
		Group:    nodeGroupEndpoint.ID,
		Required: true,
		Section:  "array",
		Text:     keywords.NewText(fs, "text/kw/node/array.hds.url"),
		Types:    []string{"hds"},
	}
	kwNodeArrayHP3PARMethod = keywords.Keyword{
		Candidates: []string{"cli", "ssh"},
		Default:    "ssh",
		Example:    "ssh",
		Option:     "method",
		Group:      nodeGroupEndpoint.ID,
		Section:    "array",
		Text:       keywords.NewText(fs, "text/kw/node/array.hp3par.method"),
		Types:      []string{"hp3par"},
		Validate:   validateHP3PARMethod,
	}
	kwNodeArrayHP3PARManager = keywords.Keyword{
		DefaultText: keywords.NewText(fs, "text/kw/node/array.hp3par.manager.default"),
		Example:     "mymanager.mycorp",
		Option:      "manager",
		Group:       nodeGroupEndpoint.ID,
		Section:     "array",
		Text:        keywords.NewText(fs, "text/kw/node/array.hp3par.manager"),
		Types:       []string{"hp3par"},
	}
	kwNodeArrayHP3PARKey = keywords.Keyword{
		Example: "/path/to/key",
		Option:  "key",
		Group:   nodeGroupCredentials.ID,
		Section: "array",
		Text:    keywords.NewText(fs, "text/kw/node/array.hp3par.key"),
		Types:   []string{"hp3par"},
	}
	kwNodeArrayHP3PARPwf = keywords.Keyword{
		Example: "/path/to/pwf",
		Option:  "pwf",
		Group:   nodeGroupCredentials.ID,
		Section: "array",
		Text:    keywords.NewText(fs, "text/kw/node/array.hp3par.pwf"),
		Types:   []string{"hp3par"},
	}
	kwNodeArrayHP3PARCLI = keywords.Keyword{
		Default: "3parcli",
		Example: "/path/to/pwf",
		Option:  "cli",
		Group:   nodeGroupTools.ID,
		Section: "array",
		Text:    keywords.NewText(fs, "text/kw/node/array.hp3par.cli"),
		Types:   []string{"hp3par"},
	}

	nodeCommonKeywords = []*keywords.Keyword{
		&kwNodeComment,
		&kwNodeSecureFetch,
		&kwNodeImagePrefetch,
		&kwNodeOCI,
		&kwNodeMinAvailMem,
		&kwNodeMinAvailSwap,
		&kwNodeEnv,
		&kwNodeAllowEnvs,
		&kwNodeAIAgentURL,
		&kwNodeConsolePort,
		&kwNodeConsoleURL,
		&kwNodeSourceRules,
		&kwNodeEndpointRules,
		&kwNodeMaxParallel,
		&kwNodeMaxKeySize,
		&kwNodeMaxInstallSize,
		&kwNodeAllowedNetworks,
		&kwNodeLocCountry,
		&kwNodeLocCity,
		&kwNodeLocZIP,
		&kwNodeLocAddr,
		&kwNodeLocBuilding,
		&kwNodeLocFloor,
		&kwNodeLocRoom,
		&kwNodeLocRack,
		&kwNodeSecZone,
		&kwNodeTeamInteg,
		&kwNodeTeamSupport,
		&kwNodeAssetEnv,
		&kwNodeDBOpensvc,
		&kwNodeDBInsecure,
		&kwNodeDBCompliance,
		&kwNodeDBLog,
		&kwNodeCollector,
		&kwNodeCollectorServer,
		&kwNodeCollectorFeeder,
		&kwNodeCollectorPingInterval,
		&kwNodeCollectorStatusDelay,
		&kwNodeCollectorTimeout,
		&kwCollectorURL,
		&kwCollectorServer,
		&kwCollectorFeeder,
		&kwCollectorPingInterval,
		&kwCollectorStatusDelay,
		&kwCollectorSpeakerGracePeriod,
		&kwCollectorTimeout,
		&kwCollectorActionBatch,
		&kwCollectorActionLogTimeout,
		&kwCollectorActions,
		&kwNodeBranch,
		&kwNodeRepo,
		&kwNodeRepoPkg,
		&kwNodeRepoComp,
		&kwNodeRUser,
		&kwNodeMaintenanceGracePeriod,
		&kwNodeRejoinGracePeriod,
		&kwNodeLoadPoolInterval,
		&kwNodeReadyPeriod,
		&kwNodeSysreportSchedule,
		&kwNodeComplianceSchedule,
		&kwNodeArraySchedule,
		&kwNodeSwitchSchedule,
		&kwNodeStoreSchedule,
		&kwNodeStoreType,
		&kwNodeStoreURL,
		&kwNodeStoreHostKey,
		&kwNodeStoreSSHPrivateKey,
		&kwNodeStoreShared,
		&kwNodeStorePlakarPassphrase,
		&kwNodeStorePlakarSSHPrivateKey,
		&kwNodeStorePlakarHostKey,
		&kwNodeStorePlakarAccessKey,
		&kwNodeStorePlakarSecretKey,
		&kwNodeStorePlakarRegion,
		&kwNodeStorePlakarDisableTLS,
		&kwNodeStorePlakarToken,
		&kwNodeStorePlakarCA,
		&kwNodeStorePlakarURL,
		&kwNodeStoreKeep,
		&kwNodeUXGroupGrant,
		&kwNodeArrayXtremioName,
		&kwNodeComplianceAutoUpdate,
		&kwNodeChecksSchedule,
		&kwNodePackagesSchedule,
		&kwNodeStatsSchedule,
		&kwNodeStatsDisable,
		&kwNodeAssetSchedule,
		&kwNodeDisksSchedule,
		&kwNodeListenerCRL,
		&kwNodeListenerDNSSockUID,
		&kwNodeListenerDNSSockGID,
		&kwNodeListenerDNSAddr,
		&kwNodeListenerDNSPort,
		&kwNodeListenerDNSNotifyPort,
		&kwNodeListenerDNSUID,
		&kwNodeListenerUXOwnerGroup,
		&kwNodeListenerPublicMetrics,
		&kwNodeListenerUI,
		&kwNodeListenerVsockPort,
		&kwNodeListenerAddr,
		&kwNodeListenerPort,
		&kwNodeListenerOpenIDIssuer,
		&kwNodeListenerOpenIDClientID,
		&kwNodeListenerThrottleRate,
		&kwNodeListenerThrottleBurst,
		&kwNodeListenerThrottleExpires,
		&kwNodeListenerTLSSecs,
		&kwNodeListenerACMEPort,
		&kwNodeSyslogFacility,
		&kwNodeSyslogLevel,
		&kwNodeSyslogHost,
		&kwNodeSyslogPort,
		&kwNodeClusterDNS,
		&kwNodeClusterDNSReverse,
		&kwNodeClusterDNSZone,
		&kwNodeClusterDNSExpire,
		&kwNodeClusterDNSContact,
		&kwNodeClusterCA,
		&kwNodeClusterCert,
		&kwNodeClusterID,
		&kwNodeClusterName,
		&kwNodeClusterSecret,
		&kwNodeClusterNodes,
		&kwNodeClusterDRPNodes,
		&kwNodeClusterEnvs,
		&kwNodeClusterQuorum,
		&kwNodeSSHKey,
		&kwNodeSplitAction,
		&kwNodeArbitratorURI,
		&kwNodeArbitratorInsecure,
		&kwNodeArbitratorWeight,
		&kwNodeStonithCommand,
		&kwNodeRebootPre,
		&kwNodeRebootBlockingPre,
		&kwNodeHBType,
		&kwNodeHBUnicastAddr,
		&kwNodeHBUnicastIntf,
		&kwNodeHBUnicastPort,
		&kwNodeHBTimeout,
		&kwNodeHBInterval,
		&kwNodeHBMulticastAddr,
		&kwNodeHBMulticastIntf,
		&kwNodeHBMulticastPort,
		&kwNodeHBUnicastNodes,
		&kwNodeHBDiskDev,
		&kwNodeHBDiskMaxSlots,
		&kwNodeHBRelayInsecure,
		&kwNodeHBRelayRelay,
		&kwNodeHBRelayUsername,
		&kwNodeHBRelayPassword,
		&kwNodeCNIPlugins,
		&kwNodeCNIConfig,
		&kwNodePoolType,
		&kwNodePoolSchedule,
		&kwNodePoolMntOpt,
		&kwNodePoolShmMode,
		&kwNodePoolArray,
		&kwNodePoolRadosRBDPool,
		&kwNodePoolRadosRBDNamespace,
		&kwNodePoolRadosArray,
		&kwNodePoolLabelPrefix,
		&kwNodePoolPureDeleteNow,
		&kwNodePoolPurePod,
		&kwNodePoolPureVolumeGroup,
		&kwNodePoolHOCWWIDPrefix,
		&kwNodePoolHOCPool,
		&kwNodePoolVolumeIDRangeTo,
		&kwNodePoolHOCVSMID,
		&kwNodePoolSymmetrixSRP,
		&kwNodePoolSymmetrixSLO,
		&kwNodePoolSymmetrixSRDF,
		&kwNodePoolSymmetrixRDFG,
		&kwNodePoolDiskGroup,
		&kwNodePoolTruenasInsecureTPC,
		&kwNodePoolTruenasCompression,
		&kwNodePoolTruenasSparse,
		&kwNodePoolTruenasBlockSize,
		&kwNodePoolName,
		&kwNodePoolVGThinPool,
		&kwNodePoolDRBDAddr,
		&kwNodePoolDRBDMaxDelay,
		&kwNodePoolDRBDMaxPeers,
		&kwNodePoolDRBDNetwork,
		&kwNodePoolDRBDTemplate,
		&kwNodePoolDRBDVG,
		&kwNodePoolZpoolName,
		&kwNodePoolZpoolPool,
		&kwNodePoolZpoolPath,
		&kwNodePoolSharePath,
		&kwNodePoolDirectoryPath,
		&kwNodePoolDirectoryQuota,
		&kwNodePoolVirtualTemplate,
		&kwNodePoolVirtualVolumeEnv,
		&kwNodePoolVirtualOptionalVolumeEnv,
		&kwNodePoolVirtualCapabilities,
		&kwNodePoolLoopPath,
		&kwNodePoolHOCPoolID,
		&kwNodePoolFSType,
		&kwNodePoolLoopFSType,
		&kwNodePoolMkfsOpt,
		&kwNodePoolMkblkOpt,
		&kwNodeHookEvents,
		&kwNodeHookCommand,
		&kwNodeNetworkType,
		&kwNodeNetworkRoutedBridgeSubnet,
		&kwNodeNetworkRoutedBridgeGateway,
		&kwNodeNetworkRoutedBridgeIPsPerNode,
		&kwNodeNetworkRoutedBridgeMaskPerNode,
		&kwNodeNetworkRoutedBridgeTables,
		&kwNodeNetworkRoutedBridgeAddr,
		&kwNodeNetworkRoutedBridgeTunnel,
		&kwNodeNetworkRoutedBridgeTunnelMode,
		&kwNodeNetworkBridgeNetwork,
		&kwNodeNetworkRoutedBridgeNetwork,
		&kwNodeNetworkDev,
		&kwNodeNetworkPublic,
		&kwNodeNetworkLANNetwork,
		&kwNodeNetworkLANRanges,
		&kwNodeNetworkLANDev,
		&kwNodeNetworkLANGateway,
		&kwNodeNetworkLANModes,
		&kwNodeNetworkLANVLANTag,
		&kwNodeNetworkLANVLANMode,
		&kwNodeNetworkDNS,
		&kwNodeNetworkL2BridgePorts,
		&kwNodeNetworkL2BridgeVLAN,
		&kwNodeNetworkL2BridgeVXLANVNI,
		&kwNodeNetworkL2BridgeVXLANPort,
		&kwNodeNetworkL2BridgeVXLANAddr,
		&kwNodeNetworkL2BridgeMTU,
		&kwNodeNetworkL2BridgeSTP,
		&kwNodeNetworkL2BridgeHairpin,
		&kwNodeNetworkL2BridgeMcastSnooping,
		&kwNodeNetworkL2BridgeAgeingTime,
		&kwNodeNetworkL2BridgeMAC,
		&kwNodeSwitchType,
		&kwNodeSwitchName,
		&kwNodeSwitchMethod,
		&kwNodeSwitchUsername,
		&kwNodeSwitchPassword,
		&kwNodeSwitchKey,
		&kwNodeArrayType,
		&kwNodePoolCompression,
		&kwNodePoolTruenasDedup,
		&kwNodePoolDedup,
		&kwNodePoolAPI,
		&kwNodePoolHOCHTTPProxy,
		&kwNodePoolHOCHTTPSProxy,
		&kwNodeArrayHOCRetry,
		&kwNodeArrayHOCDelay,
		&kwNodeArrayHOCModel,
		&kwNodeArrayUsernameRequired,
		&kwNodeArrayUsername,
		&kwNodeArrayCephMonHost,
		&kwNodeArrayCephClientID,
		&kwNodeArrayCephKeyring,
		&kwNodeArrayPureClientID,
		&kwNodeArrayPureKeyID,
		&kwNodeArrayInsecure,
		&kwNodeArrayPureIssuer,
		&kwNodeArrayPureSecret,
		&kwNodeArrayPurePrivateKey,
		&kwNodeArrayPureUsername,
		&kwNodeArrayPasswordRequired,
		&kwNodeArrayPasswordOptional,
		&kwNodeArrayTimeout,
		&kwNodeArrayName,
		&kwNodeArraySymmetrixName,
		&kwNodeArraySymmetrixSymcliPath,
		&kwNodeArraySymmetrixSymcliConnect,
		&kwNodeArrayHDSBin,
		&kwNodeArrayHDSJREPath,
		&kwNodeArrayHDSName,
		&kwNodeArrayHDSURL,
		&kwNodeArrayHP3PARMethod,
		&kwNodeArrayHP3PARManager,
		&kwNodeArrayHP3PARKey,
		&kwNodeArrayHP3PARPwf,
		&kwNodeArrayHP3PARCLI,
	}
)

var NodeKeywordStore = keywords.Store(append(nodePrivateKeywords, nodeCommonKeywords...))

// validShare refuses a value that is neither a percentage nor a size, which
// would set no minimum where one was asked for.
// validMaxParallel refuses a node.max_parallel the daemon would not honor:
// below the minimum, but for 0, which is the number of cpus.
func validMaxParallel(value string) error {
	i, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return err
	}
	if i != 0 && i < MinNodeMaxParallel {
		return fmt.Errorf("%d is below the minimum of %d actions in parallel, 0 being the number of cpus", i, MinNodeMaxParallel)
	}
	if i > MaxNodeMaxParallel {
		return fmt.Errorf("%d is above the maximum of %d actions in parallel", i, MaxNodeMaxParallel)
	}
	return nil
}

// validLoadPoolInterval refuses a node.load_pool_interval below the minimum,
// 0 included, which would have the daemon load the pools without pause.
func validLoadPoolInterval(value string) error {
	return validMinDuration(value, node.MinLoadPoolInterval)
}

// validSpeakerGracePeriod refuses a collector.speaker_grace_period below the
// minimum, 0 included, which would have the nodes take the speech of a
// speaker restarting at once.
func validSpeakerGracePeriod(value string) error {
	return validMinDuration(value, collector.MinSpeakerGracePeriod)
}

// validMinDuration refuses a duration value below minimum. It reads it with
// the converter the duration keywords are read with: a number without unit
// is a number of seconds. An empty value is the default, and accepted.
func validMinDuration(value string, minimum time.Duration) error {
	if strings.TrimSpace(value) == "" {
		// unset: the default
		return nil
	}
	v, err := converters.Duration.Convert(strings.TrimSpace(value))
	if err != nil {
		return err
	}
	d, ok := v.(*time.Duration)
	if !ok || d == nil || *d < minimum {
		return fmt.Errorf("%s is below the minimum of %s", strings.TrimSpace(value), minimum)
	}
	return nil
}

// validAIAgentURL refuses an ai.agent_url om3-webapp could not call: no https
// origin.
func validAIAgentURL(value string) error {
	_, err := cluster.ParseAIAgentURL(value)
	return err
}

// validDNSPort refuses a port above 65535, which no socket binds nor
// reaches. A negative listener.dns_port serves the zones on no port.
func validDNSPort(value string) error {
	port, err := strconv.Atoi(value)
	if err != nil {
		return err
	}
	if port > 65535 {
		return fmt.Errorf("%d is not a port: above 65535", port)
	}
	return nil
}

// validDNSExpire refuses an expiry of the cluster zones out of the bounds
// a SOA holds and the nameservers keep their copy through.
func validDNSExpire(value string) error {
	v, err := converters.Duration.Convert(value)
	if err != nil {
		return err
	}
	d, ok := v.(*time.Duration)
	if !ok || d == nil {
		return nil
	}
	switch {
	case *d < cluster.DNSExpireMin:
		return fmt.Errorf("%s is below %s, a refresh and a retry of the nameservers", value, converters.FormatDuration(cluster.DNSExpireMin))
	case *d > cluster.DNSExpireMax:
		return fmt.Errorf("%s is above %ds, the largest expiry a SOA holds", value, int64(cluster.DNSExpireMax/time.Second))
	}
	return nil
}

// validDNSUID refuses a user of the nameserver of the node that is no uid:
// cast to one, it would allow another user to query the zones.
func validDNSUID(value string) error {
	uid, err := strconv.ParseUint(value, 10, 32)
	if err != nil || uid == math.MaxUint32 {
		return fmt.Errorf("%s is not a uid: from 0 to %d", value, uint32(math.MaxUint32-1))
	}
	return nil
}

// validDNSAddr refuses a link-local IPv6 address, or one with a zone, as the
// address the daemon serves the zones on: its clients carry the zone of the
// interface, which the check of their user does not resolve, so every
// transfer would be refused.
func validDNSAddr(value string) error {
	if strings.Contains(value, "%") {
		return fmt.Errorf("%s: an address with a zone is not supported", value)
	}
	if addr, err := netip.ParseAddr(value); err == nil && addr.Is6() && addr.IsLinkLocalUnicast() {
		return fmt.Errorf("%s: a link-local address is not supported", value)
	}
	return nil
}

// validDNSZone refuses a cluster zone whose name no record could be made
// under: the zone would be served with no record, not even its SOA, which
// names hostmaster.<zone>, the longest name made under the zone apart
// from the names of the objects, and ns<n>.<zone>.
func validDNSZone(value string) error {
	if err := dnsname.CheckName(value); err != nil {
		return err
	}
	if err := dnsname.CheckName("hostmaster." + value); err != nil {
		return fmt.Errorf("the names of the zone are too long: %w", err)
	}
	return nil
}

// validDNSContact refuses a contact of the cluster zones the SOA can not
// name: a mail address, its local part with no space nor special character
// of the zone files, or the mailbox written as a name.
func validDNSContact(value string) error {
	local, domain, ok := strings.Cut(value, "@")
	if !ok {
		return dnsname.CheckName(value)
	}
	if local == "" || len(local) > 63 {
		return fmt.Errorf("%s: the local part is empty or longer than 63 characters", value)
	}
	for _, r := range local {
		if r <= ' ' || r > '~' || strings.ContainsRune(`@;()"\`, r) {
			return fmt.Errorf("%s: the local part holds the character %q", value, r)
		}
	}
	if err := dnsname.CheckName(domain); err != nil {
		return fmt.Errorf("%s: %w", value, err)
	}
	return nil
}

func validShare(value string) error {
	_, err := sizeconv.ParseShare(value)
	return err
}

func (t Node) KeywordLookup(k key.T, sectionType string) *keywords.Keyword {
	return keywordLookup(NodeKeywordStore, k, naming.KindInvalid, sectionType)
}

// validateHP3PARMethod refuses the proxy method of v2, which v3 does not
// serve, naming what replaces it: the ssh method, its manager a bastion of
// the inner zone whose forced command passes on to the array only the
// commands it allows.
func validateHP3PARMethod(value string) error {
	if value == "proxy" {
		return errors.New("the proxy method of v2 is not supported: use method ssh, its manager a bastion of the zone of the array whose authorized key forces a command passing on the remote copy commands it allows, as the hp3par dmz howto of the book shows")
	}
	return nil
}
