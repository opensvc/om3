package instance

import (
	"maps"
	"slices"
	"time"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/placement"
	"github.com/opensvc/om3/v3/core/priority"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/schedule"
	"github.com/opensvc/om3/v3/core/topology"
	"github.com/opensvc/om3/v3/util/deepcopy"
	"github.com/opensvc/om3/v3/util/label"
	"github.com/opensvc/om3/v3/util/stringslice"
	"github.com/opensvc/om3/v3/util/xmap"
)

type (
	// Config describes a configuration file content checksum,
	// timestamp of last change and the nodes it should be installed on.
	Config struct {
		Path naming.Path `json:"-"`

		// ID is the id of the object, its DEFAULT.id: an object created
		// again under the same path has another.
		ID string `json:"id,omitempty"`

		Checksum  string     `json:"csum"`
		Priority  priority.T `json:"priority"`
		Scope     []string   `json:"scope"`
		UpdatedAt time.Time  `json:"updated_at"`
		Labels    label.M    `json:"labels,omitempty"`

		// Schedules are the jobs the scheduler runs for the instance: the
		// ones of an actor, and the push of an array object.
		Schedules []schedule.Config `json:"schedules,omitempty"`

		*ActorConfig
		*VolConfig

		// DataStore is what the objects holding keys have in common, as
		// their listings show it: a cfg, a sec, a usr, a registry or a
		// store. It is nil for the other kinds.
		DataStore *DataStoreConfig `json:"datastore,omitempty"`

		// Registry is what a registry is, nil for the other kinds.
		Registry *RegistryConfig `json:"registry,omitempty"`

		// Store is what a store is, nil for the other kinds.
		Store *StoreConfig `json:"store,omitempty"`
	}

	// DataStoreConfig is what the configuration of an object holding keys
	// says of them: their number and their size, never their names nor
	// their values, and who uses them.
	DataStoreConfig struct {
		// Keys is the number of keys.
		Keys int `json:"keys"`

		// Size is the size of the keys as stored, encoded or encrypted,
		// as the key listing says it.
		Size int64 `json:"size"`

		// Share is the share keyword, as written: the namespaces using
		// the keys, the registry or the store, beside the one of the
		// object.
		Share []string `json:"share,omitempty"`
	}

	// RegistryConfig is what the configuration of a registry says of the
	// registry: the server its pulls log in to, and as whom.
	RegistryConfig struct {
		Server   string `json:"server"`
		Username string `json:"username,omitempty"`
	}

	// StoreConfig is what the configuration of a store says of the store:
	// the tool keeping the backups, and where.
	StoreConfig struct {
		Type string `json:"type"`
		URL  string `json:"url"`
	}

	ActorConfig struct {
		App              string           `json:"app,omitempty"`
		Children         naming.Relations `json:"children,omitempty"`
		DRP              bool             `json:"drp,omitempty"`
		DRPNodes         []string         `json:"drpnodes,omitempty"`
		Env              string           `json:"env,omitempty"`
		MonitorAction    []MonitorAction  `json:"monitor_action,omitempty"`
		PreMonitorAction string           `json:"pre_monitor_action,omitempty"`
		Orchestrate      string           `json:"orchestrate"`
		Parents          naming.Relations `json:"parents,omitempty"`
		PlacementPolicy  placement.Policy `json:"placement_policy"`
		Resources        ResourceConfigs  `json:"resource"`
		Stonith          bool             `json:"stonith"`

		// ProvisionDisabled and UnprovisionDisabled say provision=false and
		// unprovision=false, as the node evaluates them: the resources are
		// the sysadmin's to make, or to free, which an orchestration asking
		// for it is refused for upfront.
		ProvisionDisabled   bool          `json:"provision_disabled,omitempty"`
		UnprovisionDisabled bool          `json:"unprovision_disabled,omitempty"`
		Subsets             SubsetConfigs `json:"subset"`
		Topology            topology.T    `json:"topology,omitempty"`
		Flex                *FlexConfig   `json:"flex,omitempty"`

		// Claims is what the object claims of each compute type of its
		// namespace, cluster-wide: thousandths of a cpu, and bytes of memory,
		// -1 for a type its processes are not capped on.
		//
		// It is published with the configuration because that is where a
		// claim reads what a namespace holds, and a claim is weighed when a
		// configuration is written, before anything runs.
		Claims map[string]int64 `json:"claim,omitempty"`

		// IsDisabled is true when DEFAULT.disable is true
		IsDisabled bool `json:"is_disabled"`

		// WaitSyncsTimeout is how long a stop or a switch waits for the
		// syncs running on the instance to end: DEFAULT.wait_syncs_timeout.
		WaitSyncsTimeout time.Duration `json:"wait_syncs_timeout,omitempty"`

		// HardAffinity and HardAntiAffinity are the objects whose instance
		// must be up, or must not be, on a node for the object to start
		// there. SoftAffinity and SoftAntiAffinity rank the nodes the
		// same way, without excluding any.
		HardAffinity     naming.Paths `json:"hard_affinity,omitempty"`
		HardAntiAffinity naming.Paths `json:"hard_anti_affinity,omitempty"`
		SoftAffinity     naming.Paths `json:"soft_affinity,omitempty"`
		SoftAntiAffinity naming.Paths `json:"soft_anti_affinity,omitempty"`

		// Uses are the cfg, sec and vol objects the resources of the object
		// use, as the node evaluates its configuration, sorted: the
		// datastores they read keys of, and the vol objects their volume
		// resources are. A datastore named by a pattern of its name, as
		// "ns1/sec/web-*", is the pattern. An object leaving its unprovision
		// to the sysadmin keeps the ones it uses from a purge or a delete.
		Uses []string `json:"uses,omitempty"`

		// StartTimeout is how long a start may take, DEFAULT.start_timeout
		// or else DEFAULT.timeout: a switch waits that long for the
		// destination to be ready to start before it stops the source.
		StartTimeout time.Duration `json:"start_timeout,omitempty"`
	}

	FlexConfig struct {
		Max    int `json:"max,omitempty"`
		Min    int `json:"min,omitempty"`
		Target int `json:"target,omitempty"`
	}

	VolConfig struct {
		Pool string `json:"pool"`
		Size int64  `json:"size"`

		// Charges is what the volume takes of pools other than the one that
		// served it, by pool name.
		//
		// A volume is counted against the claim its namespace holds on the
		// pool it was served by, which is what it was asked of that pool.
		// A volume whose resources take their storage elsewhere costs those
		// pools too, and nothing else says so: a volume served by a virtual
		// pool is a copy of a template, and what that template builds is
		// only known by reading what it built.
		Charges map[string]int64 `json:"charge,omitempty"`
	}

	ResourceConfigs map[string]ResourceConfig
	ResourceConfig  struct {
		IsDisabled   bool           `json:"is_disabled"`
		IsMonitored  bool           `json:"is_monitored"`
		IsStandby    bool           `json:"is_standby"`
		Restart      int            `json:"restart,omitempty"`
		RestartDelay *time.Duration `json:"restart_delay,omitempty"`

		// IsShared is true when the resource is shared: what it holds is
		// reachable from every cluster node, and held on every one.
		IsShared bool `json:"is_shared,omitempty"`

		// Holds are the values the resource holds on the node publishing
		// the configuration, or on every cluster node when shared: mount
		// points, block devices, volume group names, addresses. A
		// configuration written is refused when it holds one of them on
		// the same node.
		Holds resource.Holds `json:"hold,omitempty"`

		// Uses are the cfg, sec and vol objects the resource uses, as the
		// node evaluates its configuration, sorted, as ActorConfig.Uses
		// says them for the object: none for a disabled resource. A
		// resource enabled again, or given an install line, says the
		// datastores it starts using even when another resource of the
		// object uses them already.
		Uses []string `json:"uses,omitempty"`

		// Pull is the image the node publishing the configuration
		// prefetches for the resource, the one its start would run
		// there: none for a resource with no image, disabled, or
		// whose prefetch is disabled by its image_prefetch keyword or
		// by the node. Two resources of a node saying the same Pull
		// need one pull.
		Pull *resource.Pull `json:"pull,omitempty"`
	}
	SubsetConfig struct {
		Parallel bool `json:"parallel,omitempty"`
	}
	SubsetConfigs map[string]SubsetConfig
)

