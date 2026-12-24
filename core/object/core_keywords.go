package object

import (
	"embed"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/keyop"
	"github.com/opensvc/om3/v3/core/keywords"
	"github.com/opensvc/om3/v3/core/kwoption"
	"github.com/opensvc/om3/v3/core/manifest"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/placement"
	"github.com/opensvc/om3/v3/core/priority"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/resourceid"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/util/converters"
	"github.com/opensvc/om3/v3/util/key"
	"github.com/opensvc/om3/v3/util/pg"
)

//go:embed text
var fs embed.FS

var keywordStore = keywords.Store{
	{
		Aliases:   []string{"affinity"},
		Converter: converters.ListLowercase,
		Example:   "svc1 svc2",
		Inherit:   keywords.InheritHead,
		Kind:      naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:    "hard_affinity",
		Group:     objectGroupPlacement.ID,
		Section:   "DEFAULT",
		Text:      keywords.NewText(fs, "text/kw/core/hard_affinity"),
	},
	{
		Aliases:   []string{"anti_affinity"},
		Converter: converters.ListLowercase,
		Example:   "svc1 svc2",
		Inherit:   keywords.InheritHead,
		Kind:      naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:    "hard_anti_affinity",
		Group:     objectGroupPlacement.ID,
		Section:   "DEFAULT",
		Text:      keywords.NewText(fs, "text/kw/core/hard_anti_affinity"),
	},
	{
		Converter: converters.ListLowercase,
		Example:   "svc1 svc2",
		Inherit:   keywords.InheritHead,
		Kind:      naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:    "soft_affinity",
		Group:     objectGroupPlacement.ID,
		Section:   "DEFAULT",
		Text:      keywords.NewText(fs, "text/kw/core/soft_affinity"),
	},
	{
		Converter: converters.ListLowercase,
		Example:   "svc1 svc2",
		Inherit:   keywords.InheritHead,
		Kind:      naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:    "soft_anti_affinity",
		Group:     objectGroupPlacement.ID,
		Section:   "DEFAULT",
		Text:      keywords.NewText(fs, "text/kw/core/soft_anti_affinity"),
	},
	{
		DefaultText: keywords.NewText(fs, "text/kw/core/id.default"),
		Option:      "id",
		Group:       objectGroupIdentity.ID,
		Recorded:    true,
		Section:     "DEFAULT",
		Scopable:    false,
		Text:        keywords.NewText(fs, "text/kw/core/id"),
	},
	{
		Option: "comment",
		Group:  objectGroupIdentity.ID,
		Text:   keywords.NewText(fs, "text/kw/core/comment"),
	},
	{
		Converter: converters.Bool,
		Kind:      naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:    "disable",
		Group:     objectGroupActions.ID,
		Scopable:  true,
		Section:   "DEFAULT",
		Text:      keywords.NewText(fs, "text/kw/core/disable"),
	},
	{
		Converter: converters.Bool,
		Default:   "true",
		Kind:      naming.NewKinds(naming.KindSvc, naming.KindVol, naming.KindNscfg),
		Option:    "create_pg",
		Group:     objectGroupPG.ID,
		Scopable:  true,
		Section:   "DEFAULT",
		Text:      keywords.NewText(fs, "text/kw/core/create_pg"),
	},
	{
		Attr:     "PG.Cpus",
		Depends:  keyop.ParseList("create_pg=true"),
		Example:  "0-2",
		Inherit:  keywords.InheritLeaf,
		Kind:     naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:   "pg_cpus",
		Group:    objectGroupPG.ID,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/core/pg_cpus"),
		Validate: pg.ValidCPUs,
	},
	{
		Attr:     "PG.Mems",
		Example:  "0-2",
		Inherit:  keywords.InheritLeaf,
		Kind:     naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:   "pg_mems",
		Group:    objectGroupPG.ID,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/core/pg_mems"),
		Validate: pg.ValidCPUs,
	},
	{
		Attr:      "PG.CpuShares",
		Converter: converters.Size,
		Example:   "512",
		Inherit:   keywords.InheritLeaf,
		Kind:      naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:    "pg_cpu_shares",
		Group:     objectGroupPG.ID,
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/core/pg_cpu_shares"),
		Validate:  pg.ValidSize,
	},
	{
		Attr:     "PG.CpuQuota",
		Example:  "50%@all",
		Inherit:  keywords.InheritLeaf,
		Kind:     naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:   "pg_cpu_quota",
		Group:    objectGroupPG.ID,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/core/pg_cpu_quota"),
		Validate: pg.ValidCPUQuota,
	},
	{
		Attr:     "PG.MemOOMControl",
		Example:  "1",
		Inherit:  keywords.InheritLeaf,
		Kind:     naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:   "pg_mem_oom_control",
		Group:    objectGroupPG.ID,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/core/pg_mem_oom_control"),
		Validate: pg.ValidMemOOMControl,
	},
	{
		Attr:      "PG.MemLimit",
		Converter: converters.Size,
		Example:   "512m",
		Inherit:   keywords.InheritLeaf,
		Kind:      naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:    "pg_mem_limit",
		Group:     objectGroupPG.ID,
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/core/pg_mem_limit"),
		Validate:  pg.ValidSize,
	},
	{
		Attr:      "PG.VMemLimit",
		Converter: converters.Size,
		Example:   "1g",
		Inherit:   keywords.InheritLeaf,
		Kind:      naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:    "pg_vmem_limit",
		Group:     objectGroupPG.ID,
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/core/pg_vmem_limit"),
		Validate:  pg.ValidSize,
	},
	{
		Attr:     "PG.MemSwappiness",
		Example:  "40",
		Inherit:  keywords.InheritLeaf,
		Kind:     naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:   "pg_mem_swappiness",
		Group:    objectGroupPG.ID,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/core/pg_mem_swappiness"),
		Validate: pg.ValidMemSwappiness,
	},
	{
		Attr:     "PG.BlkioWeight",
		Example:  "50",
		Inherit:  keywords.InheritLeaf,
		Kind:     naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:   "pg_blkio_weight",
		Group:    objectGroupPG.ID,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/core/pg_blkio_weight"),
		Validate: pg.ValidBlkioWeight,
	},
	{
		Attr:     "PG.CPUBurst",
		Example:  "20%",
		Inherit:  keywords.InheritLeaf,
		Kind:     naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:   "pg_cpu_burst",
		Group:    objectGroupPG.ID,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/core/pg_cpu_burst"),
		Validate: pg.ValidCPUQuota,
	},
	{
		Attr:      "PG.MemHigh",
		Converter: converters.Size,
		Example:   "384m",
		Inherit:   keywords.InheritLeaf,
		Kind:      naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:    "pg_mem_high",
		Group:     objectGroupPG.ID,
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/core/pg_mem_high"),
		Validate:  pg.ValidSize,
	},
	{
		Attr:     "PG.PidsMax",
		Example:  "512",
		Inherit:  keywords.InheritLeaf,
		Kind:     naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:   "pg_pids_max",
		Group:    objectGroupPG.ID,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/core/pg_pids_max"),
		Validate: pg.ValidPidsMax,
	},
	// The pg keywords of a namespace are not the pg keywords of an object.
	// They cap the slice every object of the namespace runs under, so they
	// ration the node between namespaces, and the policy asks for the
	// squatter grant to set them.
	//
	// They name DEFAULT, where the object ones name no section at all: a
	// resource of an object carries its own cgroup settings, and a namespace
	// has no resources to carry any.
	{
		Attr:     "PG.Cpus",
		Depends:  keyop.ParseList("create_pg=true"),
		Example:  "0-2",
		Inherit:  keywords.InheritLeaf,
		Kind:     naming.NewKinds(naming.KindNscfg),
		Section:  "DEFAULT",
		Option:   "pg_cpus",
		Group:    objectGroupPG.ID,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/core/pg_cpus.nscfg"),
		Validate: pg.ValidCPUs,
	},
	{
		Attr:     "PG.Mems",
		Example:  "0-2",
		Inherit:  keywords.InheritLeaf,
		Kind:     naming.NewKinds(naming.KindNscfg),
		Section:  "DEFAULT",
		Option:   "pg_mems",
		Group:    objectGroupPG.ID,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/core/pg_mems.nscfg"),
		Validate: pg.ValidCPUs,
	},
	{
		Attr:      "PG.CpuShares",
		Converter: converters.Size,
		Example:   "512",
		Inherit:   keywords.InheritLeaf,
		Kind:      naming.NewKinds(naming.KindNscfg),
		Section:   "DEFAULT",
		Option:    "pg_cpu_shares",
		Group:     objectGroupPG.ID,
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/core/pg_cpu_shares.nscfg"),
		Validate:  pg.ValidSize,
	},
	{
		Attr:     "PG.CpuQuota",
		Example:  "50%@all",
		Inherit:  keywords.InheritLeaf,
		Kind:     naming.NewKinds(naming.KindNscfg),
		Section:  "DEFAULT",
		Option:   "pg_cpu_quota",
		Group:    objectGroupPG.ID,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/core/pg_cpu_quota.nscfg"),
		Validate: pg.ValidCPUQuota,
	},
	{
		Attr:     "PG.MemOOMControl",
		Example:  "1",
		Inherit:  keywords.InheritLeaf,
		Kind:     naming.NewKinds(naming.KindNscfg),
		Section:  "DEFAULT",
		Option:   "pg_mem_oom_control",
		Group:    objectGroupPG.ID,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/core/pg_mem_oom_control.nscfg"),
		Validate: pg.ValidMemOOMControl,
	},
	{
		Attr:      "PG.MemLimit",
		Converter: converters.Size,
		Example:   "512m",
		Inherit:   keywords.InheritLeaf,
		Kind:      naming.NewKinds(naming.KindNscfg),
		Section:   "DEFAULT",
		Option:    "pg_mem_limit",
		Group:     objectGroupPG.ID,
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/core/pg_mem_limit.nscfg"),
		Validate:  pg.ValidSize,
	},
	{
		Attr:      "PG.VMemLimit",
		Converter: converters.Size,
		Example:   "1g",
		Inherit:   keywords.InheritLeaf,
		Kind:      naming.NewKinds(naming.KindNscfg),
		Section:   "DEFAULT",
		Option:    "pg_vmem_limit",
		Group:     objectGroupPG.ID,
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/core/pg_vmem_limit.nscfg"),
		Validate:  pg.ValidSize,
	},
	{
		Attr:     "PG.MemSwappiness",
		Example:  "40",
		Inherit:  keywords.InheritLeaf,
		Kind:     naming.NewKinds(naming.KindNscfg),
		Section:  "DEFAULT",
		Option:   "pg_mem_swappiness",
		Group:    objectGroupPG.ID,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/core/pg_mem_swappiness.nscfg"),
		Validate: pg.ValidMemSwappiness,
	},
	{
		Attr:     "PG.BlkioWeight",
		Example:  "50",
		Inherit:  keywords.InheritLeaf,
		Kind:     naming.NewKinds(naming.KindNscfg),
		Section:  "DEFAULT",
		Option:   "pg_blkio_weight",
		Group:    objectGroupPG.ID,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/core/pg_blkio_weight.nscfg"),
		Validate: pg.ValidBlkioWeight,
	},
	{
		Attr:     "PG.CPUBurst",
		Example:  "20%",
		Inherit:  keywords.InheritLeaf,
		Kind:     naming.NewKinds(naming.KindNscfg),
		Section:  "DEFAULT",
		Option:   "pg_cpu_burst",
		Group:    objectGroupPG.ID,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/core/pg_cpu_burst.nscfg"),
		Validate: pg.ValidCPUQuota,
	},
	{
		Attr:      "PG.MemHigh",
		Converter: converters.Size,
		Example:   "3g",
		Inherit:   keywords.InheritLeaf,
		Kind:      naming.NewKinds(naming.KindNscfg),
		Section:   "DEFAULT",
		Option:    "pg_mem_high",
		Group:     objectGroupPG.ID,
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/core/pg_mem_high.nscfg"),
		Validate:  pg.ValidSize,
	},
	{
		Attr:     "PG.PidsMax",
		Example:  "4096",
		Inherit:  keywords.InheritLeaf,
		Kind:     naming.NewKinds(naming.KindNscfg),
		Section:  "DEFAULT",
		Option:   "pg_pids_max",
		Group:    objectGroupPG.ID,
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/core/pg_pids_max.nscfg"),
		Validate: pg.ValidPidsMax,
	},
	{
		Converter: converters.List,
		Example:   "web-ns1",
		Kind:      naming.NewKinds(naming.KindNscfg),
		Section:   "DEFAULT",
		Option:    "rootless_users",
		Group:     objectGroupRootless.ID,
		Text:      keywords.NewText(fs, "text/kw/core/rootless_users.nscfg"),
	},
	{
		Converter: converters.List,
		Example:   "web-ns1",
		Kind:      naming.NewKinds(naming.KindNscfg),
		Section:   "DEFAULT",
		Option:    "rootless_groups",
		Group:     objectGroupRootless.ID,
		Text:      keywords.NewText(fs, "text/kw/core/rootless_groups.nscfg"),
	},
	{
		Converter: converters.Duration,
		Kind:      naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:    "stat_timeout",
		Group:     objectGroupTimeouts.ID,
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/core/stat_timeout"),
	},
	{
		Converter:   xconfig.NodesConverter,
		DefaultText: keywords.NewText(fs, "text/kw/core/nodes.default"),
		Example:     "n1 n*",
		Inherit:     keywords.InheritHead,
		Kind:        naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:      "nodes",
		Group:       objectGroupNodes.ID,
		Scopable:    true,
		Section:     "DEFAULT",
		Text:        keywords.NewText(fs, "text/kw/core/nodes"),
	},
	{
		Converter: xconfig.NodesConverter,
		Default:   "*",
		Inherit:   keywords.InheritHead,
		Kind:      naming.NewKinds(naming.KindCfg, naming.KindSec, naming.KindUsr, naming.KindNscfg, naming.KindRegistry, naming.KindStore, naming.KindNetwork, naming.KindArray, naming.KindPool, naming.KindSwitch),
		Option:    "nodes",
		Group:     objectGroupNodes.ID,
		Scopable:  true,
		Section:   "DEFAULT",
		Text:      keywords.NewText(fs, "text/kw/core/nodes"),
	},
	{
		Converter: xconfig.PeersConverter,
		Example:   "n1 n2",
		Inherit:   keywords.InheritHead,
		Option:    "drpnodes",
		Group:     objectGroupNodes.ID,
		Scopable:  true,
		Section:   "DEFAULT",
		Text:      keywords.NewText(fs, "text/kw/core/drpnodes"),
	},
	{
		Converter: converters.List,
		Example:   "n1 n2",
		Inherit:   keywords.InheritHead,
		Kind:      naming.NewKinds(naming.KindSvc),
		Option:    "encapnodes",
		Group:     objectGroupNodes.ID,
		Section:   "DEFAULT",
		Text:      keywords.NewText(fs, "text/kw/core/encapnodes"),
	},
	{
		Candidates: []string{
			string(instance.MonitorActionCrash),
			string(instance.MonitorActionFreezeStop),
			string(instance.MonitorActionNone),
			string(instance.MonitorActionReboot),
			string(instance.MonitorActionSwitch),
		},
		Converter: converters.List,
		Default:   string(instance.MonitorActionNone),
		Kind:      naming.NewKinds(naming.KindSvc, naming.KindVol),
		Example:   string(instance.MonitorActionReboot),
		Inherit:   keywords.InheritHead,
		Option:    "monitor_action",
		Group:     objectGroupHA.ID,
		Scopable:  true,
		Section:   "DEFAULT",
		Text:      keywords.NewText(fs, "text/kw/core/monitor_action"),
	},
	{
		Example:  "/bin/true",
		Inherit:  keywords.InheritHead,
		Kind:     naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:   "pre_monitor_action",
		Group:    objectGroupHA.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/pre_monitor_action"),
	},

	{
		Default: "default",
		Option:  "app",
		Group:   objectGroupIdentity.ID,
		Section: "DEFAULT",
		Text:    keywords.NewText(fs, "text/kw/core/app"),
	},
	{
		Aliases:     []string{"service_type"},
		DefaultText: keywords.NewText(fs, "text/kw/core/env.default"),
		Inherit:     keywords.InheritHead,
		Option:      "env",
		Group:       objectGroupIdentity.ID,
		Section:     "DEFAULT",
		Text:        keywords.NewText(fs, "text/kw/core/env"),
	},
	{
		Converter: converters.Bool,
		Default:   "false",
		Depends:   keyop.ParseList("topology=failover"),
		Inherit:   keywords.InheritHead,
		Kind:      naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:    "stonith",
		Group:     objectGroupHA.ID,
		Section:   "DEFAULT",
		Text:      keywords.NewText(fs, "text/kw/core/stonith"),
	},
	{
		Candidates: placement.PolicyNames(),
		Default:    "nodes order",
		Inherit:    keywords.InheritHead,
		Kind:       naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:     "placement",
		Group:      objectGroupPlacement.ID,
		Scopable:   false,
		Section:    "DEFAULT",
		Text:       keywords.NewText(fs, "text/kw/core/placement"),
	},
	{
		Aliases:    []string{"cluster_type"},
		Candidates: []string{"failover", "flex"},
		Default:    "failover",
		Inherit:    keywords.InheritHead,
		Kind:       naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:     "topology",
		Group:      objectGroupTopology.ID,
		Scopable:   false,
		Section:    "DEFAULT",
		Text:       keywords.NewText(fs, "text/kw/core/topology"),
	},
	{
		Converter:   converters.ListLowercase,
		DefaultText: keywords.NewText(fs, "text/kw/core/flex_primary.default"),
		Depends:     keyop.ParseList("topology=flex"),
		Inherit:     keywords.InheritHead,
		Kind:        naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:      "flex_primary",
		Group:       objectGroupTopology.ID,
		Scopable:    true,
		Section:     "DEFAULT",
		Text:        keywords.NewText(fs, "text/kw/core/flex_primary"),
	},
	{
		Converter: converters.Bool,
		Default:   "true",
		Kind:      naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:    "shared",
		Group:     objectGroupDeployment.ID,
		Scopable:  true,
		Section:   "DEFAULT",
		Text:      keywords.NewText(fs, "text/kw/core/shared"),
	},
	{
		Aliases:   []string{"flex_min_nodes"},
		Converter: converters.Int,
		Default:   "1",
		Depends:   keyop.ParseList("topology=flex"),
		Inherit:   keywords.InheritHead,
		Kind:      naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:    "flex_min",
		Group:     objectGroupTopology.ID,
		Section:   "DEFAULT",
		Text:      keywords.NewText(fs, "text/kw/core/flex_min"),
	},
	{
		Aliases:     []string{"flex_max_nodes"},
		Converter:   converters.Int,
		Default:     "{#nodes}",
		DefaultText: keywords.NewText(fs, "text/kw/core/flex_max.default"),
		Depends:     keyop.ParseList("topology=flex"),
		Inherit:     keywords.InheritHead,
		Kind:        naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:      "flex_max",
		Group:       objectGroupTopology.ID,
		Section:     "DEFAULT",
		Text:        keywords.NewText(fs, "text/kw/core/flex_max"),
	},
	{
		Converter:   converters.Int,
		Default:     "{flex_min}",
		DefaultText: keywords.NewText(fs, "text/kw/core/flex_target.default"),
		Depends:     keyop.ParseList("topology=flex"),
		Inherit:     keywords.InheritHead,
		Kind:        naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:      "flex_target",
		Group:       objectGroupTopology.ID,
		Section:     "DEFAULT",
		Text:        keywords.NewText(fs, "text/kw/core/flex_target"),
	},
	{
		Converter: converters.ListLowercase,
		Inherit:   keywords.InheritHead,
		Kind:      naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:    "parents",
		Group:     objectGroupDependencies.ID,
		Section:   "DEFAULT",
		Text:      keywords.NewText(fs, "text/kw/core/parents"),
	},
	{
		Converter: converters.ListLowercase,
		Inherit:   keywords.InheritHead,
		Kind:      naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:    "children",
		Group:     objectGroupDependencies.ID,
		Section:   "DEFAULT",
		Text:      keywords.NewText(fs, "text/kw/core/children"),
	},
	{
		Candidates: []string{"no", "ha", "start"},
		Default:    "no",
		Inherit:    keywords.InheritHead,
		Kind:       naming.NewKinds(naming.KindSvc),
		Option:     "orchestrate",
		Group:      objectGroupOrchestration.ID,
		Section:    "DEFAULT",
		Text:       keywords.NewText(fs, "text/kw/core/orchestrate"),
	},
	{
		Converter: converters.Int,
		Default:   fmt.Sprint(priority.Default),
		Inherit:   keywords.InheritHead,
		Kind:      naming.NewKinds(naming.KindSvc),
		Option:    "priority",
		Group:     objectGroupOrchestration.ID,
		Scopable:  false,
		Section:   "DEFAULT",
		Text:      keywords.NewText(fs, "text/kw/core/priority"),
	},
	{
		Converter: converters.Bool,
		Kind:      naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:    "parallel",
		Group:     objectGroupActions.ID,
		Scopable:  true,
		Section:   "subset",
		Text:      keywords.NewText(fs, "text/kw/core/parallel"),
	},

	// DataStores
	{
		Converter: converters.List,
		Default:   "{namespace}",
		Example:   "ns1 ns2",
		Kind:      naming.NewKinds(naming.KindSec, naming.KindCfg),
		Option:    "share",
		Group:     objectGroupSharing.ID,
		Scopable:  false,
		Section:   "DEFAULT",
		Text:      keywords.NewText(fs, "text/kw/core/share"),
	},

	// Users
	{
		Converter: converters.List,
		Default:   "{namespace}",
		Example:   "ns1 ns2",
		Kind:      naming.NewKinds(naming.KindUsr),
		Option:    "share",
		Group:     objectGroupSharing.ID,
		Scopable:  false,
		Section:   "DEFAULT",
		Text:      keywords.NewText(fs, "text/kw/core/usr.share"),
	},

	// Namespaces
	{
		Example:  "allow address 10.20.0.0/24 for sftp deny any",
		Kind:     naming.NewKinds(naming.KindNscfg),
		Option:   "endpoint_rules",
		Group:    objectGroupSharing.ID,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/nscfg.endpoint_rules"),
		Validate: validEndpointRules,
	},

	// Stores
	{
		Converter: converters.List,
		Default:   "{namespace}",
		Example:   "ns1 ns2",
		Kind:      naming.NewKinds(naming.KindStore),
		Option:    "share",
		Group:     objectGroupSharing.ID,
		Scopable:  false,
		Section:   "DEFAULT",
		Text:      keywords.NewText(fs, "text/kw/core/store.share"),
	},

	// Networks
	{
		Converter: converters.List,
		Default:   "{namespace}",
		Example:   "ns1 ns2",
		Kind:      naming.NewKinds(naming.KindNetwork),
		Option:    "share",
		Group:     objectGroupSharing.ID,
		Scopable:  false,
		Section:   "DEFAULT",
		Text:      keywords.NewText(fs, "text/kw/core/network.share"),
	},

	// Arrays and pools
	{
		Converter: converters.List,
		Default:   "{namespace}",
		Example:   "ns1 ns2",
		Kind:      naming.NewKinds(naming.KindArray),
		Option:    "share",
		Group:     objectGroupSharing.ID,
		Scopable:  false,
		Section:   "DEFAULT",
		Text:      keywords.NewText(fs, "text/kw/core/array.share"),
	},
	{
		Converter: converters.List,
		Default:   "{namespace}",
		Example:   "ns1 ns2",
		Kind:      naming.NewKinds(naming.KindPool),
		Option:    "share",
		Group:     objectGroupSharing.ID,
		Scopable:  false,
		Section:   "DEFAULT",
		Text:      keywords.NewText(fs, "text/kw/core/pool.share"),
	},

	// Registries
	{
		Example:  "registry.example.com:5000",
		Kind:     naming.NewKinds(naming.KindRegistry),
		Option:   "server",
		Group:    objectGroupRegistry.ID,
		Required: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/registry.server"),
		Validate: validRegistryServer,
	},
	{
		Example: "puller",
		Kind:    naming.NewKinds(naming.KindRegistry),
		Option:  "username",
		Group:   objectGroupRegistry.ID,
		Section: "DEFAULT",
		Text:    keywords.NewText(fs, "text/kw/core/registry.username"),
	},
	{
		Converter: converters.List,
		Default:   "{namespace}",
		Example:   "ns1 ns2",
		Kind:      naming.NewKinds(naming.KindRegistry),
		Option:    "share",
		Group:     objectGroupSharing.ID,
		Scopable:  false,
		Section:   "DEFAULT",
		Text:      keywords.NewText(fs, "text/kw/core/registry.share"),
	},

	// Secrets
	{
		Example:  "test.opensvc.com",
		Kind:     naming.NewKinds(naming.KindSec),
		Option:   "cn",
		Group:    objectGroupSubject.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/cn"),
	},
	{
		// The api authenticates a client certificate as the user named
		// by its common name, so the certificate of a usr object is
		// worth nothing unless this is the name of that object.
		Default:  "{name}",
		Example:  "usr1",
		Kind:     naming.NewKinds(naming.KindUsr),
		Option:   "cn",
		Group:    objectGroupSubject.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/cn.usr"),
	},
	{
		Example:  "FR",
		Kind:     naming.NewKinds(naming.KindSec, naming.KindUsr),
		Option:   "c",
		Group:    objectGroupSubject.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/c"),
	},
	{
		Section:  "DEFAULT",
		Option:   "st",
		Group:    objectGroupSubject.ID,
		Scopable: true,
		Example:  "Oise",
		Kind:     naming.NewKinds(naming.KindSec, naming.KindUsr),
		Text:     keywords.NewText(fs, "text/kw/core/st"),
	},
	{
		Example:  "Gouvieux",
		Kind:     naming.NewKinds(naming.KindSec, naming.KindUsr),
		Option:   "l",
		Group:    objectGroupSubject.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/l"),
	},
	{
		Example:  "OpenSVC",
		Kind:     naming.NewKinds(naming.KindSec, naming.KindUsr),
		Option:   "o",
		Group:    objectGroupSubject.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/o"),
	},
	{
		Example:  "Lab",
		Kind:     naming.NewKinds(naming.KindSec, naming.KindUsr),
		Option:   "ou",
		Group:    objectGroupSubject.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/ou"),
	},
	{
		Example:  "test@opensvc.com",
		Kind:     naming.NewKinds(naming.KindSec, naming.KindUsr),
		Option:   "email",
		Group:    objectGroupSubject.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/email"),
	},
	{
		Converter: converters.List,
		Example:   "www.opensvc.com opensvc.com",
		Kind:      naming.NewKinds(naming.KindSec, naming.KindUsr),
		Option:    "alt_names",
		Group:     objectGroupSubject.ID,
		Scopable:  true,
		Section:   "DEFAULT",
		Text:      keywords.NewText(fs, "text/kw/core/alt_names"),
	},
	{
		Example: "letsencrypt",
		Kind:    naming.NewKinds(naming.KindSec),
		Option:  "directory",
		Group:   objectGroupACME.ID,
		Section: "acme",
		Text:    keywords.NewText(fs, "text/kw/core/acme.directory"),
	},
	{
		Example:  "/srv/web-cfg.ns1.vol.cluster1/acme-challenges",
		Kind:     naming.NewKinds(naming.KindSec),
		Option:   "webroot",
		Group:    objectGroupACME.ID,
		Scopable: true,
		Section:  "acme",
		Text:     keywords.NewText(fs, "text/kw/core/acme.webroot"),
	},
	{
		Converter: converters.Duration,
		Default:   "30d",
		Example:   "20d",
		Kind:      naming.NewKinds(naming.KindSec),
		Option:    "renew_before",
		Group:     objectGroupACME.ID,
		Section:   "acme",
		Text:      keywords.NewText(fs, "text/kw/core/acme.renew_before"),
	},
	{
		Converter: converters.Size,
		Default:   "4kib",
		Example:   "8192",
		Kind:      naming.NewKinds(naming.KindSec, naming.KindUsr),
		Option:    "bits",
		Group:     objectGroupCertificate.ID,
		Scopable:  true,
		Section:   "DEFAULT",
		Text:      keywords.NewText(fs, "text/kw/core/bits"),
	},

	// Usr
	{
		Converter: converters.ListLowercase,
		Example:   "admin:test* guest:*",
		Inherit:   keywords.InheritHead,
		Kind:      naming.NewKinds(naming.KindUsr),
		Option:    "grant",
		Group:     objectGroupGrants.ID,
		Scopable:  true,
		Section:   "DEFAULT",
		Text:      keywords.NewText(fs, "text/kw/core/grant"),
	},
	{
		Converter: converters.List,
		Example:   "alice 1001",
		Kind:      naming.NewKinds(naming.KindUsr),
		Option:    "uxuser",
		Group:     objectGroupGrants.ID,
		Scopable:  true,
		Section:   "DEFAULT",
		Text:      keywords.NewText(fs, "text/kw/core/uxuser"),
	},
	{
		Converter: converters.Bool,
		Default:   "true",
		Kind:      naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:    "rollback",
		Group:     objectGroupActions.ID,
		Scopable:  true,
		Section:   "DEFAULT",
		Text:      keywords.NewText(fs, "text/kw/core/rollback"),
	},
	{
		Converter: converters.Duration,
		Default:   "1y",
		Example:   "10y",
		Kind:      naming.NewKinds(naming.KindSec, naming.KindUsr),
		Option:    "validity",
		Group:     objectGroupCertificate.ID,
		Scopable:  true,
		Section:   "DEFAULT",
		Text:      keywords.NewText(fs, "text/kw/core/validity"),
	},
	{
		Example:  "ca",
		Kind:     naming.NewKinds(naming.KindSec),
		Option:   "ca",
		Group:    objectGroupCertificate.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/ca"),
	},
	{
		// Unset, the certificate is self signed, and the listener
		// refuses it. The cluster ca is the one it verifies client
		// certificates against, and the only signer that makes a usr
		// certificate usable.
		Default:  naming.SecCa.String(),
		Example:  "ca",
		Kind:     naming.NewKinds(naming.KindUsr),
		Option:   "ca",
		Group:    objectGroupCertificate.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/ca.usr"),
	},
	{
		Candidates: []string{"cpu", "memory", "network", "pool"},
		Example:    "pool",
		Kind:       naming.NewKinds(naming.KindNscfg),
		Option:     "type",
		Group:      objectGroupClaim.ID,
		Required:   true,
		Section:    "claim",
		Text:       keywords.NewText(fs, "text/kw/core/claim.type"),
	},
	{
		Example:  "rpo0",
		Kind:     naming.NewKinds(naming.KindNscfg),
		Option:   "name",
		Group:    objectGroupClaim.ID,
		Required: true,
		Scopable: true,
		Section:  "claim",
		Text:     keywords.NewText(fs, "text/kw/core/claim.name"),
		Types:    []string{"network", "pool"},
	},
	{
		Converter: converters.Size,
		Example:   "200m",
		Kind:      naming.NewKinds(naming.KindNscfg),
		Option:    "limit",
		Group:     objectGroupClaim.ID,
		Scopable:  true,
		Section:   "claim",
		Text:      keywords.NewText(fs, "text/kw/core/claim.limit.pool"),
		Types:     []string{"pool"},
	},
	{
		Converter: converters.Int,
		Example:   "10",
		Kind:      naming.NewKinds(naming.KindNscfg),
		Option:    "limit",
		Group:     objectGroupClaim.ID,
		Scopable:  true,
		Section:   "claim",
		Text:      keywords.NewText(fs, "text/kw/core/claim.limit.network"),
		Types:     []string{"network"},
	},
	{
		Example: "800%",
		Kind:    naming.NewKinds(naming.KindNscfg),
		Option:  "limit",
		Group:   objectGroupClaim.ID,
		Section: "claim",
		Text:    keywords.NewText(fs, "text/kw/core/claim.limit.cpu"),
		Types:   []string{"cpu"},
	},
	{
		Converter: converters.Size,
		Example:   "16g",
		Kind:      naming.NewKinds(naming.KindNscfg),
		Option:    "limit",
		Group:     objectGroupClaim.ID,
		Section:   "claim",
		Text:      keywords.NewText(fs, "text/kw/core/claim.limit.memory"),
		Types:     []string{"memory"},
	},
	{
		Example: "50%",
		Kind:    naming.NewKinds(naming.KindNscfg),
		Option:  "default",
		Group:   objectGroupClaim.ID,
		Section: "claim",
		Text:    keywords.NewText(fs, "text/kw/core/claim.default.cpu"),
		Types:   []string{"cpu"},
	},
	{
		Converter: converters.Size,
		Example:   "512m",
		Kind:      naming.NewKinds(naming.KindNscfg),
		Option:    "default",
		Group:     objectGroupClaim.ID,
		Section:   "claim",
		Text:      keywords.NewText(fs, "text/kw/core/claim.default.memory"),
		Types:     []string{"memory"},
	},
	{
		Aliases:  []string{kwoption.ScheduleInfoAlias},
		Default:  "@60m",
		Kind:     naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:   kwoption.ScheduleInfo,
		Group:    objectGroupScheduling.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/info_schedule"),
	},
	{
		Default:  "@1m",
		Kind:     naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:   kwoption.ScheduleMonitor,
		Group:    objectGroupScheduling.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/monitor_schedule"),
	},
	{
		Default:  "@10m",
		Kind:     naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:   kwoption.ScheduleStatus,
		Group:    objectGroupScheduling.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/status_schedule"),
	},
	{
		Default:  "~00:00-06:00",
		Kind:     naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:   kwoption.ScheduleCompliance,
		Group:    objectGroupScheduling.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/comp_schedule"),
	},
	{
		Default:  "04:00-06:00",
		Kind:     naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:   "sync_schedule",
		Group:    objectGroupScheduling.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/sync_schedule"),
	},
	{
		Kind:     naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:   "run_schedule",
		Group:    objectGroupScheduling.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/run_schedule"),
	},
	{
		Attr:      "Timeout",
		Converter: converters.Duration,
		Default:   "1h",
		Example:   "2h",
		Kind:      naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:    "timeout",
		Group:     objectGroupTimeouts.ID,
		Section:   "DEFAULT",
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/core/timeout"),
	},
	{
		Attr:      "StatusTimeout",
		Converter: converters.Duration,
		Default:   "5m",
		Example:   "10m",
		Kind:      naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:    "status_timeout",
		Group:     objectGroupTimeouts.ID,
		Section:   "DEFAULT",
		Scopable:  true,
		Since:     "v3.0.4",
		Text:      keywords.NewText(fs, "text/kw/core/status_timeout"),
	},
	{
		Attr:      "PostActionStatusTimeout",
		Converter: converters.Duration,
		Default:   "1m",
		Example:   "10s",
		Kind:      naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:    "post_action_status_timeout",
		Group:     objectGroupTimeouts.ID,
		Section:   "DEFAULT",
		Scopable:  true,
		Since:     "v3.0.4",
		Text:      keywords.NewText(fs, "text/kw/core/post_action_status_timeout"),
	},
	{
		Attr:      "StartTimeout",
		Converter: converters.Duration,
		Example:   "1m30s",
		Kind:      naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:    "start_timeout",
		Group:     objectGroupTimeouts.ID,
		Section:   "DEFAULT",
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/core/start_timeout"),
	},
	{
		Attr:      "StopTimeout",
		Converter: converters.Duration,
		Example:   "1m30s",
		Kind:      naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:    "stop_timeout",
		Group:     objectGroupTimeouts.ID,
		Section:   "DEFAULT",
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/core/stop_timeout"),
	},
	{
		Attr:      "Provision",
		Converter: converters.Bool,
		Default:   "true",
		Kind:      naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:    "provision",
		Group:     objectGroupDeployment.ID,
		Section:   "DEFAULT",
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/core/provision"),
	},
	{
		Example: "store1 ns1/svc/svc1 7c0e41d2-9a1b-4c3d-8e5f-0a1b2c3d4e5f",
		Kind:    naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:  "restore_from",
		Group:   objectGroupDeployment.ID,
		Section: "DEFAULT",
		Text:    keywords.NewText(fs, "text/kw/core/restore_from"),
	},
	{
		Attr:      "Unprovision",
		Converter: converters.Bool,
		Default:   "true",
		Kind:      naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:    "unprovision",
		Group:     objectGroupDeployment.ID,
		Section:   "DEFAULT",
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/core/unprovision"),
	},
	{
		Attr:      "ProvisionTimeout",
		Converter: converters.Duration,
		Example:   "1m30s",
		Kind:      naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:    "provision_timeout",
		Group:     objectGroupTimeouts.ID,
		Section:   "DEFAULT",
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/core/provision_timeout"),
	},
	{
		Attr:      "UnprovisionTimeout",
		Converter: converters.Duration,
		Example:   "1m30s",
		Kind:      naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:    "unprovision_timeout",
		Group:     objectGroupTimeouts.ID,
		Section:   "DEFAULT",
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/core/unprovision_timeout"),
	},
	{
		Attr:      "SyncTimeout",
		Converter: converters.Duration,
		Example:   "1m30s",
		Kind:      naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:    "sync_timeout",
		Group:     objectGroupTimeouts.ID,
		Section:   "DEFAULT",
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/core/sync_timeout"),
	},
	{
		Attr:      "WaitSyncsTimeout",
		Converter: converters.Duration,
		Default:   "10m",
		Example:   "1h",
		Kind:      naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:    "wait_syncs_timeout",
		Group:     objectGroupTimeouts.ID,
		Section:   "DEFAULT",
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/core/wait_syncs_timeout"),
	},
	{
		Attr:       "Access",
		Candidates: []string{"rwo", "roo", "rwx", "rox"},
		Default:    "rwo",
		Inherit:    keywords.InheritHead,
		Kind:       naming.NewKinds(naming.KindVol),
		Option:     "access",
		Group:      objectGroupVolume.ID,
		Section:    "DEFAULT",
		Scopable:   true,
		Text:       keywords.NewText(fs, "text/kw/core/access"),
	},
	{
		Attr:      "DevicesFrom",
		Inherit:   keywords.InheritHead,
		Kind:      naming.NewKinds(naming.KindVol),
		Option:    "devices_from",
		Group:     objectGroupVolume.ID,
		Converter: converters.List,
		Section:   "DEFAULT",
		Text:      keywords.NewText(fs, "text/kw/core/devices_from"),
	},
	{
		Attr:      "Size",
		Converter: converters.Size,
		Inherit:   keywords.InheritHead,
		Kind:      naming.NewKinds(naming.KindVol),
		Option:    "size",
		Group:     objectGroupVolume.ID,
		Section:   "DEFAULT",
		Scopable:  true,
		Text:      keywords.NewText(fs, "text/kw/core/size"),
	},
	{
		Attr:     "Pool",
		Inherit:  keywords.InheritHead,
		Kind:     naming.NewKinds(naming.KindVol),
		Option:   "pool",
		Group:    objectGroupVolume.ID,
		Section:  "DEFAULT",
		Scopable: true,
		Text:     keywords.NewText(fs, "text/kw/core/pool"),
	},
	// The triggers of the object, run once around an action of its
	// instance, as in v2. The ones of a resource are keywords of its
	// driver, of the same names, read in its section alone.
	{
		Kind:     naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:   "blocking_post_provision",
		Group:    objectGroupTriggers.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/blocking_post_provision"),
	},
	{
		Kind:     naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:   "blocking_post_run",
		Group:    objectGroupTriggers.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/blocking_post_run"),
	},
	{
		Kind:     naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:   "blocking_post_start",
		Group:    objectGroupTriggers.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/blocking_post_start"),
	},
	{
		Kind:     naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:   "blocking_post_stop",
		Group:    objectGroupTriggers.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/blocking_post_stop"),
	},
	{
		Kind:     naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:   "blocking_post_unprovision",
		Group:    objectGroupTriggers.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/blocking_post_unprovision"),
	},
	{
		Kind:     naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:   "blocking_pre_provision",
		Group:    objectGroupTriggers.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/blocking_pre_provision"),
	},
	{
		Kind:     naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:   "blocking_pre_run",
		Group:    objectGroupTriggers.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/blocking_pre_run"),
	},
	{
		Kind:     naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:   "blocking_pre_start",
		Group:    objectGroupTriggers.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/blocking_pre_start"),
	},
	{
		Kind:     naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:   "blocking_pre_stop",
		Group:    objectGroupTriggers.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/blocking_pre_stop"),
	},
	{
		Kind:     naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:   "blocking_pre_unprovision",
		Group:    objectGroupTriggers.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/blocking_pre_unprovision"),
	},
	{
		Kind:     naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:   "post_provision",
		Group:    objectGroupTriggers.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/post_provision"),
	},
	{
		Kind:     naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:   "post_run",
		Group:    objectGroupTriggers.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/post_run"),
	},
	{
		Kind:     naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:   "post_start",
		Group:    objectGroupTriggers.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/post_start"),
	},
	{
		Kind:     naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:   "post_stop",
		Group:    objectGroupTriggers.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/post_stop"),
	},
	{
		Kind:     naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:   "post_unprovision",
		Group:    objectGroupTriggers.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/post_unprovision"),
	},
	{
		Kind:     naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:   "pre_provision",
		Group:    objectGroupTriggers.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/pre_provision"),
	},
	{
		Kind:     naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:   "pre_run",
		Group:    objectGroupTriggers.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/pre_run"),
	},
	{
		Kind:     naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:   "pre_start",
		Group:    objectGroupTriggers.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/pre_start"),
	},
	{
		Kind:     naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:   "pre_stop",
		Group:    objectGroupTriggers.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/pre_stop"),
	},
	{
		Kind:     naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:   "pre_unprovision",
		Group:    objectGroupTriggers.ID,
		Scopable: true,
		Section:  "DEFAULT",
		Text:     keywords.NewText(fs, "text/kw/core/pre_unprovision"),
	},
	{
		// A section runs the driver it names, never one DEFAULT names: a
		// type taken from DEFAULT would choose the driver of sections
		// written for another one, as v2 never did.
		Inherit: keywords.InheritLeaf,
		Kind:    naming.NewKinds(naming.KindSvc, naming.KindVol),
		Option:  "type",
		Group:   objectGroupIdentity.ID,
		Text:    keywords.NewText(fs, "text/kw/core/type"),
	},
}

