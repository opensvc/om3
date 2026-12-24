package object

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/opensvc/om3/v3/core/claim"
	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/resourceid"
	"github.com/opensvc/om3/v3/core/topology"
	"github.com/opensvc/om3/v3/util/file"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/key"
	"github.com/opensvc/om3/v3/util/pg"
)

// capOptions is the pg keyword capping each compute claim type.
var capOptions = map[string]string{
	claim.TypeCPU:    "pg_cpu_quota",
	claim.TypeMemory: "pg_mem_limit",
}

// takesDefaultCaps is true for a resource running a container, which is
// given the caps its namespace claims by default when nothing caps it.
//
// A container is what a namespace user deploys without knowing the node it
// lands on, so its caps are the namespace's to decide when it says none. A
// process of an app resource is left alone: it runs a command of the object,
// whose caps are the object's to say.
func takesDefaultCaps(group driver.Group, typ string) bool {
	switch group {
	case driver.GroupContainer:
		return true
	case driver.GroupTask:
		switch typ {
		case "podman", "docker", "oci":
			return true
		}
	}
	return false
}

// runsProcesses is true for a resource whose processes are placed in its pg,
// and consume what its caps admit.
func runsProcesses(group driver.Group) bool {
	switch group {
	case driver.GroupApp, driver.GroupContainer, driver.GroupTask:
		return true
	}
	return false
}

// capAs is the cap a section says of a compute claim type, as the node given
// evaluates it, and whether it says one.
func (t *core) capAs(section, claimType, nodename string) (int64, bool, error) {
	s, err := t.config.EvalNoConvAs(key.New(section, capOptions[claimType]), nodename)
	if err != nil || s == "" {
		return 0, false, nil
	}
	if s == pg.DefaultValue {
		// "default" lifts the cap the section held: it says no cap, which
		// bounds nothing, where removing the keyword would leave the cap
		// applied.
		return claim.Unbounded, true, nil
	}
	if claimType == claim.TypeCPU && strings.HasSuffix(s, "@all") {
		// @all is the cpus of the node the instance runs on, which this node
		// does not know, and which differ from one node to the next: the
		// cap is not a quantity a claim can count, so it bounds nothing
		// here. A cap written with a count of cpus is one.
		return claim.Unbounded, true, nil
	}
	v, err := claim.Parse(claimType, s, 0)
	if err != nil {
		return 0, false, fmt.Errorf("%s.%s: %w", section, capOptions[claimType], err)
	}
	return v, true, nil
}

// subsetSection is the section holding the keywords of the subset a
// resource is in, and empty for a resource in none.
func (t *core) subsetSection(rid string, group driver.Group) string {
	name, _ := t.config.EvalNoConv(key.New(rid, "subset"))
	if name == "" {
		return ""
	}
	if s := "subset#" + group.String() + ":" + name; t.config.HasSectionString(s) {
		return s
	}
	return "subset#" + name
}

// defaultCapAs is the cap the namespace gives a resource on a compute claim
// type, as the node given evaluates it, and whether it gives one.
//
// It is given to a container of a namespace claiming the type with a default,
// when neither the container, its subset nor its object says a cap: a cap
// above it already bounds it.
func (t *core) defaultCapAs(rid, claimType, nodename string) (string, bool, error) {
	if t.path.Namespace == naming.NsRoot {
		return "", false, nil
	}
	id, err := resourceid.Parse(rid)
	if err != nil {
		return "", false, nil
	}
	group := id.DriverGroup()
	if !takesDefaultCaps(group, t.config.GetString(key.New(rid, "type"))) {
		return "", false, nil
	}
	for _, section := range []string{rid, t.subsetSection(rid, group), "DEFAULT"} {
		if section == "" {
			continue
		}
		if s, _ := t.config.EvalNoConvAs(key.New(section, capOptions[claimType]), nodename); s != "" {
			return "", false, nil
		}
	}
	if s, ok := t.guestCapAs(rid, claimType, nodename); ok {
		if _, capped, err := claim.Limit(t.path.Namespace, claimType, ""); err != nil {
			return "", false, err
		} else if capped {
			return s, true, nil
		}
	}
	return claim.Default(t.path.Namespace, claimType)
}