func (m ResourceConfigs) DeepCopy() ResourceConfigs {
	newM := make(ResourceConfigs)
	for rid, cfg := range m {
		newCfg := cfg
		if cfg.RestartDelay != nil {
			// Not &(*cfg.RestartDelay), which is cfg.RestartDelay again.
			restartDelay := *cfg.RestartDelay
			newCfg.RestartDelay = &restartDelay
		}
		newCfg.Holds = slices.Clone(cfg.Holds)
		newCfg.Uses = slices.Clone(cfg.Uses)
		if cfg.Pull != nil {
			pull := *cfg.Pull
			newCfg.Pull = &pull
		}
		newM[rid] = newCfg
	}
	return newM
}

func (m SubsetConfigs) DeepCopy() SubsetConfigs {
	return xmap.Copy(m)
}

func (cfg *Config) DeepCopy() *Config {
	if cfg == nil {
		return nil
	}
	newCfg := *cfg
	newCfg.Scope = deepcopy.Slice(cfg.Scope)
	newCfg.Schedules = deepcopy.Any(cfg.Schedules)
	newCfg.ActorConfig = cfg.ActorConfig.DeepCopy()
	newCfg.VolConfig = cfg.VolConfig.DeepCopy()
	newCfg.Labels = cfg.Labels.DeepCopy()
	if cfg.DataStore != nil {
		ds := *cfg.DataStore
		ds.Share = slices.Clone(cfg.DataStore.Share)
		newCfg.DataStore = &ds
	}
	if cfg.Registry != nil {
		registry := *cfg.Registry
		newCfg.Registry = &registry
	}
	if cfg.Store != nil {
		store := *cfg.Store
		newCfg.Store = &store
	}
	return &newCfg
}