func driverIDFromRID(t Configurer, section string) (driver.ID, error) {
	sectionTypeKey := key.T{
		Section: section,
		Option:  "type",
	}
	sectionType := t.Config().Get(sectionTypeKey)
	rid, err := resourceid.Parse(section)
	if err != nil {
		return driver.ID{}, err
	}
	did := driver.ID{
		Group: rid.DriverGroup(),
		Name:  sectionType,
	}
	return did, nil
}

// freeKeyword and freeScopableKeyword are the keywords of the options of the
// data, env and labels sections, which take any name, read only.
var (
	freeKeyword = &keywords.Keyword{
		Option:  "*", // trick IsZero()
		Inherit: keywords.InheritLeaf,
	}
	freeScopableKeyword = &keywords.Keyword{
		Option:   "*", // trick IsZero()
		Scopable: true,
		Inherit:  keywords.InheritLeaf,
	}
)

func keywordLookup(store keywords.Store, k key.T, kind naming.Kind, sectionType string) *keywords.Keyword {
	switch k.Section {
	case "data", "env", "labels":
		if kind != naming.KindInvalid {
			return freeScopableKeyword
		}
		return freeKeyword
	}
	driverGroup := driver.GroupUnknown
	rid, err := resourceid.Parse(k.Section)
	if err == nil {
		driverGroup = rid.DriverGroup()
	}

	if driverGroup == driver.GroupVolume {
		sectionType = ""
	}

	// driver keyword
	var drivers []keywordDriver
	if k.Section == "*" && driverGroup == driver.GroupUnknown {
		drivers = keywordDriversOf(keywordDriversKey{all: true})
	} else if sectionType != "" || driver.DefaultDriver[driverGroup] != "" {
		// A section naming no type is a resource of the default driver
		// of its group, so its keywords are the ones of that driver:
		// the drivers of a group do not all give a keyword the same
		// default, and do not all have it.
		if d, ok := keywordDriverOf(driver.NewID(driverGroup, sectionType)); ok {
			drivers = []keywordDriver{d}
		}
	} else {
		drivers = keywordDriversOf(keywordDriversKey{group: driverGroup})
	}

	// The drivers are asked in a fixed order: a registry is a map, and the
	// first driver found to have the keyword would otherwise change from
	// one call to the next, and the keyword with it.
	for _, d := range drivers {
		if kw := d.keywordIndex().Lookup(k, kind, sectionType); kw != nil {
			return kw
		}
	}

	// base keyword
	if kw := storeIndexOf(store).Lookup(k, kind, sectionType); kw != nil {
		return kw
	}

	return nil
}

