// Package nsusage says what the objects of the namespaces hold of the resources
// of the cluster, counted as the claims of the namespaces count it, with the
// limits claimed and what is wrong with them.
//
// It reads the data the daemon holds: the api answers it, and omon makes the
// overall status of the namespace configurations of it.
package nsusage

import (
	"fmt"
	"net"
	"sort"
	"strconv"

	"github.com/opensvc/om3/v3/core/claim"
	"github.com/opensvc/om3/v3/core/clusterip"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/network"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/sizeconv"
)

type (
	// usage is what the objects of a namespace hold of the cluster.
	usage struct {
		objects   map[naming.Path]bool
		pools     map[string]int64
		addresses map[string]map[string]bool

		// compute is what each object is capped to, by claim type, the
		// most a node says of it.
		compute map[string]map[naming.Path]int64
	}

	// T is the usage of the namespaces, by name.
	T map[string]*usage
)

func (t T) of(namespace string) *usage {
	u, ok := t[namespace]
	if !ok {
		u = &usage{
			objects:   make(map[naming.Path]bool),
			pools:     make(map[string]int64),
			addresses: make(map[string]map[string]bool),
			compute:   make(map[string]map[naming.Path]int64),
		}
		for _, claimType := range claim.ComputeTypes {
			u.compute[claimType] = make(map[naming.Path]int64)
		}
		t[namespace] = u
	}
	return u
}

// ClusterIPs returns the addresses the instances hold, of the namespace given,
// and of all of them when it is empty.
func ClusterIPs(namespace string) clusterip.L {
	clusterIPs := make(clusterip.L, 0)
	// The addresses are read from the statuses held, rather than from a
	// copy of every status of the cluster.
	instance.StatusData.Range(func(p naming.Path, nodename string, st *instance.Status) bool {
		if st == nil || (namespace != "" && p.Namespace != namespace) {
			return true
		}
		for rid, resStatus := range st.Resources {
			for _, ipaddr := range resStatus.IPAddrs() {
				clusterIPs = append(clusterIPs, clusterip.T{
					Path: p,
					Node: nodename,
					RID:  rid,
					IP:   net.ParseIP(ipaddr),
				})
			}
		}
		return true
	})
	return clusterIPs
}

// Load returns what the objects hold of the pools, the networks, the cpu and
// the memory, in one pass over the instances of the cluster: the ones of the
// namespace given, and of all of them when it is empty.
func Load(namespace string) T {
	t := make(T)
	volumes := make(map[naming.Path]*instance.VolConfig)
	instance.ConfigData.Range(func(p naming.Path, _ string, cfg *instance.Config) bool {
		if p.Kind == naming.KindNscfg || (namespace != "" && p.Namespace != namespace) {
			return true
		}
		u := t.of(p.Namespace)
		u.objects[p] = true
		if cfg == nil {
			return true
		}
		if cfg.VolConfig.TakesMoreThan(volumes[p]) {
			volumes[p] = cfg.VolConfig.DeepCopy()
		}
		if cfg.ActorConfig == nil {
			return true
		}
		for claimType, held := range u.compute {
			v, ok := cfg.Claims[claimType]
			if !ok {
				continue
			}
			was, ok := held[p]
			if !ok || v == claim.Unbounded || (was != claim.Unbounded && v > was) {
				held[p] = v
			}
		}
		return true
	})
	for p, v := range volumes {
		u := t.of(p.Namespace)
		if v.Pool != "" {
			u.pools[v.Pool] += v.Size
		}
		for poolName, size := range v.Charges {
			u.pools[poolName] += size
		}
	}
	if ips := ClusterIPs(namespace); len(ips) > 0 {
		if n, err := object.NewNode(object.WithVolatile(true)); err == nil {
			for _, networkStatus := range network.ShowNetworks(n, ips) {
				for _, ip := range networkStatus.IPs {
					u := t.of(ip.Path.Namespace)
					if u.addresses[networkStatus.Name] == nil {
						u.addresses[networkStatus.Name] = make(map[string]bool)
					}
					// By address alone, as the limit is enforced on:
					// see network.ClaimHeldByKey. The one an object
					// holds on each of its nodes is one, on a
					// network local to the nodes too.
					u.addresses[networkStatus.Name][ip.IP.String()] = true
				}
			}
		}
	}
	return t
}