func (cfg *VolConfig) DeepCopy() *VolConfig {
	if cfg == nil {
		return nil
	}
	newCfg := *cfg
	newCfg.Charges = deepcopy.Any(cfg.Charges)
	return &newCfg
}

// Most returns what the volume takes of the pools as cfg and other say it: of
// each pool, the most one of them says. other is returned as it is when cfg
// says nothing more, and neither is changed. The order they are given in does
// not matter.
//
// The nodes may say different sizes and charges of a volume, as while its
// resize reaches them. The most is then counted, as it is of the caps of an
// object: a claim is never granted the space of a volume still growing, or
// moving from a pool to another. The most recent would be the choice of a
// clock.
//
// The pool and the size are the ones of the largest. What the volume takes of
// the pool the other says it is served by, if another one, is a charge.
func (cfg *VolConfig) Most(other *VolConfig) *VolConfig {
	switch {
	case cfg == nil:
		return other
	case other == nil:
		return cfg.DeepCopy()
	case cfg.Pool == other.Pool && cfg.Size == other.Size && maps.Equal(cfg.Charges, other.Charges):
		return other
	}
	taken := make(map[string]int64)
	for _, c := range []*VolConfig{cfg, other} {
		for poolName := range c.Charges {
			taken[poolName] = max(taken[poolName], c.takes(poolName))
		}
		taken[c.Pool] = max(taken[c.Pool], c.takes(c.Pool))
	}
	largest := other
	if cfg.Size > other.Size || (cfg.Size == other.Size && cfg.Pool != "" && (other.Pool == "" || cfg.Pool < other.Pool)) {
		largest = cfg
	}
	most := &VolConfig{Pool: largest.Pool, Size: largest.Size}
	taken[most.Pool] -= most.Size
	// A size of no pool is taken of none.
	delete(taken, "")
	maps.DeleteFunc(taken, func(_ string, size int64) bool { return size <= 0 })
	if len(taken) > 0 {
		most.Charges = taken
	}
	return most
}