// guestCapAs is the cap a virtual machine asks for by being what it is, as
// the node given evaluates it, and whether it says.
//
// A default smaller than what the guest was given would kill it as it boots,
// and a larger one would count for nothing: its memory and its vcpus are what
// it takes, whichever the namespace decided for a container, of which nobody
// knows what it takes.
func (t *core) guestCapAs(rid, claimType, nodename string) (string, bool) {
	if t.config.GetString(key.New(rid, "type")) != "kvm" {
		return "", false
	}
	switch claimType {
	case claim.TypeMemory:
		s, _ := t.config.EvalNoConvAs(key.New(rid, "memory"), nodename)
		n, err := claim.ParseMemory(s)
		if s == "" || err != nil {
			return "", false
		}
		return strconv.FormatInt(n+claim.GuestMemoryMargin, 10), true
	case claim.TypeCPU:
		s, _ := t.config.EvalNoConvAs(key.New(rid, "vcpus"), nodename)
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 {
			return "", false
		}
		return fmt.Sprintf("100%%@%d", n), true
	}
	return "", false
}

// ObjectMemCap is the most memory the process group of the object may take on
// this node, claim.Unbounded when nothing caps it.
func (t *core) ObjectMemCap() (int64, error) {
	v, ok, err := t.capAs("DEFAULT", claim.TypeMemory, hostname.Hostname())
	if err != nil || !ok {
		return claim.Unbounded, err
	}
	return v, nil
}

// MemCap is the most memory the process group of a resource may take on this
// node, see ResourceCap.
func (t *core) MemCap(rid string) (int64, error) {
	return t.ResourceCap(rid, claim.TypeMemory)
}

// NamespaceMemCap is the most memory the slices of the namespaces holding the
// object let its processes take on this node: the smaller of the pg_mem_limit
// of the configuration of its namespace and of the root one, whose slice
// holds every namespace, claim.Unbounded when neither says one.
//
// It bounds each process group of the object alone, as a memory.max of an
// ancestor does, and is no part of ResourceCap: what a claim counts is what
// the objects of a namespace add up to, which its cap is not one term of.
//
// The configurations are read on this node, where a namespace configuration
// is on every node, and one this node does not hold caps nothing.
func (t *core) NamespaceMemCap() (int64, error) {
	limit := claim.Unbounded
	for _, p := range t.namespaceConfigs() {
		o, err := NewNscfg(p, WithVolatile(true))
		if err != nil {
			return 0, fmt.Errorf("%s: %w", p, err)
		}
		v, ok, err := o.capAs("DEFAULT", claim.TypeMemory, hostname.Hostname())
		if err != nil {
			return 0, fmt.Errorf("%s: %w", p, err)
		}
		if ok {
			limit = capMin(limit, v)
		}
	}
	return limit, nil
}

// namespaceConfigs returns the namespace configurations this node holds
// whose slices hold the object: the root one, whose slice holds every
// namespace, then the one of its namespace.
func (t *core) namespaceConfigs() []naming.Path {
	namespaces := []string{naming.NsRoot}
	if t.path.Namespace != naming.NsRoot {
		namespaces = append(namespaces, t.path.Namespace)
	}
	l := make([]naming.Path, 0, len(namespaces))
	for _, namespace := range namespaces {
		p := naming.Path{Namespace: namespace, Kind: naming.KindNscfg, Name: "namespace"}
		if file.Exists(p.ConfigFile()) {
			l = append(l, p)
		}
	}
	return l
}

// NamespacePGCap names a pg_* keyword the configuration of the namespace of
// the object sets on this node, and is empty when it sets none.
//
// These keywords are written on the slice of the namespace, above the groups
// of the object, and say nothing of the object itself: they are what a
// driver unable to place its processes under that slice, as kvm for a guest
// on some nodes, has to know of, the processes running out of it. A keyword
// set to "default" lifts a cap, and is none.
//
// The root namespace configuration is the one of an object of the root
// namespace, and is asked for such an object only: for the others, it caps
// the whole tree of the agent, not their namespace, and a process out of
// that tree is still under the limits of the node itself.
func (t *core) NamespacePGCap() (string, error) {
	p := naming.Path{Namespace: t.path.Namespace, Kind: naming.KindNscfg, Name: "namespace"}
	if !file.Exists(p.ConfigFile()) {
		return "", nil
	}
	o, err := NewNscfg(p, WithVolatile(true))
	if err != nil {
		return "", fmt.Errorf("%s: %w", p, err)
	}
	for _, option := range namespacePGOptions() {
		s, _ := o.config.EvalNoConvAs(key.New("DEFAULT", option), hostname.Hostname())
		if s != "" && s != pg.DefaultValue {
			return option, nil
		}
	}
	return "", nil
}

