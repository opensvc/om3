package object

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/opensvc/om3/v3/core/colorstatus"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/placement"
	"github.com/opensvc/om3/v3/core/priority"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/core/topology"
	"github.com/opensvc/om3/v3/util/deepcopy"
	"github.com/opensvc/om3/v3/util/render/tree"
	"github.com/opensvc/om3/v3/util/xmap"
)

type (
	// Digest is a composite extract of different parts of
	// the cluster status.
	Digest struct {
		IsCompat  bool                `json:"is_compat"`
		Instances instance.StatesList `json:"instances"`
		Object    Status              `json:"object"`
		Path      naming.Path         `json:"path"`
	}

	// Status contains the object states obtained via
	// aggregation of all instances states. It exists when an instance config exists somewhere
	Status struct {
		Priority  priority.T `json:"priority"`
		Scope     []string   `json:"scope"`
		UpdatedAt time.Time  `json:"updated_at"`

		*ActorStatus
		*VolStatus

		// DataStore, Registry and Store are what the configuration of an
		// object holding keys says of it, as the node publishing its
		// configuration read it: see instance.Config.
		DataStore *instance.DataStoreConfig `json:"datastore,omitempty"`
		Registry  *instance.RegistryConfig  `json:"registry,omitempty"`
		Store     *instance.StoreConfig     `json:"store,omitempty"`

		// Namespace is the state of the namespace a namespace
		// configuration is of.
		Namespace *NamespaceStatus `json:"namespace,omitempty"`
	}

	// NamespaceStatus is what is wrong with what a namespace holds of the
	// cluster: Overall is warn with an issue, and n/a with none, a namespace
	// being neither up nor down.
	NamespaceStatus struct {
		Overall status.T `json:"overall"`
		Issues  []string `json:"issues,omitempty"`
	}

	ActorStatus struct {
		Avail            status.T         `json:"avail"`
		Frozen           string           `json:"frozen"`
		Orchestrate      string           `json:"orchestrate"`
		Overall          status.T         `json:"overall"`
		PlacementPolicy  placement.Policy `json:"placement_policy"`
		PlacementState   placement.State  `json:"placement_state"`
		Provisioned      provisioned.T    `json:"provisioned"`
		Topology         topology.T       `json:"topology"`
		UpInstancesCount int              `json:"up_instances_count"`
		Flex             *FlexStatus      `json:"flex,omitempty"`
	}

	FlexStatus struct {
		Target int `json:"target,omitempty"`
		Min    int `json:"min,omitempty"`
		Max    int `json:"max,omitempty"`
	}

	VolStatus struct {
		Pool string `json:"pool,omitempty"`
		Size int64  `json:"size,omitempty"`

		// Used is what the volume holds, the most an instance measured,
		// absent when no instance measured it.
		Used *int64 `json:"used,omitempty"`
	}
)

// Render returns a human friendy string representation of the type instance.
func (t Digest) Render(nodes []string) string {
	tree := t.Tree(nodes)
	return tree.Render()
}

// Tree returns a tree loaded with the type instance.
func (t Digest) Tree(nodes []string) *tree.Tree {
	tree := tree.New()
	t.LoadTreeNode(tree.Head(), nodes)
	return tree
}

// LoadTreeNode add the tree nodes representing the type instance into another.
func (t Digest) LoadTreeNode(head *tree.Node, nodes []string) {
	head.AddColumn().AddText(t.Path.String()).SetColor(rawconfig.Color.Bold)
	if t.Object.ActorStatus != nil {
		head.AddColumn()
		head.AddColumn().AddText(colorstatus.Sprint(t.Object.Avail, rawconfig.Colorize))
		head.AddColumn().AddText(t.ObjectWarningsString())
	}
	instances := head.AddNode()
	instances.AddColumn().AddText("instances")
	openMap := make(map[string]any)
	folded := make([]string, 0)
	instMap := t.Instances.ByNode()

	for _, nodename := range nodes {
		if _, ok := instMap[nodename]; ok {
			openMap[nodename] = nil
		}
	}
	for _, nodename := range xmap.Keys(instMap) {
		if _, ok := openMap[nodename]; !ok {
			folded = append(folded, nodename)
		}
	}
	open := xmap.Keys(openMap)
	sort.Sort(sort.StringSlice(open))
	sort.Sort(sort.StringSlice(folded))

	for _, nodename := range folded {
		data := instMap[nodename]
		n := instances.AddNode()
		data.LoadTreeNodeFolded(n)
	}
	for _, nodename := range open {
		data := instMap[nodename]
		n := instances.AddNode()
		data.LoadTreeNode(n)
	}
}