// takes is what the volume takes of a pool, as the one it is served by and as
// one its resources are charged to.
func (cfg *VolConfig) takes(poolName string) int64 {
	size := cfg.Charges[poolName]
	if poolName == cfg.Pool {
		size += cfg.Size
	}
	return size
}

func (cfg *ActorConfig) DeepCopy() *ActorConfig {
	if cfg == nil {
		return nil
	}
	newCfg := *cfg
	newCfg.Children = deepcopy.Slice(cfg.Children)
	newCfg.DRPNodes = deepcopy.Slice(cfg.DRPNodes)
	newCfg.MonitorAction = deepcopy.Slice(cfg.MonitorAction)
	newCfg.Parents = deepcopy.Slice(cfg.Parents)
	newCfg.Subsets = cfg.Subsets.DeepCopy()
	newCfg.Resources = cfg.Resources.DeepCopy()
	newCfg.Claims = deepcopy.Any(cfg.Claims)
	newCfg.HardAffinity = deepcopy.Slice(cfg.HardAffinity)
	newCfg.HardAntiAffinity = deepcopy.Slice(cfg.HardAntiAffinity)
	newCfg.SoftAffinity = deepcopy.Slice(cfg.SoftAffinity)
	newCfg.SoftAntiAffinity = deepcopy.Slice(cfg.SoftAntiAffinity)
	newCfg.Uses = deepcopy.Slice(cfg.Uses)
	if cfg.Flex != nil {
		flex := *cfg.Flex
		newCfg.Flex = &flex
	}
	return &newCfg
}

// UsesObject says whether the object uses the object at p, as named or by a
// pattern of its name.
func (cfg *ActorConfig) UsesObject(p naming.Path) bool {
	if cfg == nil {
		return false
	}
	s := p.String()
	for _, use := range cfg.Uses {
		if !naming.IsPathPattern(use) {
			if use == s {
				return true
			}
			continue
		}
		if pattern, err := naming.ParsePathPatternRel(use, naming.NsRoot); err == nil && pattern.MatchPath(p) {
			return true
		}
	}
	return false
}

// ConfigEqual returns a boolean reporting whether a == b
//
// Nodename and Path are not compared.
//
// The objects the instance and its resources use are compared: they are
// evaluated for the node, and change with what a reference names, as a
// node label, while the file does not. So are the images its resources
// pull, which change with the engine and the prefetch default of the node,
// and the drp nodes, which a label or the nodes of the cluster select.
func ConfigEqual(a, b *Config) bool {
	if a.UpdatedAt != b.UpdatedAt {
		return false
	}
	if a.Checksum != b.Checksum {
		return false
	}
	if !stringslice.Equal(a.Scope, b.Scope) {
		return false
	}
	if !maps.Equal(a.Labels, b.Labels) {
		return false
	}
	if !usesEqual(a.ActorConfig, b.ActorConfig) {
		return false
	}
	if !pullsEqual(a.ActorConfig, b.ActorConfig) {
		return false
	}
	if !slices.Equal(a.drpNodes(), b.drpNodes()) {
		return false
	}
	return true
}

// drpNodes returns the drp nodes of an actor, nil for the other kinds.
func (cfg *Config) drpNodes() []string {
	if cfg.ActorConfig == nil {
		return nil
	}
	return cfg.DRPNodes
}

// pullsEqual says whether the resources of two actor configurations pull
// the same images.
func pullsEqual(a, b *ActorConfig) bool {
	if a == nil || b == nil {
		return a == b
	}
	pullOf := func(m ResourceConfigs, rid string) resource.Pull {
		if pull := m[rid].Pull; pull != nil {
			return *pull
		}
		return resource.Pull{}
	}
	for rid := range a.Resources {
		if pullOf(a.Resources, rid) != pullOf(b.Resources, rid) {
			return false
		}
	}
	for rid := range b.Resources {
		if pullOf(a.Resources, rid) != pullOf(b.Resources, rid) {
			return false
		}
	}
	return true
}

