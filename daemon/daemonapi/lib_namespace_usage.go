package daemonapi

import (
	"sort"
	"strconv"

	"github.com/opensvc/om3/v3/core/claim"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/network"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/sizeconv"
)

type (
	// namespaceUsage is what the objects of a namespace hold of the cluster,
	// counted as the claims count it.
	namespaceUsage struct {
		objects   map[naming.Path]bool
		pools     map[string]int64
		addresses map[string]map[string]bool

		// compute is what each object is capped to, by claim type, the
		// most a node says of it.
		compute map[string]map[naming.Path]int64
	}

	namespaceUsages map[string]*namespaceUsage
)

func (t namespaceUsages) of(namespace string) *namespaceUsage {
	u, ok := t[namespace]
	if !ok {
		u = &namespaceUsage{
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

// getNamespaceUsages returns what the objects of each namespace hold of the
// pools, the networks, the cpu and the memory.
func getNamespaceUsages() namespaceUsages {
	t := make(namespaceUsages)
	instance.ConfigData.Range(func(p naming.Path, _ string, cfg *instance.Config) bool {
		if p.Kind == naming.KindNscfg {
			return true
		}
		u := t.of(p.Namespace)
		u.objects[p] = true
		if cfg == nil || cfg.ActorConfig == nil {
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
	for _, item := range getPoolVolumes(nil) {
		p, err := naming.ParsePath(item.Path)
		if err != nil {
			continue
		}
		u := t.of(p.Namespace)
		if item.Pool != "" {
			u.pools[item.Pool] += item.Size
		}
		if item.Charges != nil {
			for poolName, size := range *item.Charges {
				u.pools[poolName] += size
			}
		}
	}
	if ips := GetClusterIPs(); len(ips) > 0 {
		if n, err := object.NewNode(object.WithVolatile(true)); err == nil {
			for _, networkStatus := range network.ShowNetworks(n, ips) {
				for _, ip := range networkStatus.IPs {
					u := t.of(ip.Path.Namespace)
					if u.addresses[networkStatus.Name] == nil {
						u.addresses[networkStatus.Name] = make(map[string]bool)
					}
					// An address a failover object holds on
					// each of its nodes is one.
					u.addresses[networkStatus.Name][ip.IP.String()] = true
				}
			}
		}
	}
	return t
}

// get returns what the namespace holds with the limits it claims, a claim
// that does not parse limiting nothing here.
func (t namespaceUsages) get(namespace string) api.NamespaceUsage {
	u := t.of(namespace)
	poolLimits := make(map[string]int64)
	networkLimits := make(map[string]int64)
	computeLimits := make(map[string]int64)
	claims, _ := claim.List(namespace)
	// The first claim of a resource is the one that counts.
	setLimit := func(limits map[string]int64, name string, limit int64, err error) {
		if _, ok := limits[name]; !ok && err == nil {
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
	for _, c := range claims {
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
			v, err := claim.Parse(c.Type, c.Limit, 0)
			setLimit(computeLimits, c.Type, v, err)
		}
	}
	usage := api.NamespaceUsage{
		Objects:       len(u.objects),
		ObjectsByKind: make(map[string]int),
		Pool:          namespaceClaims(u.pools, poolLimits),
		Network:       namespaceClaims(addresses, networkLimits),
	}
	for p := range u.objects {
		usage.ObjectsByKind[p.Kind.String()]++
	}
	cpu, uncapped := u.computeUsed(claim.TypeCPU)
	usage.Cpu = api.NamespaceCPUUsage{Used: float64(cpu) / 1000, Uncapped: uncapped}
	if limit, ok := computeLimits[claim.TypeCPU]; ok {
		v := float64(limit) / 1000
		usage.Cpu.Limit = &v
	}
	memory, uncapped := u.computeUsed(claim.TypeMemory)
	usage.Memory = api.NamespaceMemoryUsage{Used: memory, Uncapped: uncapped}
	if limit, ok := computeLimits[claim.TypeMemory]; ok {
		usage.Memory.Limit = &limit
	}
	uncappedObjects := make(map[string]bool)
	for _, l := range [][]string{usage.Cpu.Uncapped, usage.Memory.Uncapped} {
		for _, p := range l {
			uncappedObjects[p] = true
		}
	}
	usage.ObjectsUncapped = len(uncappedObjects)
	return usage
}

// computeUsed returns what the objects of the namespace are capped to, and
// the paths of the ones running a process no cap limits.
func (u *namespaceUsage) computeUsed(claimType string) (used int64, uncapped []string) {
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