// ObjectWarningsString returns a string presenting notable information at the object,
// instances-aggregated, level.
func (t Digest) ObjectWarningsString() string {
	l := make([]string, 0)

	// Overall if warn. Else no need to repeat an info we can guess from Avail.
	if t.Object.Overall == status.Warn {
		l = append(l, colorstatus.Sprint(t.Object.Overall, rawconfig.Colorize))
	}

	// Placement
	if t.Object.PlacementState == placement.NonOptimal {
		l = append(l, rawconfig.Colorize.Warning(fmt.Sprintf("%s placement", t.Object.PlacementState)))
	}

	// Agent compatibility
	if !t.IsCompat {
		l = append(l, rawconfig.Colorize.Error("incompatible versions"))
	}

	return strings.Join(l, " ")
}

// NewStatus allocates and return a struct to host an object full state dataset.
func NewStatus() *Digest {
	t := &Digest{}
	t.Instances = make([]instance.States, 0)
	return t
}

// ExpectedInstances is the number of instances the object is expected to
// run: the flex target, or one, as om mon reads it in its "up/expected"
// counter.
func (s *ActorStatus) ExpectedInstances() int {
	if s == nil {
		return 0
	}
	if s.Flex != nil {
		return s.Flex.Target
	}
	return 1
}

// AllowedInstances is the number of instances the topology allows up at
// once: one for a failover object, flex_max for a flex one, and 0 when the
// topology sets no bound, as a flex object whose bounds are not known yet.
func (s *ActorStatus) AllowedInstances() int {
	if s == nil {
		return 0
	}
	switch s.Topology {
	case topology.Failover:
		return 1
	case topology.Flex:
		if s.Flex != nil {
			return s.Flex.Max
		}
	}
	return 0
}

// ExcessInstances is the number of instances up beyond the ones the topology
// allows, as two instances of a failover object, which may write the shared
// resources at once: an error, where a warn status says no more than
// something is not as it should be.
func (s *ActorStatus) ExcessInstances() int {
	allowed := s.AllowedInstances()
	if allowed <= 0 || s.UpInstancesCount <= allowed {
		return 0
	}
	return s.UpInstancesCount - allowed
}

func (s *ActorStatus) DeepCopy() *ActorStatus {
	if s == nil {
		return nil
	}
	newStatus := *s
	newStatus.Flex = s.Flex.DeepCopy()
	return &newStatus
}

func (s *FlexStatus) DeepCopy() *FlexStatus {
	if s == nil {
		return nil
	}
	newStatus := *s
	return &newStatus
}

func (s *VolStatus) DeepCopy() *VolStatus {
	if s == nil {
		return nil
	}
	newStatus := *s
	if s.Used != nil {
		used := *s.Used
		newStatus.Used = &used
	}
	return &newStatus
}

func (s *Status) DeepCopy() *Status {
	if s == nil {
		return nil
	}
	newStatus := *s
	newStatus.ActorStatus = s.ActorStatus.DeepCopy()
	newStatus.VolStatus = s.VolStatus.DeepCopy()
	newStatus.Scope = deepcopy.Slice(s.Scope)
	if s.DataStore != nil {
		ds := *s.DataStore
		ds.Share = deepcopy.Slice(s.DataStore.Share)
		newStatus.DataStore = &ds
	}
	if s.Registry != nil {
		registry := *s.Registry
		newStatus.Registry = &registry
	}
	if s.Store != nil {
		store := *s.Store
		newStatus.Store = &store
	}
	if s.Namespace != nil {
		namespace := *s.Namespace
		namespace.Issues = deepcopy.Slice(s.Namespace.Issues)
		newStatus.Namespace = &namespace
	}
	return &newStatus
}