// keywordDriver is a driver whose keywords a lookup asks.
type keywordDriver struct {
	allocator func() resource.Driver

	// index is the keywords of the driver, nil for a virtual driver,
	// which picks among others on a node at each allocation, see
	// driver.Driver.Selects: its manifest is asked at each lookup.
	index *keywords.StoreIndex
}

func (t keywordDriver) keywordIndex() *keywords.StoreIndex {
	if t.index != nil {
		return t.index
	}
	return manifest.Get(t.allocator()).KeywordIndex()
}

// keywordDriversKey names the drivers of a group, or all of them, at a
// generation of the registry.
type keywordDriversKey struct {
	group      driver.Group
	all        bool
	generation uint64
}

// keywordDriverKey names a driver at a generation of the registry.
type keywordDriverKey struct {
	id         driver.ID
	generation uint64
}

// keywordStoreKey names a store of keywords by its first keyword and its
// length, a store growing at init.
type keywordStoreKey struct {
	first *keywords.Keyword
	n     int
}

var (
	// keywordDriverLists, keywordDriverIDs and keywordStores keep what the
	// lookups of the keywords derive of the drivers and of the stores of
	// keywords, which change only as drivers register: a lookup is made
	// of every key of every configuration read.
	keywordDriverLists sync.Map // keywordDriversKey -> []keywordDriver
	keywordDriverIDs   sync.Map // keywordDriverKey -> keywordDriver
	keywordStores      sync.Map // keywordStoreKey -> *keywords.StoreIndex
)