// namespacePGOptions returns the pg_* keywords of a namespace configuration,
// sorted by name.
func namespacePGOptions() []string {
	l := make([]string, 0)
	for _, kw := range keywordStore.WithKind(naming.KindNscfg) {
		if strings.HasPrefix(kw.Option, "pg_") && !slices.Contains(l, kw.Option) {
			l = append(l, kw.Option)
		}
	}
	slices.Sort(l)
	return l
}

// ResourceCap is the most of a compute claim type the process group of a
// resource may take on this node, the smallest of the caps of the groups
// holding it, claim.Unbounded when none does. What the namespace caps is what
// its objects add up to, and says nothing of one of them.
func (t *core) ResourceCap(rid, claimType string) (int64, error) {
	id, err := resourceid.Parse(rid)
	if err != nil {
		return 0, err
	}
	nodename := hostname.Hostname()
	limit, err := t.resourceCapAs(rid, claimType, nodename)
	if err != nil {
		return 0, err
	}
	for _, section := range []string{t.subsetSection(rid, id.DriverGroup()), "DEFAULT"} {
		if section == "" {
			continue
		}
		v, ok, err := t.capAs(section, claimType, nodename)
		if err != nil {
			return 0, err
		}
		if ok {
			limit = capMin(limit, v)
		}
	}
	return limit, nil
}

// resourceCapAs is the cap of a resource on a compute claim type, as the
// node given evaluates it: its own, else the default of its namespace, else
// none, which is Unbounded.
func (t *core) resourceCapAs(rid, claimType, nodename string) (int64, error) {
	if v, ok, err := t.capAs(rid, claimType, nodename); err != nil || ok {
		return v, err
	}
	s, ok, err := t.defaultCapAs(rid, claimType, nodename)
	if err != nil || !ok {
		return claim.Unbounded, err
	}
	v, err := claim.Parse(claimType, s, 0)
	if err != nil {
		return 0, fmt.Errorf("%s claim default of the %s namespace: %w", claimType, t.path.Namespace, err)
	}
	return v, nil
}

func capMin(a, b int64) int64 {
	switch {
	case a == claim.Unbounded:
		return b
	case b == claim.Unbounded:
		return a
	default:
		return min(a, b)
	}
}

func capSum(a, b int64) int64 {
	if a == claim.Unbounded || b == claim.Unbounded {
		return claim.Unbounded
	}
	return a + b
}

// instanceClaimAs is what an instance of the object takes of a compute claim
// type on the node given: what its processes are capped to, each group
// bounded by the smaller of its own cap and what the groups nested in it
// add up to.
//
// With standbyOnly, it counts the standby resources alone, which are what an
// instance runs on a node where the object is not started.
func (t *core) instanceClaimAs(claimType, nodename string, standbyOnly bool) (int64, error) {
	bySubset := make(map[string]int64)
	var standbys map[string]Standby
	if standbyOnly {
		standbys = StandbyOf(t.config, nodename)
	}
	for _, rid := range t.config.SectionStrings() {
		id, err := resourceid.Parse(rid)
		if err != nil {
			continue
		}
		group := id.DriverGroup()
		if !runsProcesses(group) {
			continue
		}
		if t.boolAs(rid, "disable", nodename) || t.boolAs(rid, "encap", nodename) {
			continue
		}
		if _, ok := standbys[rid]; standbyOnly && !ok {
			continue
		}
		v, err := t.resourceCapAs(rid, claimType, nodename)
		if err != nil {
			return 0, err
		}
		subset := t.subsetSection(rid, group)
		if sum, ok := bySubset[subset]; ok {
			bySubset[subset] = capSum(sum, v)
		} else {
			bySubset[subset] = v
		}
	}
	total := int64(0)
	for subset, v := range bySubset {
		if subset != "" {
			c, ok, err := t.capAs(subset, claimType, nodename)
			if err != nil {
				return 0, err
			}
			if ok {
				v = capMin(v, c)
			}
		}
		total = capSum(total, v)
	}
	if len(bySubset) == 0 {
		// Nothing runs, so the cap of the object bounds nothing.
		return 0, nil
	}
	c, ok, err := t.capAs("DEFAULT", claimType, nodename)
	if err != nil {
		return 0, err
	}
	if ok {
		total = capMin(total, c)
	}
	return total, nil
}

