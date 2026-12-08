package instance

import (
	"maps"
	"sort"
	"time"

	"github.com/opensvc/om3/v3/core/freeze"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/resourceid"
	"github.com/opensvc/om3/v3/core/status"
)

type (
	MonitorAction string

	// Status describes the instance status.
	Status struct {
		Avail         status.T                 `json:"avail"`
		Encap         EncapMap                 `json:"encap,omitempty"`
		FrozenAt      time.Time                `json:"frozen_at,omitempty"`
		LastStartedAt time.Time                `json:"last_started_at"`
		Optional      status.T                 `json:"optional,omitempty"`
		Overall       status.T                 `json:"overall"`
		Provisioned   provisioned.T            `json:"provisioned"`
		Resources     ResourceStatuses         `json:"resource,omitempty"`
		Running       resource.RunningInfoList `json:"running,omitempty"`

		// StatusGroup is the status of the resources of each driver group
		// the instance has resources of, as ip, disk, fs or app, aggregated
		// by the rules of the avail status, for the clients showing a status
		// per group to show the one the agent judges, and not judge it
		// again with rules of their own. The optional resources count in
		// their group, a sync up is n/a and a sync down warn, as in the
		// overall status, and a group of standby resources up is up when
		// the instance is, as v2 said it.
		StatusGroup map[string]status.T `json:"status_group,omitempty"`

		// StoppedAt is when the instance was stopped on purpose, and zero
		// when it was not. It says the daemon must not start the instance
		// back on its own, and is cleared when the object is wanted up
		// again. It is what a stop uses instead of freezing, so the frozen
		// flag keeps saying what the operator decided, and only that.
		StoppedAt time.Time `json:"stopped_at,omitempty"`

		// FrozenScope is "object" when the instance was frozen by a freeze
		// of the object, "instance" when it was frozen alone, and empty
		// when it is not frozen.
		FrozenScope freeze.Scope `json:"frozen_scope,omitempty"`

		UpdatedAt time.Time `json:"updated_at"`

		// ConfigCsum is the checksum of the configuration the status was
		// computed from, as the instance config says it: a status computed
		// before the configuration last changed says what the former one
		// has, and is not one to decide on. Empty from an agent that does
		// not say it.
		ConfigCsum string `json:"config_csum,omitempty"`

		// OutdatedAt is the earliest OutdatedAt of the resources: when
		// the status changes with no event to tell, for the daemon to
		// evaluate it again then. Zero if it does not.
		OutdatedAt time.Time `json:"outdated_at,omitzero"`

		// Usage is what a volume holds on this node, nil for another kind of
		// object, a volume not up, or one with no filesystem.
		Usage *VolumeUsage `json:"usage,omitempty"`

		// RPOBreachedAt is the earliest RPOBreachedAt of the resources:
		// past it, this node taking over would lose more data than one
		// of the resources allows. Each resource has its own contract,
		// so the instance breaches when any of them does. Zero when no
		// resource keeps a copy here.
		RPOBreachedAt time.Time `json:"rpo_breached_at,omitzero"`
	}

	// VolumeUsage is what a volume holds, and may hold, in bytes, as measured
	// at MeasuredAt. A directory of a pool with no filesystem of its own is
	// measured by walking it, which is done again an hour later only.
	VolumeUsage struct {
		Used       int64     `json:"used"`
		Size       int64     `json:"size"`
		MeasuredAt time.Time `json:"measured_at"`
	}

	EncapStatus struct {
		Status
		Hostname string `json:"hostname"`
	}

	EncapMap map[string]EncapStatus

	ResourceStatuses map[string]resource.Status

	// ResourceOrder is a sortable list representation of the
	// instance status resources map.
	ResourceOrder []resource.Status
)

func (m EncapMap) DeepCopy() EncapMap {
	n := make(EncapMap)
	for k, v := range m {
		n[k] = *v.DeepCopy()
	}
	return n
}

func (m ResourceStatuses) DeepCopy() ResourceStatuses {
	n := make(ResourceStatuses)
	for k, v := range m {
		n[k] = *v.DeepCopy()
	}
	return n
}

// SortedResources returns a list of resource identifiers sorted by:
// 1/ driver group
// 2/ subset
// 3/ resource name
func (t *Status) SortedResources() []resource.Status {
	l := make([]resource.Status, 0)
	for rid, rstat := range t.Resources {
		id, err := resourceid.Parse(rid)
		if err != nil {
			continue
		}
		rstat.ResourceID = id
		l = append(l, rstat)
	}
	sort.Sort(ResourceOrder(l))
	return l
}

func (t Status) IsFrozen() bool {
	return !t.FrozenAt.IsZero()
}

func (t Status) IsUnfrozen() bool {
	return t.FrozenAt.IsZero()
}

// IsStopped says the instance was stopped on purpose, so the daemon must not
// start it back on its own.
func (t Status) IsStopped() bool {
	return !t.StoppedAt.IsZero()
}