func newKeywordDriver(drv driver.Driver) (keywordDriver, bool) {
	allocator, ok := drv.Allocator.(func() resource.Driver)
	if !ok {
		return keywordDriver{}, false
	}
	d := keywordDriver{allocator: allocator}
	if len(drv.Selects) == 0 {
		d.index = manifest.Get(allocator()).KeywordIndex()
	}
	return d, true
}

// keywordDriversOf returns the drivers of the group of the key, or all of
// them, sorted by id.
func keywordDriversOf(key keywordDriversKey) []keywordDriver {
	key.generation = driver.Generation()
	if l, ok := keywordDriverLists.Load(key); ok {
		return l.([]keywordDriver)
	}
	ids := make(driver.IDs, 0)
	for id := range driver.All {
		if key.all || id.Group == key.group {
			ids = append(ids, id)
		}
	}
	sort.Sort(ids)
	l := make([]keywordDriver, 0, len(ids))
	for _, id := range ids {
		if d, ok := newKeywordDriver(driver.All[id]); ok {
			l = append(l, d)
		}
	}
	keywordDriverLists.Store(key, l)
	return l
}

// keywordDriverOf returns the driver of the id, and false when none is
// registered with it: the type of a section is what the configuration says,
// so the ids not registered are not kept.
func keywordDriverOf(id driver.ID) (keywordDriver, bool) {
	key := keywordDriverKey{id: id, generation: driver.Generation()}
	if d, ok := keywordDriverIDs.Load(key); ok {
		return d.(keywordDriver), true
	}
	drv, ok := driver.All[id]
	if !ok {
		return keywordDriver{}, false
	}
	d, ok := newKeywordDriver(drv)
	if !ok {
		return keywordDriver{}, false
	}
	keywordDriverIDs.Store(key, d)
	return d, true
}