// usesEqual says whether two actor configurations use the same objects, for
// the object and for each of its resources.
func usesEqual(a, b *ActorConfig) bool {
	if a == nil || b == nil {
		return a == b
	}
	if !slices.Equal(a.Uses, b.Uses) {
		return false
	}
	for rid, ra := range a.Resources {
		if !slices.Equal(ra.Uses, b.Resources[rid].Uses) {
			return false
		}
	}
	for rid, rb := range b.Resources {
		if _, ok := a.Resources[rid]; !ok && len(rb.Uses) > 0 {
			return false
		}
	}
	return true
}

func (rcfgs ResourceConfigs) Get(rid string) *ResourceConfig {
	for rrid, rcfg := range rcfgs {
		if rrid == rid {
			return &rcfg
		}
	}
	return nil
}

func (t Config) Unstructured() map[string]any {
	m := map[string]any{
		"csum":       t.Checksum,
		"priority":   t.Priority,
		"scope":      t.Scope,
		"updated_at": t.UpdatedAt,
	}
	if t.ID != "" {
		m["id"] = t.ID
	}
	if t.ActorConfig != nil {
		m["app"] = t.App
		m["children"] = t.Children
		m["drp"] = t.DRP
		if len(t.DRPNodes) > 0 {
			m["drpnodes"] = t.DRPNodes
		}
		m["env"] = t.Env
		m["is_disabled"] = t.IsDisabled
		m["monitor_action"] = t.MonitorAction
		m["pre_monitor_action"] = t.PreMonitorAction
		m["orchestrate"] = t.Orchestrate
		m["parents"] = t.Parents
		m["placement_policy"] = t.PlacementPolicy
		m["resource"] = t.Resources.Unstructured()
		m["subset"] = t.Subsets.Unstructured()
		m["topology"] = t.Topology
		m["stonith"] = t.Stonith
		m["hard_affinity"] = t.HardAffinity
		m["hard_anti_affinity"] = t.HardAntiAffinity
		m["soft_affinity"] = t.SoftAffinity
		m["soft_anti_affinity"] = t.SoftAntiAffinity
		if len(t.Uses) > 0 {
			m["uses"] = t.Uses
		}
		if t.ActorConfig.Flex != nil {
			m["max"] = t.ActorConfig.Flex.Max
			m["min"] = t.ActorConfig.Flex.Min
			m["target"] = t.ActorConfig.Flex.Target
		}
	}
	if t.VolConfig != nil {
		m["pool"] = t.VolConfig.Pool
		m["size"] = t.VolConfig.Size
		if len(t.VolConfig.Charges) > 0 {
			m["charge"] = t.VolConfig.Charges
		}
	}
	if t.DataStore != nil {
		m["datastore"] = t.DataStore
	}
	if t.Registry != nil {
		m["registry"] = t.Registry
	}
	if t.Store != nil {
		m["store"] = t.Store
	}
	return m
}

func (t ResourceConfig) Unstructured() map[string]any {
	m := map[string]any{
		"is_disabled":  t.IsDisabled,
		"is_monitored": t.IsMonitored,
		"is_standby":   t.IsStandby,
		"restart":      t.Restart,
	}
	if t.RestartDelay != nil {
		m["restart_delay"] = t.RestartDelay
	}
	if len(t.Uses) > 0 {
		m["uses"] = t.Uses
	}
	if t.Pull != nil {
		pull := map[string]any{
			"engine": t.Pull.Engine,
			"image":  t.Pull.Image,
		}
		if t.Pull.Store != "" {
			pull["store"] = t.Pull.Store
		}
		if t.Pull.Creds != "" {
			pull["creds"] = t.Pull.Creds
		}
		m["pull"] = pull
	}
	return m
}

func (t ResourceConfigs) Unstructured() map[string]map[string]any {
	m := make(map[string]map[string]any)
	for k, v := range t {
		m[k] = v.Unstructured()
	}
	return m
}

func (t SubsetConfigs) Unstructured() map[string]map[string]any {
	m := make(map[string]map[string]any)
	for k, v := range t {
		m[k] = v.Unstructured()
	}
	return m
}

func (t SubsetConfig) Unstructured() map[string]any {
	return map[string]any{
		"parallel": t.Parallel,
	}
}