// StoppedResources returns, sorted, the resources a stop of their own
// flagged stopped on purpose, which the daemon must not start back on its
// own, a start of the instance included.
func (t Status) StoppedResources() []string {
	l := make([]string, 0)
	for rid, rstat := range t.Resources {
		if rstat.IsStopped {
			l = append(l, rid)
		}
	}
	sort.Strings(l)
	return l
}

func (t EncapStatus) DeepCopy() *EncapStatus {
	n := t
	n.Status = *t.Status.DeepCopy()
	return &n
}

func (t Status) DeepCopy() *Status {
	n := t
	n.Running = append(resource.RunningInfoList{}, t.Running...)
	n.Resources = t.Resources.DeepCopy()
	n.Encap = t.Encap.DeepCopy()
	n.StatusGroup = maps.Clone(t.StatusGroup)
	if t.Usage != nil {
		usage := *t.Usage
		n.Usage = &usage
	}
	return &n
}

func (a ResourceOrder) Len() int      { return len(a) }
func (a ResourceOrder) Swap(i, j int) { a[i], a[j] = a[j], a[i] }
func (a ResourceOrder) Less(i, j int) bool {
	switch {
	case a[i].ResourceID.DriverGroup() < a[j].ResourceID.DriverGroup():
		return true
	case a[i].ResourceID.DriverGroup() > a[j].ResourceID.DriverGroup():
		return false
	// same driver group
	case a[i].Subset < a[j].Subset:
		return true
	case a[i].Subset > a[j].Subset:
		return false
	// and same subset
	default:
		return a[i].ResourceID.Name < a[j].ResourceID.Name
	}
}

// ResourceFlagsString formats resource flags as a vector of characters.
//
// R   Running
// M   Monitored
// D   Disabled
// O   Optional
// E   Encap
// P   Provisioned
// S   Standby
// <n> Restart remaining, + More than 9 remaining, X UserStopped
func ResourceFlagsString(rid string, states States, rstatus resource.Status) string {
	runningFlag := func() string {
		if states.Status.Running.Has(rid) {
			return "R"
		} else {
			return "."
		}
	}
	restartFlag := func() string {
		if states.Config.ActorConfig == nil {
			// only actors have the Resources field
			return "."
		}
		retries := 0
		restart := 0
		if rcfg := states.Config.Resources.Get(rid); rcfg != nil {
			restart = rcfg.Restart
		}
		if rmon := states.Monitor.Resources.Get(rid); rmon != nil {
			if rmon.Restart != nil {
				retries = rmon.Restart.Remaining
			}
		}
		s := rstatus.RestartFlag(restart, retries)
		if s == "." {
			return s
		}
		if states.Monitor.LocalExpect != MonitorLocalExpectStarted || states.Status.IsFrozen() {
			s = rawconfig.Colorize.Secondary(s)
		}
		return s
	}
	flags := ""
	flags += runningFlag()
	flags += rstatus.IsMonitoredFlag()
	flags += rstatus.IsDisabledFlag()
	flags += rstatus.IsOptionalFlag()
	flags += rstatus.IsEncapFlag()
	flags += rstatus.IsProvisionedFlag()
	flags += rstatus.IsStandbyFlag()
	flags += restartFlag()
	return flags

}

func (t EncapMap) Unstructured() map[string]map[string]any {
	m := make(map[string]map[string]any)
	for k, v := range t {
		m[k] = v.Unstructured()
	}
	return m
}

func (t ResourceStatuses) Unstructured() map[string]map[string]any {
	m := make(map[string]map[string]any)
	for k, v := range t {
		m[k] = v.Unstructured()
	}
	return m
}

func (t EncapStatus) Unstructured() map[string]any {
	m := t.Status.Unstructured()
	m["hostname"] = t.Hostname
	return m
}

func (t Status) Unstructured() map[string]any {
	m := map[string]any{
		"avail":           t.Avail,
		"last_started_at": t.LastStartedAt,
		"optional":        t.Optional,
		"overall":         t.Overall,
		"provisioned":     t.Provisioned,
		"running":         t.Running,
		"updated_at":      t.UpdatedAt,
	}
	if len(t.Encap) > 0 {
		m["encap"] = t.Encap.Unstructured()
	}
	if len(t.Resources) > 0 {
		m["resource"] = t.Resources.Unstructured()
	}
	if len(t.StatusGroup) > 0 {
		m["status_group"] = t.StatusGroup
	}
	if !t.FrozenAt.IsZero() {
		m["frozen_at"] = t.FrozenAt
	}
	if t.ConfigCsum != "" {
		m["config_csum"] = t.ConfigCsum
	}
	if t.FrozenScope != "" {
		m["frozen_scope"] = t.FrozenScope
	}
	if !t.StoppedAt.IsZero() {
		m["stopped_at"] = t.StoppedAt
	}
	return m
}