// Get returns what the namespace holds with the limits it claims, a claim
// that does not parse limiting nothing here.
func (t T) Get(namespace string) api.NamespaceUsage {
	u := t.of(namespace)
	poolLimits := make(map[string]int64)
	networkLimits := make(map[string]int64)
	computeLimits := make(map[string]int64)
	claims, _ := claim.List(namespace)
	setLimit := func(limits map[string]int64, name string, limit int64, err error) {
		if err == nil {
			limits[name] = limit
		}
	}
	claimed := func(l map[string]int64, name string) {
		if _, ok := l[name]; !ok {
			l[name] = 0
		}
	}
	addresses := make(map[string]int64)
	for name, held := range u.addresses {
		addresses[name] = int64(len(held))
	}
	type resource struct{ claimType, name string }
	seen := make(map[resource]bool)
	for _, c := range claims {
		// The first claim of a resource is the one enforced, one with no
		// limit, or one that does not parse, included: see claim.Limit.
		if r := (resource{c.Type, c.Name}); seen[r] {
			continue
		} else {
			seen[r] = true
		}
		if c.Limit == "" {
			continue
		}
		switch c.Type {
		case "pool":
			v, err := sizeconv.FromSize(c.Limit)
			setLimit(poolLimits, c.Name, v, err)
			claimed(u.pools, c.Name)
		case "network":
			v, err := strconv.ParseInt(c.Limit, 10, 64)
			setLimit(networkLimits, c.Name, v, err)
			claimed(addresses, c.Name)
		case claim.TypeCPU, claim.TypeMemory:
			if c.Name != "" {
				// There is one compute of the cluster: a claim
				// naming one is not enforced.
				continue
			}
			v, err := claim.Parse(c.Type, c.Limit, 0)
			setLimit(computeLimits, c.Type, v, err)
		}
	}
	data := api.NamespaceUsage{
		Objects:       len(u.objects),
		ObjectsByKind: make(map[string]int),
		Pool:          namespaceClaims(u.pools, poolLimits),
		Network:       namespaceClaims(addresses, networkLimits),
	}
	for p := range u.objects {
		data.ObjectsByKind[p.Kind.String()]++
	}
	cpu, uncapped := u.computeUsed(claim.TypeCPU)
	data.Cpu = api.NamespaceCPUUsage{Used: float64(cpu) / 1000, Uncapped: uncapped}
	if limit, ok := computeLimits[claim.TypeCPU]; ok {
		v := float64(limit) / 1000
		data.Cpu.Limit = &v
	}
	memory, uncapped := u.computeUsed(claim.TypeMemory)
	data.Memory = api.NamespaceMemoryUsage{Used: memory, Uncapped: uncapped}
	if limit, ok := computeLimits[claim.TypeMemory]; ok {
		data.Memory.Limit = &limit
	}
	uncappedObjects := make(map[string]bool)
	for _, l := range [][]string{data.Cpu.Uncapped, data.Memory.Uncapped} {
		for _, p := range l {
			uncappedObjects[p] = true
		}
	}
	data.ObjectsUncapped = len(uncappedObjects)
	data.Issues = issues(data)
	data.Overall = api.Status(status.NotApplicable.String())
	if len(data.Issues) > 0 {
		data.Overall = api.Status(status.Warn.String())
	}
	return data
}

// issues says what the namespace holds over its limits, and the limits the
// objects with no cap leave without effect: the daemon refuses then the writes
// growing what the namespace claims, which nothing says until one is tried. An
// object with no cap where no limit is claimed is none.
func issues(u api.NamespaceUsage) []string {
	l := make([]string, 0)
	size := func(v int64) string { return sizeconv.BSizeCompact(float64(v)) }
	cpus := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	for _, e := range u.Pool.Items {
		if e.Limit != nil && e.Used > *e.Limit {
			l = append(l, fmt.Sprintf("pool %s: %s used, over the limit of %s", e.Name, size(e.Used), size(*e.Limit)))
		}
	}
	for _, e := range u.Network.Items {
		if e.Limit != nil && e.Used > *e.Limit {
			l = append(l, fmt.Sprintf("network %s: %d addresses used, over the limit of %d", e.Name, e.Used, *e.Limit))
		}
	}
	compute := func(name, used, limit string, over bool, uncapped int) {
		if over {
			l = append(l, fmt.Sprintf("%s: %s used, over the limit of %s", name, used, limit))
		}
		switch {
		case uncapped == 1:
			l = append(l, fmt.Sprintf("%s: 1 object has no cap, and escapes the limit of %s", name, limit))
		case uncapped > 1:
			l = append(l, fmt.Sprintf("%s: %d objects have no cap, and escape the limit of %s", name, uncapped, limit))
		}
	}
	if v := u.Cpu.Limit; v != nil {
		compute("cpu", cpus(u.Cpu.Used), cpus(*v), u.Cpu.Used > *v, len(u.Cpu.Uncapped))
	}
	if v := u.Memory.Limit; v != nil {
		compute("memory", size(u.Memory.Used), size(*v), u.Memory.Used > *v, len(u.Memory.Uncapped))
	}
	return l
}

// computeUsed returns what the objects of the namespace are capped to, and
// the paths of the ones running a process no cap limits.
func (u *usage) computeUsed(claimType string) (used int64, uncapped []string) {
	uncapped = make([]string, 0)
	for p, v := range u.compute[claimType] {
		if v == claim.Unbounded {
			uncapped = append(uncapped, p.String())
		} else {
			used += v
		}
	}
	sort.Strings(uncapped)
	return used, uncapped
}

// namespaceClaims returns what is held of each resource, by name, and in all.
// The limit in all is said only when every one has one.
func namespaceClaims(held, limits map[string]int64) api.NamespaceClaims {
	t := api.NamespaceClaims{Items: make([]api.NamespaceClaimUsage, 0, len(held))}
	var total int64
	limited := len(held) > 0
	for name, used := range held {
		item := api.NamespaceClaimUsage{Name: name, Used: used}
		if limit, ok := limits[name]; ok {
			item.Limit = &limit
			total += limit
		} else {
			limited = false
		}
		t.Used += used
		t.Items = append(t.Items, item)
	}
	if limited {
		t.Limit = &total
	}
	sort.Slice(t.Items, func(i, j int) bool { return t.Items[i].Name < t.Items[j].Name })
	return t
}