func (t *core) boolAs(section, option, nodename string) bool {
	s, _ := t.config.EvalNoConvAs(key.New(section, option), nodename)
	v, _ := strconv.ParseBool(s)
	return v
}

// ComputeClaims is what the object claims of each compute type, cluster-wide:
// what its processes are capped to, on every instance it may run at once.
//
// A failover object runs one started instance, and a flex object as many as
// its target. Every other instance runs its standby resources. The instances
// started are counted where they take the most, since any node may be the one
// running them: the claim is what the object may take, not what it takes now.
//
// A process capped by nothing takes what it finds, and makes the claim of
// the object Unbounded on that type.
func (t *core) ComputeClaims() (map[string]int64, error) {
	nodes, err := t.Nodes()
	if err != nil {
		return nil, err
	}
	started := 1
	if t.Topology() == topology.Flex {
		started = t.flexTargetOf(len(nodes))
	}
	m := make(map[string]int64)
	for _, claimType := range claim.ComputeTypes {
		total := int64(0)
		deltas := make([]int64, 0, len(nodes))
		for _, nodename := range nodes {
			full, err := t.instanceClaimAs(claimType, nodename, false)
			if err != nil {
				return nil, err
			}
			standby, err := t.instanceClaimAs(claimType, nodename, true)
			if err != nil {
				return nil, err
			}
			total = capSum(total, standby)
			if full == claim.Unbounded {
				deltas = append(deltas, claim.Unbounded)
			} else if standby != claim.Unbounded {
				deltas = append(deltas, full-standby)
			}
		}
		// The largest first, Unbounded above all.
		slices.SortFunc(deltas, func(a, b int64) int {
			switch {
			case a == b:
				return 0
			case a == claim.Unbounded:
				return -1
			case b == claim.Unbounded:
				return 1
			case a > b:
				return -1
			default:
				return 1
			}
		})
		for i := 0; i < started && i < len(deltas); i++ {
			total = capSum(total, deltas[i])
		}
		m[claimType] = total
	}
	return m, nil
}

// flexTargetOf is the flex target of the object for its count of nodes,
// bounded the way the daemon bounds it.
//
// It is not read with FlexTarget, which bounds it by the peers of this node:
// a claim is weighed on the node handling the write, which need not be one
// of the nodes of the object.
func (t *core) flexTargetOf(count int) int {
	lowest := 0
	if t.path.Kind == naming.KindSvc {
		lowest = 1
	}
	clamp := func(v, low, high int) int {
		return max(low, min(v, high))
	}
	flexMin := lowest
	if v, err := t.config.GetIntStrict(key.Parse("flex_min")); err == nil {
		flexMin = clamp(v, lowest, count)
	}
	flexMax := count
	if v, err := t.config.GetIntStrict(key.Parse("flex_max")); err == nil {
		flexMax = clamp(v, flexMin, count)
	}
	if v, err := t.config.GetIntStrict(key.Parse("flex_target")); err == nil {
		return clamp(v, flexMin, flexMax)
	}
	return flexMin
}

// ComputeClaimer is an object claiming compute of its namespace.
type ComputeClaimer interface {
	ComputeClaims() (map[string]int64, error)
}

// DescribeComputeClaims says what an object claims, in the words of the
// units, for a message.
func DescribeComputeClaims(m map[string]int64) string {
	l := make([]string, 0, len(m))
	for _, claimType := range claim.ComputeTypes {
		if v, ok := m[claimType]; ok {
			l = append(l, claimType+" "+claim.Format(claimType, v))
		}
	}
	return strings.Join(l, ", ")
}