// storeIndexOf returns the index of a store of keywords of the package.
func storeIndexOf(store keywords.Store) *keywords.StoreIndex {
	if len(store) == 0 {
		return keywords.NewStoreIndex(store)
	}
	key := keywordStoreKey{first: store[0], n: len(store)}
	if idx, ok := keywordStores.Load(key); ok {
		return idx.(*keywords.StoreIndex)
	}
	idx := keywords.NewStoreIndex(store)
	keywordStores.Store(key, idx)
	return idx
}

// KeywordOptions returns the options of the keywords a section of a
// configuration of kind may hold, sorted, each once: the ones the drivers of
// its group declare, and the ones of the store of the kind. The node
// configuration is the kind naming.KindInvalid.
//
// It is a superset. Which of them a section holds depends on the driver its
// type names, and on keywords limited to other kinds or sections, which is
// what the keyword lookup of the configuration says of each.
func KeywordOptions(kind naming.Kind, section string) []string {
	store := keywordStore
	switch kind {
	case naming.KindInvalid:
		store = NodeKeywordStore
	case naming.KindCcfg:
		store = ccfgKeywordStore
	}
	seen := make(map[string]bool)
	add := func(kws []*keywords.Keyword) {
		for _, kw := range kws {
			if kw.Option != "" && kw.Option != "*" {
				seen[kw.Option] = true
			}
		}
	}
	add(store)
	group, _, _ := strings.Cut(section, "#")
	if g := driver.NewGroup(group); g.IsValid() {
		for _, i := range driver.All.WithGroup(g) {
			if allocator, ok := i.Allocator.(func() resource.Driver); ok {
				add(manifest.Get(allocator()).Keywords())
			}
		}
	}
	l := make([]string, 0, len(seen))
	for option := range seen {
		l = append(l, option)
	}
	sort.Strings(l)
	return l
}

// KeywordStoreWithDrivers return the keywords supported by a specific
// object kind, including all resource drivers keywords.
func KeywordStoreWithDrivers(kind naming.Kind) keywords.Store {
	var store keywords.Store
	if kind == naming.KindCcfg {
		store = append(store, ccfgKeywordStore...)
	} else {
		store = keywordStore.WithKind(kind)
	}
	store = append(store, sectionKindKeywordStore(kind)...)
	for _, drvID := range driver.List() {
		factory := resource.NewResourceFunc(drvID)
		if factory == nil {
			// node drivers don't have a factory, skip them
			continue
		}
		r := factory()
		manifest := manifest.Get(r)
		if !manifest.Kinds.Has(kind) {
			continue
		}
		for _, kw := range manifest.Keywords() {
			cloneKW := kw.Clone()
			cloneKW.Section = drvID.Group.String()
			cloneKW.Types = []string{drvID.Name}
			store = append(store, cloneKW)
		}
	}
	return store
}
